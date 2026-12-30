// Package runtimemanager routes work to authenticated, outbound Runtime connections.
package runtimemanager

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
	registering      bool
	Storage          *storage.Access
	ReadGrant        func(string) string
	reports          map[string]protocol.Frame
	inputs           map[string]map[int]protocol.Frame
	name, token      string
	mu               sync.Mutex
	socket           *protocol.Socket
	machine          resource.Machine
	active           map[string]pending
	instance         string
	retired          map[string]bool
	ownerFile        string
	Reconcile        func([]protocol.Frame) ([]protocol.Frame, error)
	connected        func()
	onRecovery       func()
	notifying, dirty bool
}

func New(name, token string) *Endpoint {
	return &Endpoint{name: name, token: token, active: make(map[string]pending)}
}

func (e *Endpoint) Name() string        { return e.name }
func (e *Endpoint) OnConnect(fn func()) { e.mu.Lock(); e.connected = fn; e.mu.Unlock() }

// OnRecoveryChange coalesces registration and unowned status updates.
// A reconnect may replay thousands of input reports. At most one restore
// runs per endpoint and updates during it cause one more pass.
func (e *Endpoint) OnRecoveryChange(fn func()) {
	e.mu.Lock()
	e.onRecovery = fn
	e.mu.Unlock()
}

