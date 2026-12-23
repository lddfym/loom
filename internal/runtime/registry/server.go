// Package registry connects Loom to coding CLIs on machines that can make
// outbound HTTPS requests to Loom. The server never dials a client.
package registry

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"loom/internal/runtime"
)

type pending struct {
	harness string
	updates chan runtime.Update
	done    <-chan struct{}
}

// Endpoint is one named provider and its authenticated client API.
type Endpoint struct {
	name            string
	token           string
	tasks           chan runtime.Task
	mu              sync.Mutex
	active          map[string]pending
	pickup, silence time.Duration
	seen            time.Time
	machine         runtime.Machine
	changed         chan struct{}
	connected       func()
}

func New(name, token string) *Endpoint {
	return &Endpoint{name: name, token: token, changed: make(chan struct{}), tasks: make(chan runtime.Task), active: make(map[string]pending), pickup: 10 * time.Second, silence: 15 * time.Second}
}

func (e *Endpoint) Name() string { return e.name }

func (e *Endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" || e.token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+e.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/v1/poll":
		var report runtime.Machine
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&report); err != nil || report.Capacity < 1 {
			http.Error(w, "invalid harness list", 400)
			return
		}
		e.mu.Lock()
		first := time.Since(e.seen) >= 25*time.Second || !slices.EqualFunc(e.machine.Harnesses, report.Harnesses, func(a, b runtime.Harness) bool { return a.Name == b.Name && a.Primary == b.Primary })
		e.seen = time.Now()
		e.machine.Capacity = report.Capacity
		e.machine.Harnesses = report.Harnesses
		e.notify()
		connected := e.connected
		e.mu.Unlock()
		if first && connected != nil {
			connected()
		}
		select {
		case t := <-e.tasks:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(t)
		case <-time.After(20 * time.Second):
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	case "/v1/update":
		var u runtime.Update
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&u); err != nil {
			http.Error(w, "invalid update", http.StatusBadRequest)
			return
		}
		e.mu.Lock()
		p, ok := e.active[u.ID]
		if ok {
			e.seen = time.Now()
		}
		e.mu.Unlock()
		if ok {
			select {
			case p.updates <- u:
				w.WriteHeader(http.StatusNoContent)
				return
			case <-p.done:
			case <-r.Context().Done():
				return
			}
		}
		http.Error(w, "task ended", http.StatusGone)
	default:
		http.NotFound(w, r)
	}
}

// Execute leases a slot until the worker reports completion or the request ends.
func (e *Endpoint) Execute(parent context.Context, t runtime.Task, stream runtime.Stream) (*runtime.Result, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	t.ID = hex.EncodeToString(id[:])
	p := pending{updates: make(chan runtime.Update), done: ctx.Done()}

	if err := e.acquire(ctx, t, p); err != nil {
		return nil, err
	}
	defer func() {
		e.mu.Lock()
		delete(e.active, t.ID)
		e.notify()
		e.mu.Unlock()
	}()
	select {
	case e.tasks <- t:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(e.pickup):
		return nil, fmt.Errorf("runtime %q offline or busy", e.Name())
	}

	timer := time.NewTimer(e.silence)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, fmt.Errorf("runtime %q disconnected, check the project before retrying", e.Name())
		case u := <-p.updates:
			if !timer.Stop() {
				<-timer.C
			}
			timer.Reset(e.silence)
			if u.Text != "" && stream.OnText != nil {
				stream.OnText(u.Text)
			}
			if u.Tool != nil && stream.OnTool != nil {
				stream.OnTool(*u.Tool)
			}
			if u.Error != "" {
				return u.Result, fmt.Errorf("runtime %q: %s", e.Name(), u.Error)
			}
			if u.Result != nil {
				return u.Result, nil
			}
		}
	}
}

func (e *Endpoint) Machine() runtime.Machine {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshot()
}

// All slot decisions use the same snapshot, so waiting for one Harness
// never occupies a machine slot needed by another.
func (e *Endpoint) snapshot() runtime.Machine {
	m := e.machine
	m.Online = time.Since(e.seen) < 25*time.Second
	m.Used = len(e.active)
	m.Limit = m.Capacity
	if n := m.Settings.Limit; n > 0 {
		m.Limit = min(n, m.Limit)
	}
	m.Harnesses = slices.Clone(m.Harnesses)
	for i := range m.Harnesses {
		h := &m.Harnesses[i]
		h.Limit = m.Limit
		if n := m.Settings.Limits[h.Name]; n > 0 {
			h.Limit = min(n, m.Limit)
		}
		h.Used = 0
		for _, p := range e.active {
			if p.harness == h.Name {
				h.Used++
			}
		}
	}
	return m
}

func (e *Endpoint) notify() { close(e.changed); e.changed = make(chan struct{}) }

func (e *Endpoint) ConfigureMachine(settings runtime.Settings) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.machine.Settings = settings
	e.notify()
}

func (e *Endpoint) OnConnect(fn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.connected = fn
}

func (e *Endpoint) acquire(ctx context.Context, t runtime.Task, p pending) error {
	for {
		e.mu.Lock()
		m := e.snapshot()
		if err := ctx.Err(); err != nil {
			e.mu.Unlock()
			return err
		}
		if !m.Online {
			e.mu.Unlock()
			return fmt.Errorf("runtime %q offline", e.name)
		}
		// The plan already selected the target and thread. Never redirect
		// a queued task to a new default after a worker reconnects.
		i := slices.IndexFunc(m.Harnesses, func(h runtime.Harness) bool { return h.Name == t.Harness })
		if i < 0 {
			e.mu.Unlock()
			return fmt.Errorf("harness %q unavailable on runtime %q", t.Harness, e.name)
		}
		h := m.Harnesses[i]
		if m.Used < m.Limit && h.Used < h.Limit {
			p.harness = h.Name
			e.active[t.ID] = p
			e.mu.Unlock()
			return nil
		}
		changed := e.changed
		e.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
