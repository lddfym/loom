package scheduler

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
)

// Event is local to the scheduler. Transport and replay live in worker.
type Event struct {
	Kind, ID, InputID, Text, Error string
	Stats                          *resource.Stats
	Settings                       *resource.Settings
	Request                        *protocol.ExecutionRequest
	Tool                           *protocol.ToolEvent
	Result                         *protocol.Result
	Steer, Cancelled               bool
}

// One event loop owns each pool. No process I/O runs on that loop.
type Pool struct {
	Online           func() bool
	mu               sync.Mutex
	commands         []Event
	wake             chan struct{}
	name, root       string
	local            harness.Local
	limit, closing   int
	timeout, startup time.Duration
	queue            []*execution
	active           map[string]*execution
	idle             []*harness.Resource
	done             chan harness.Completion
	closed           chan error
	emit             func(Event)
}

type execution struct {
	task       protocol.ExecutionRequest
	queued     time.Time
	bypassed   int
	lastBypass time.Time
	cancel     context.CancelFunc
	steer      chan protocol.Supplement

	inserts map[string]bool
}

func NewPool(name, root string, l harness.Local, emit func(Event)) *Pool {
	p := &Pool{wake: make(chan struct{}, 1), name: name, root: root, local: l, emit: emit, active: map[string]*execution{}, done: make(chan harness.Completion), closed: make(chan error)}
	p.configure(resource.Settings{})
	return p
}

func (p *Pool) configure(s resource.Settings) {
	p.limit = max(1, p.local.MaxConcurrency)
	if n := s.Limits[p.name]; n > 0 {
		p.limit = n
	}
	p.timeout = p.local.IdleTimeout
	if t, err := time.ParseDuration(s.IdleTimeout); err == nil && t > 0 {
		p.timeout = t
	}
	if p.timeout <= 0 {
		p.timeout = 10 * time.Minute
	}
}

func (p *Pool) size() int { return len(p.idle) + len(p.active) + p.closing }
func (p *Pool) retire(proc *harness.Resource) {
	p.closing++
	go func() { p.closed <- proc.Close() }()
}

func (p *Pool) retired(err error) {
	p.closing--
	if err != nil {
		log.Printf("%s cleanup: %v", p.name, err)
	}
}

// Post only transfers ownership. Neither connection nor scheduler waits for the other.
func (p *Pool) Post(e Event) {
	p.mu.Lock()
	p.commands = append(p.commands, e)
	p.mu.Unlock()
	p.Wake()
}
func (p *Pool) Wake() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}
func (p *Pool) Run(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			continue
		case <-p.wake:
			p.mu.Lock()
			batch := p.commands
			p.commands = nil
			p.mu.Unlock()
			for _, cmd := range batch {
				p.handle(cmd)
			}
		case res := <-p.done:
			p.finish(res)
		case err := <-p.closed:
			p.retired(err)
		case <-timer.C:
		}
		now := time.Now()
		for len(p.idle) > 0 && (p.size()-p.closing > p.limit || now.Sub(p.idle[0].IdleSince) >= p.timeout) {
			p.retire(p.idle[0])
			p.idle = p.idle[1:]
		}
		p.schedule(ctx, now)
		timer.Stop()
		if len(p.idle) > 0 {
			timer.Reset(time.Until(p.idle[0].IdleSince.Add(p.timeout)))
		}
		p.emit(Event{Kind: "stats", Stats: &resource.Stats{
			Harness: p.name, Used: len(p.active), Limit: p.limit,
			Idle: len(p.idle), Queued: len(p.queue), StartupMS: p.startup.Milliseconds(),
		}})
	}
	for _, x := range p.queue {
		p.emit(Event{Kind: "finished", ID: x.task.ID, Cancelled: true})
	}
	for _, proc := range p.idle {
		p.retire(proc)
	}
	for len(p.active)+p.closing > 0 {
		select {
		case res := <-p.done:
			if res.Resource != nil {
				p.retire(res.Resource)
				res.Resource = nil
			}
			p.finish(res)
		case err := <-p.closed:
			p.retired(err)
		}
	}
}

func (p *Pool) reject(id, reason string) {
	p.emit(Event{Kind: "finished", ID: id, Error: reason})
}

