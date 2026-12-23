package collaboration

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Scheduler owns asynchronous turns, their progress, and automatic wakeups.
// The lock serializes admission and wakeup decisions, never a Harness turn.
type Scheduler struct {
	Engine *Engine
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	runs   map[string]*Run
	wg     sync.WaitGroup
}

type submission struct {
	ID, Text, Agent string
	wake            bool
}

type Progress struct{ State, Text, Error string }

type Run struct {
	Active bool
	Error  string
	Agents map[string]*Progress
	cancel context.CancelFunc
}

func NewScheduler(parent context.Context, eng *Engine) *Scheduler {
	ctx, cancel := context.WithCancel(parent)
	return &Scheduler{Engine: eng, ctx: ctx, cancel: cancel, runs: make(map[string]*Run)}
}

func (s *Scheduler) Close() {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

// Snapshot returns a copy safe to read after the lock is released.
func (s *Scheduler) Snapshot(id string) *Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r == nil {
		return nil
	}
	out := &Run{Active: r.Active, Error: r.Error, Agents: make(map[string]*Progress, len(r.Agents))}
	for key, p := range r.Agents {
		item := *p
		out.Agents[key] = &item
	}
	return out
}

func (s *Scheduler) Active(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	return r != nil && r.Active
}

func (s *Scheduler) Start(id, agent, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if r := s.runs[id]; r != nil && r.Active {
		return ErrBusy
	}
	if s.Engine.DefaultProvider() == "" {
		return errors.New("没有可用的 Runtime，请先接入执行机")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("empty message")
	}
	if _, err := s.Engine.GetSession(id); err != nil {
		return err
	}
	s.start(submission{ID: id, Agent: agent, Text: text})
	return nil
}

func (s *Scheduler) Stop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil && r.Active {
		r.cancel()
	}
}

func (s *Scheduler) DeleteSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil && r.Active {
		return ErrBusy
	}
	if err := s.Engine.DeleteSession(id); err != nil {
		return err
	}
	delete(s.runs, id)
	return nil
}

func (s *Scheduler) SetTask(id string, task Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if r := s.runs[id]; r != nil && r.Active && task.Closed() {
		return errors.New("请先停止当前执行或等待执行结束")
	}
	session, err := s.Engine.GetSession(id)
	if err != nil {
		return err
	}
	if err := s.Engine.SetTask(id, task); err != nil {
		return err
	}
	if task.Closed() && session.ParentID != "" {
		return s.wake(session.ParentID)
	}
	if task.Status == "waiting" {
		return s.wake(id)
	}
	return nil
}

// Caller holds s.mu, including when a child finishes concurrently.
func (s *Scheduler) start(in submission) {
	ctx, cancel := context.WithCancel(s.ctx)
	run := &Run{Active: true, cancel: cancel, Agents: make(map[string]*Progress)}
	s.runs[in.ID] = run
	s.wg.Add(1)
	go s.execute(ctx, run, in)
}

func (s *Scheduler) execute(ctx context.Context, r *Run, in submission) {
	defer s.wg.Done()
	defer r.cancel()
	_, err := s.Engine.Ask(ctx, in.ID, in.Text, AskOptions{
		Agent: in.Agent, Wake: in.wake,
		OnTurnStart: func(name, kind string, depth int) {
			s.mu.Lock()
			defer s.mu.Unlock()
			r.Agents[name] = &Progress{State: "running"}
		},
		OnText: func(name, text string) {
			s.mu.Lock()
			defer s.mu.Unlock()
			r.Agents[name].Text += text
		},
		OnTurnEnd: func(name string, err error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			p := r.Agents[name]
			p.Text = ""
			p.State = "done"
			if err != nil {
				p.Error = err.Error()
				p.State = "failed"
			}
			if ctx.Err() != nil {
				p.State = "stopped"
			}
		},
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	r.Active = false
	if err != nil {
		r.Error = err.Error()
	}
	if ctx.Err() != nil {
		r.Error = "执行已停止"
	} else if err == nil {
		if err := s.wake(in.ID); err != nil {
			r.Error = err.Error()
		}
	}
}

// Only an explicit wait enables an automatic owner turn. Claim it before
// starting so repeated deliveries and subsequent turns cannot retrigger it.
func (s *Scheduler) wake(id string) error {
	if s.ctx.Err() != nil {
		return nil
	}
	if r := s.runs[id]; r != nil && r.Active {
		return nil
	}
	parent, err := s.Engine.GetSession(id)
	if err != nil {
		return err
	}
	if parent.Task == nil || parent.Task.Status != "waiting" {
		return nil
	}
	children, err := s.Engine.Children(id)
	if err != nil || len(children) == 0 {
		return err
	}
	for _, child := range children {
		if !child.Task.Closed() || child.PendingDelivery {
			return nil
		}
	}
	// A restart can restore deliveries before the execution machine reconnects.
	_, owner, err := s.Engine.agentState(parent, parent.Task.Owner)
	if err != nil {
		return err
	}
	if _, _, _, err := s.Engine.target(owner); err != nil {
		return nil
	}
	task := *parent.Task
	task.Status = "active"
	if err := s.Engine.SetTask(id, task); err != nil {
		return err
	}
	s.start(submission{ID: id, Agent: task.Owner, wake: true, Text: "所有直接子任务均已结束。请核对交付或取消记录，按原目标和验收条件继续工作。"})
	return nil
}

func (s *Scheduler) Restore() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	sessions, err := s.Engine.ListSessions()
	if err != nil {
		return err
	}
	for _, child := range sessions {
		if child.PendingDelivery {
			if err := s.Engine.Deliver(child.ID); err != nil {
				return err
			}
		}
	}
	for _, p := range sessions {
		if p.Task != nil && p.Task.Status == "waiting" {
			if err := s.wake(p.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
