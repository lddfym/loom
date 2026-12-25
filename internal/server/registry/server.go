// Package registry routes work to authenticated, outbound Runtime connections.
package registry

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/api/storage"
)

type pending struct {
	socket *protocol.Socket
	events chan protocol.Frame
	done   chan struct{}
}

type Endpoint struct {
	Storage     *storage.Access
	ReadGrant   func(string) string
	reports     map[string]protocol.Frame
	name, token string
	mu          sync.Mutex
	socket      *protocol.Socket
	machine     resource.Machine
	active      map[string]pending
	instance    string
	retired     map[string]bool
	ownerFile   string
	Reconcile   func([]protocol.Frame) ([]protocol.Frame, error)
	connected   func()
}

func New(name, token string) *Endpoint {
	return &Endpoint{name: name, token: token, active: make(map[string]pending)}
}

func (e *Endpoint) Name() string        { return e.name }
func (e *Endpoint) OnConnect(fn func()) { e.mu.Lock(); e.connected = fn; e.mu.Unlock() }
func (e *Endpoint) shutdown() {
	e.mu.Lock()
	s := e.socket
	e.mu.Unlock()
	if s != nil {
		s.Shutdown()
	}
}

func (e *Endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if e.token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+e.token)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.URL.Path != "/v1/runtime" {
		http.NotFound(w, r)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s := protocol.Connect(r.Context(), c)
	defer s.Shutdown()
	timer := time.AfterFunc(10*time.Second, s.Shutdown)
	hello, err := s.Receive()
	timer.Stop()
	if err != nil || hello.Kind != "register" || hello.Machine == nil || len(hello.Machine.Harnesses) == 0 {
		return
	}

	var controls []protocol.Frame
	if e.Reconcile != nil {
		controls, err = e.Reconcile(hello.Reports)
		if err != nil {
			return
		}
	}
	e.mu.Lock()
	if e.socket != nil {
		e.mu.Unlock()
		return
	}
	if !e.claim(hello.Instance) {
		e.mu.Unlock()
		return
	}
	e.reports = make(map[string]protocol.Frame)
	for _, r := range hello.Reports {
		if r.ID != "" && r.Kind == "finished" {
			e.reports[r.ID] = r
		}
	}
	e.machine.Generation++
	e.machine.Harnesses = hello.Machine.Harnesses
	for i := range e.machine.Harnesses {
		h := &e.machine.Harnesses[i]
		if h.Publisher && e.Storage != nil && !slices.Contains(h.Tools, "delivery.publish_file") {
			h.Tools = append(h.Tools, "delivery.publish_file")
		}
	}
	e.socket = s
	notify := e.connected
	settings := e.machine.Settings
	err = s.Send(protocol.Frame{Kind: "sync", Settings: &settings, Reports: controls, Storage: e.Storage})
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.socket = nil
		e.mu.Unlock()
	}()
	if err != nil {
		return
	}
	if notify != nil {
		go notify()
	}
	for {
		f, err := s.Receive()
		if err != nil {
			return
		}
		e.mu.Lock()
		if f.Kind == "inventory" && f.Stats != nil {
			for i, h := range e.machine.Harnesses {
				if h.Name == f.Stats.Harness {
					e.machine.Harnesses[i].Stats = *f.Stats
				}
			}
		}
		p, ok := e.active[f.ID]
		if f.Kind == "finished" {
			e.reports[f.ID] = f
		}
		cb := e.connected
		e.mu.Unlock()
		if f.Kind == "finished" && (!ok || p.socket != s) && cb != nil {
			go cb()
		}
		if ok && p.socket == s {
			select {
			case p.events <- f:
				continue
			default:
			}
			if f.Kind == "stream" {
				continue
			}
			// A stuck consumer must not hold the whole connection indefinitely.
			select {
			case p.events <- f:
			case <-time.After(8 * time.Second):
				return
			case <-p.done:
			case <-s.Done():
				return
			}
		}
	}
}

func (e *Endpoint) Machine() resource.Machine {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.machine
	m.Instance = e.instance
	m.Online = e.socket != nil && e.socket.Err() == nil
	m.Harnesses = slices.Clone(m.Harnesses)
	for i := range m.Harnesses {
		h := &m.Harnesses[i]
		if !m.Online {
			h.Used = 0
			h.Idle = 0
			h.Queued = 0
		}
		m.Used += h.Used
		m.Limit += h.Limit
	}
	return m
}