func (p *Pool) handle(f Event) {
	switch f.Kind {
	case "sync", "settings":
		p.configure(*f.Settings)
	case "execute":
		if len(p.queue) >= max(1024, p.local.Limit()*2) {
			p.reject(f.ID, "Harness queue full")
			return
		}
		if p.active[f.ID] != nil || slices.ContainsFunc(p.queue, func(x *execution) bool { return x.task.ID == f.ID }) {
			return
		}
		t := *f.Request
		if err := p.local.Validate(&t); err != nil {
			p.reject(t.ID, err.Error())
			return
		}
		p.queue = append(p.queue, &execution{task: t, queued: time.Now()})
		p.emit(Event{Kind: "queued", ID: t.ID})
	case "interrupt":
		if x := p.active[f.ID]; x != nil {
			x.cancel()
			return
		}
		for i, x := range p.queue {
			if x.task.ID == f.ID {
				p.queue = slices.Delete(p.queue, i, i+1)
				p.emit(Event{ID: f.ID, Kind: "finished", Cancelled: true})
				return
			}
		}
	case "steer":
		if x := p.active[f.ID]; x != nil && x.steer != nil {
			if x.inserts[f.InputID] {
				return
			}
			select {
			case x.steer <- protocol.Supplement{ID: f.InputID, Text: f.Text}:
				x.inserts[f.InputID] = true
				return
			default:
			}
		}
		p.emit(Event{Kind: "rejected", ID: f.ID, InputID: f.InputID, Error: "turn closed, busy or unsupported"})
	}
}

func (p *Pool) schedule(ctx context.Context, now time.Time) {
	for ctx.Err() == nil && (p.Online == nil || p.Online()) {
		// A reconnect posts saved stops before opening admission.
		p.mu.Lock()
		pending := len(p.commands) > 0
		p.mu.Unlock()
		if pending {
			return
		}
		i, k := p.next(now)
		if i < 0 {
			return
		}
		x := p.queue[i]
		p.queue = slices.Delete(p.queue, i, i+1)
		var proc *harness.Resource
		if k >= 0 {
			proc = p.idle[k]
			p.idle = slices.Delete(p.idle, k, k+1)
		}
		turn, cancel := context.WithCancel(ctx)
		x.cancel = cancel
		if p.local.Adapter.Capabilities().Steer {
			x.steer = make(chan protocol.Supplement, 1)
			x.inserts = map[string]bool{}
		}
		p.active[x.task.ID] = x
		p.emit(Event{ID: x.task.ID, Kind: "running"})
		go func() {
			defer cancel()
			p.done <- p.local.Execute(turn, x.task, proc, protocol.Stream{
				Steer:      x.steer,
				OnState:    func(state string, steer bool) { p.emit(Event{ID: x.task.ID, Kind: state, Steer: steer}) },
				OnRejected: func(id, reason string) { p.emit(Event{ID: x.task.ID, Kind: "rejected", InputID: id, Error: reason}) },
				OnDelivered: func(m protocol.Supplement) {
					p.emit(Event{ID: x.task.ID, Kind: "delivered", InputID: m.ID, Text: m.Text})
				},
				OnText: func(text string) { p.emit(Event{ID: x.task.ID, Kind: "text", Text: text}) },
				OnTool: func(tool protocol.ToolEvent) {
					tool.Detail = ""
					p.emit(Event{ID: x.task.ID, Kind: "tool", Tool: &tool})
				},
			})
		}()
	}
}

func (p *Pool) finish(r harness.Completion) {
	delete(p.active, r.ID)
	if r.Startup > 0 {
		if p.startup == 0 {
			p.startup = r.Startup
		} else {
			p.startup += (r.Startup - p.startup) / 5
		}
	}
	if r.Resource != nil {
		r.Resource.IdleSince = time.Now()
		p.idle = append(p.idle, r.Resource)
	}
	f := Event{Kind: "finished", ID: r.ID, Result: r.Result}
	f.Cancelled = errors.Is(r.Err, context.Canceled)
	if r.Err != nil {
		f.Error = r.Err.Error()
	}
	p.emit(f)
}
