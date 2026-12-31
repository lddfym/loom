package collaboration

import (
	"context"
	"errors"
	"sync"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/session"
)

// Scheduler serializes work per (session, agent) across all submissions.
// The lock serializes admission and wakeup decisions, never a Harness turn.
type Scheduler struct {
	admitted   map[string]uint64
	recovered  map[string]execution.Pool
	recovering map[string]bool
	workspace  *Workspace
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	runs       map[string]*Run
	wg         sync.WaitGroup
	windows    map[execution.Pool]*execution.Window
	batches    map[string]*batch
	preparing  map[string]*work
	waiting    map[string]*work
	waking     map[execution.Pool]bool
}

type Progress struct {
	ID, State, Text, Error, Pending string
	CanSteer                        bool
}

func (w *work) progress() *Progress {
	return &Progress{ID: w.ID, State: w.State, Text: w.text.String(), Error: w.Error, Pending: w.Pending, CanSteer: w.canSteer}
}

type Run struct {
	Active  bool
	Error   string
	Agents  map[string]*Progress
	items   []*work
	blocked map[string]string
}

func newScheduler(parent context.Context, eng *Workspace) *Scheduler {
	ctx, cancel := context.WithCancel(parent)
	s := &Scheduler{workspace: eng, ctx: ctx, cancel: cancel, runs: map[string]*Run{}, windows: map[execution.Pool]*execution.Window{}, waking: map[execution.Pool]bool{}}

	s.recovering = map[string]bool{}
	s.batches = map[string]*batch{}
	s.preparing = map[string]*work{}
	s.waiting = map[string]*work{}
	return s
}

func (s *Scheduler) Close() { s.mu.Lock(); s.cancel(); s.mu.Unlock(); s.wg.Wait() }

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
	seen := map[string]bool{}
	for _, w := range r.items {
		if !seen[w.Agent] {
			out.Agents[w.Agent] = w.progress()
			seen[w.Agent] = true
		}
	}
	return out
}

func (s *Scheduler) Active(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	return r != nil && r.Active
}

func (s *Scheduler) Stop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil {
		err := s.workspace.store.UpdateSession(id, func(p *Session) error {
			for _, d := range p.pending() {
				d.State, d.Reason = "skipped", "manual"
			}
			return nil
		})
		if err != nil {
			r.Error = err.Error()
		}
		for _, w := range r.items {
			s.stopWork(w)
		}
		s.pump(id)
	}
}

func (s *Scheduler) DeleteSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil && (r.Active || len(r.blocked) > 0) {
		return ErrBusy
	}
	if err := s.workspace.deleteSession(id); err != nil {
		return err
	}
	delete(s.runs, id)
	return nil
}

func (s *Scheduler) UpdateSession(id string, v session.Settings) error {
	return s.UpdateWithHandoff(id, v, false)
}
func (s *Scheduler) UpdateWithHandoff(id string, v session.Settings, transfer bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}

	if r := s.runs[id]; r != nil && (r.Active || len(r.blocked) > 0) {
		p, err := s.workspace.GetSession(id)
		if err != nil {
			return err
		}
		if p.Owner != v.Owner {
			return ErrBusy
		}
		if v.Closed() {
			return errors.New("请先停止当前执行或等待执行结束")
		}
	}
	return s.workspace.saveSettings(id, v, transfer)
}

func (s *Scheduler) execute(ctx context.Context, sess *Session, w *work, j execution.Assignment, plan turnPlan) {
	defer s.wg.Done()
	if timeout := s.workspace.cfg.TurnTimeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := s.runTurn(ctx, sess, w, j, plan)
	s.mu.Lock()
	w.cancel(nil)
	w.canSteer = false
	// Keep the member occupied, close the input lane and release the shared
	// scheduler lock before entering the model-specific output policy.
	s.mu.Unlock()
	final := s.workspace.decodeResult(&w.Execution, res)
	s.mu.Lock()
	var batch []recoveryJob
	s.finish(w, res, final, err)
	s.pump(sess.ID)
	r := s.runs[sess.ID]
	if errors.Is(err, protocol.ErrUnknown) {
		// A quick reconnect can finish registration before this goroutine
		// persists the disconnect. Check any receipt already reported.
		if sess, loadErr := s.workspace.GetSession(sess.ID); loadErr == nil {
			if restoreErr := s.restoreExecutions(sess, &batch); restoreErr != nil {
				r.Error = restoreErr.Error()
				batch = nil
			} else {
				s.claimRecovery(batch)
			}
		}
	}
	s.mu.Unlock()
	// Per-lane failures are retained on Run for the operator and next restore.
	s.publishRecoveries(batch)
}