func (e *Endpoint) recoveryChanged() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.onRecovery == nil {
		return
	}
	if e.notifying {
		e.dirty = true
		return
	}
	e.notifying = true
	go func(fn func()) {
		for {
			fn()
			e.mu.Lock()
			if !e.dirty {
				e.notifying = false
				e.mu.Unlock()
				return
			}
			e.dirty = false
			e.mu.Unlock()
		}
	}(e.onRecovery)
}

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
	defer timer.Stop()
	if err != nil || hello.Kind != "register" || hello.Runtime != e.name || hello.Page != nil || len(hello.Reports) > 0 || hello.Instance == "" || len(hello.Harnesses) == 0 {
		return
	}

	hello.Reports, err = s.ReceiveReports(hello)
	if err != nil {
		return
	}
	timer.Stop()
	// Do not admit a second claimant or reconcile a retired instance.
	e.mu.Lock()
	if e.socket != nil || e.registering || !e.claim(hello.Instance) {
		e.mu.Unlock()
		return
	}
	e.registering = true
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.registering = false; e.mu.Unlock() }()
	var controls, appends []protocol.Frame
	if e.Reconcile != nil {
		actions, err := e.Reconcile(hello.Reports)
		for _, f := range actions {
			if f.Kind == "interrupt" {
				controls = append(controls, f)
			} else if f.Kind == "message" {
				appends = append(appends, f)
			}
		}
		if err != nil {
			return
		}
	}
	e.mu.Lock()
	e.reports = make(map[string]protocol.Frame)
	e.inputs = make(map[string]map[int]protocol.Frame)
	for _, r := range hello.Reports {
		e.observe(r)
	}
	e.machine.Generation++
	e.machine.WorkspaceRoot = hello.Root
	e.machine.Harnesses = nil
	for _, h := range hello.Harnesses {
		e.machine.Harnesses = append(e.machine.Harnesses, h.Resource())
	}
	for i := range e.machine.Harnesses {
		h := &e.machine.Harnesses[i]
		if h.Publisher && e.Storage != nil && !slices.Contains(h.Tools, "delivery.publish_file") {
			h.Tools = append(h.Tools, "delivery.publish_file")
		}
	}
	e.socket = s
	notify := e.connected
	settings := e.machine.Settings
	err = s.Send(protocol.Frame{Kind: "sync", Ready: true, Settings: &settings, Reports: controls, Storage: e.Storage})
	for _, f := range appends {
		if err != nil {
			break
		}
		err = s.Send(f)
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.socket = nil
		// A recovered turn no longer has an Execute goroutine to report
		// another disconnect. Wake reconciliation when it loses contact.
		pending := len(e.inputs) > 0
		e.mu.Unlock()
		if pending {
			e.recoveryChanged()
		}
	}()
	if err != nil {
		return
	}
	e.recoveryChanged()
	if notify != nil {
		go notify()
	}
	for {
		f, err := s.Receive()
		if err != nil {
			return
		}
		e.mu.Lock()
		if f.Kind == "inventory" && f.Load != nil {
			for i, h := range e.machine.Harnesses {
				if h.Name == f.Load.Harness {
					e.machine.Harnesses[i].Stats = resource.Stats{Harness: h.Name, Used: f.Running, Limit: f.Limit, Idle: f.Idle, Queued: f.Queued, StartupMS: f.StartupMS}
				}
			}
		}
		p, ok := e.active[f.ID]
		e.observe(f)
		e.mu.Unlock()
		if (f.Terminal() || f.Kind == "status" && f.Index != nil) && (!ok || p.socket != s) {
			e.recoveryChanged()
		}
		if ok && p.socket == s {
			select {
			case p.events <- f:
				continue
			default:
			}
			if f.Delta() {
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

// Live frames and registration reports share a single receipt path.
func (e *Endpoint) observe(f protocol.Frame) {
	if f.ID == "" {
		return
	}
	if _, done := e.reports[f.ID]; done {
		return
	}
	if f.Terminal() {
		f.Reports = nil
		for _, s := range e.inputs[f.ID] {
			f.Reports = append(f.Reports, s)
		}
		slices.SortFunc(f.Reports, func(a, b protocol.Frame) int { return *a.Index - *b.Index })
		delete(e.inputs, f.ID)
		e.reports[f.ID] = f
	} else if f.Kind == "status" && f.Index != nil && *f.Index >= 0 {
		if e.inputs[f.ID] == nil {
			e.inputs[f.ID] = map[int]protocol.Frame{}
		}
		e.inputs[f.ID][*f.Index] = f
	}
}

// AwaitingStart is scoped to the current registration. A disconnected
// endpoint cannot report free capacity.
func (e *Endpoint) AwaitingStart(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	f, ok := e.inputs[id][0]
	return ok && (f.State == "preparing" || f.State == "queued")
}

// InputEvidence reports observations from the current instance independently
// of any terminal receipt. Never expose the mutable registry map.
func (e *Endpoint) InputEvidence(instance, id string) ([]protocol.Frame, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if instance != e.instance {
		return nil, false
	}
	var frames []protocol.Frame
	for _, f := range e.inputs[id] {
		frames = append(frames, f)
	}
	return frames, len(frames) > 0 && e.socket != nil && e.socket.Err() == nil
}

// An operator may not override a live report or a pending reconciliation.
func (e *Endpoint) Reconciling(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, terminal := e.reports[id]
	return terminal || e.registering && e.socket == nil || e.socket != nil && e.inputs[id] != nil
}

func (e *Endpoint) Receipt(id string) (protocol.Frame, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f, ok := e.reports[id]
	return f, ok
}

func (e *Endpoint) Acknowledge(id string) {
	e.mu.Lock()
	if _, ok := e.reports[id]; !ok {
		e.mu.Unlock()
		return
	}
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
	if err := s.Send(protocol.Input(t)); err != nil {
		return nil, err
	}
	x := newExchange(stream)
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
			input, err := x.append(t.ID, text)
			if err != nil {
				return nil, err
			}
			if err := s.Send(input); err != nil {
				return nil, protocol.ErrUnknown
			}
		case f := <-p.events:
			if stream.OnWorkspace != nil && f.ResolvedCwd != "" {
				stream.OnWorkspace(f.ResolvedCwd)
				stream.OnWorkspace = nil
			}
			switch {
			case f.Terminal():
				// A final output and an append can cross on the wire. Replay only
				// unacknowledged appends against the retained receipt, never input[0].
				for i := 1; i < len(x.inputs); i++ {
					if x.settled[i] {
						continue
					}
					retry, err := x.append(t.ID, x.inputs[i])
					if err != nil || s.Send(retry) != nil {
						return nil, protocol.ErrUnknown
					}
					deadline := time.After(5 * time.Second)
					for !x.settled[i] {
						select {
						case next := <-p.events:
							if next.Kind == "status" && next.Index != nil {
								if err := x.status(next); err != nil {
									return nil, err
								}
							}
						case <-deadline:
							s.Shutdown()
							return nil, protocol.ErrUnknown
						case <-s.Done():
							return nil, protocol.ErrUnknown
						}
					}
				}
				x.closeInputs()
				result, err := f.Outcome()
				if f.State == "cancelled" {
					if ctx.Err() != nil {
						return result, ctx.Err()
					}
					return result, context.Canceled
				}
				if err != nil {
					return result, fmt.Errorf("runtime %q: %w", e.name, err)
				}
				return result, nil
			case f.Delta():
				x.preview(f)
			case f.Kind == "status" && f.Index != nil:
				if err := x.status(f); err != nil {
					return nil, err
				}
			}
		}
	}
}