func (e *Endpoint) ConfigureMachine(settings resource.Settings) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.machine.Settings = settings
	if e.socket != nil {
		e.socket.Send(protocol.Frame{Kind: "sync", Settings: &settings})
	}
}

func (e *Endpoint) Receipt(id string) (protocol.Frame, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f, ok := e.reports[id]
	return f, ok
}

func (e *Endpoint) Acknowledge(id string) {
	e.mu.Lock()
	delete(e.reports, id)
	s := e.socket
	e.mu.Unlock()
	if s != nil {
		s.Send(protocol.Frame{Kind: "ack", ID: id})
	}
}

func (e *Endpoint) Execute(ctx context.Context, t protocol.ExecutionRequest, stream protocol.Stream) (*protocol.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.ID == "" {
		return nil, errors.New("missing execution ID")
	}
	p := pending{events: make(chan protocol.Frame, 64), done: make(chan struct{})}
	e.mu.Lock()
	s := e.socket
	if s == nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("runtime %q offline", e.name)
	}
	if t.Generation != 0 && t.Generation != e.machine.Generation {
		e.mu.Unlock()
		return nil, errors.New("Runtime 已重新连接，执行未下发")
	}
	if _, busy := e.active[t.ID]; busy {
		e.mu.Unlock()
		return nil, errors.New("duplicate execution")
	}
	if slices.Contains(t.Tools, "delivery.publish_file") && e.Storage != nil && e.machine.Resolve(t.Harness).Publisher {
		t.Publisher = &protocol.Publisher{Name: "delivery", Command: "loom-storage", Argument: "--publish-mcp"}
	}
	p.socket = s
	e.active[t.ID] = p
	e.mu.Unlock()
	defer func() { close(p.done); e.mu.Lock(); delete(e.active, t.ID); e.mu.Unlock() }()
	if e.ReadGrant != nil && len(t.Artifacts) > 0 {
		t.ReadGrants = map[string]string{}
		for _, id := range t.Artifacts {
			t.ReadGrants[id] = e.ReadGrant(id)
		}
	}
	if err := s.Send(protocol.Frame{Kind: "execute", Request: &t}); err != nil {
		return nil, err
	}
	var startErr error
	started := false
	cancelled := ctx.Done()
	var timeout <-chan time.Time
	for {
		select {
		case <-s.Done():
			return nil, fmt.Errorf("runtime %q disconnected: %w", e.name, protocol.ErrUnknown)
		case <-cancelled:
			s.Send(protocol.Frame{Kind: "interrupt", ID: t.ID})
			// Wait for shutdown acknowledgement and the last native thread ID.
			cancelled = nil
			timeout = time.After(15 * time.Second)
		case <-timeout:
			s.Shutdown()
			return nil, fmt.Errorf("%w: runtime did not confirm cancellation", protocol.ErrUnknown)
		case text, ok := <-stream.Steer:
			if !ok {
				stream.Steer = nil
				continue
			}
			s.Send(protocol.Frame{Kind: "steer", ID: t.ID, Text: text.Text, InputID: text.ID})
		case f := <-p.events:
			switch f.Kind {

			case "status":
				if f.State == "running" && !started {
					started = true
					if stream.OnStarted != nil {
						startErr = stream.OnStarted()
					}
				}
				if stream.OnState != nil {
					stream.OnState(f.State, f.Steer)
				}
			case "stream":
				if f.Type == "text" && stream.OnText != nil {
					stream.OnText(f.Text)
				}
				if f.Tool != nil && stream.OnTool != nil {
					stream.OnTool(*f.Tool)
				}
			case "control_result":
				if f.Op == "steer" && f.State == "delivered" && stream.OnDelivered != nil {
					stream.OnDelivered(protocol.Supplement{ID: f.InputID, Text: f.Text})
				}
				if f.Op == "steer" && f.State == "rejected" && stream.OnRejected != nil {
					stream.OnRejected(f.InputID, f.Error)
				}
			case "finished":
				if startErr != nil {
					return f.Result, startErr
				}
				if f.Cancelled {
					if ctx.Err() != nil {
						return f.Result, ctx.Err()
					}
					return f.Result, context.Canceled
				}
				if f.Error != "" {
					return f.Result, fmt.Errorf("runtime %q: %s", e.name, f.Error)
				}
				if f.Result == nil {
					return nil, errors.New("missing execution result")
				}
				return f.Result, nil
			}
		}
	}
}
