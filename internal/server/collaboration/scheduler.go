package collaboration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/execution"
)

// Scheduler serializes work per (session, agent) across all submissions.
// The lock serializes admission and wakeup decisions, never a Harness turn.
type Scheduler struct {
	Engine  *Engine
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	runs    map[string]*Run
	wg      sync.WaitGroup
	windows map[execution.Pool]*execution.Window
	waking  map[execution.Pool]bool
}

type submission struct {
	links           []execution.Link
	Artifacts       []string
	ID, Text, Agent string
	wake            bool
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

func newScheduler(parent context.Context, eng *Engine) *Scheduler {
	ctx, cancel := context.WithCancel(parent)
	s := &Scheduler{Engine: eng, ctx: ctx, cancel: cancel, runs: map[string]*Run{}, windows: map[execution.Pool]*execution.Window{}, waking: map[execution.Pool]bool{}}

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

func (s *Scheduler) Start(id, agent, text string, artifacts ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.submit(s.ctx, submission{ID: id, Agent: agent, Text: text, Artifacts: artifacts}, false)
	return err
}

func (s *Scheduler) submit(ctx context.Context, in submission, synchronous bool) (*batch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.Engine.DefaultProvider() == "" {
		return nil, errors.New("没有可用的 Runtime，请先接入执行机")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, errors.New("empty message")
	}
	sess, err := s.Engine.GetSession(in.ID)
	if err != nil {
		return nil, err
	}
	if in.Agent == "" {
		in.Agent = sess.DefaultAgent
	}
	if _, ok := sess.Agents[in.Agent]; !ok {
		return nil, errors.New("未知助手")
	}
	jobs, err := s.Engine.assignments(sess, text, in.Agent)
	if err != nil {
		return nil, err
	}
	for i := range jobs {
		jobs[i].Artifacts = slices.Clone(in.Artifacts)
	}
	if in.wake {
		jobs[0].Kind = "wake"
		jobs[0].Links = in.links
	}
	b := &batch{ctx: ctx, sync: synchronous, remaining: s.Engine.cfg.A2A.MaxTurns, done: make(chan struct{})}
	if err = s.enqueue(in.ID, NewUUID(), "", text, jobs, b); err != nil {
		return nil, err
	}
	s.pump(in.ID)
	return b, nil
}

func (s *Scheduler) Stop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil {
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
	if err := s.Engine.deleteSession(id); err != nil {
		return err
	}
	delete(s.runs, id)
	return nil
}

func (s *Scheduler) UpdateSession(id string, v SessionSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return s.updateSession(id, v, "")
}

func (s *Scheduler) updateSession(id string, v SessionSettings, source string) error {
	if r := s.runs[id]; r != nil && (r.Active || len(r.blocked) > 0) && v.Closed() {
		return errors.New("请先停止当前执行或等待执行结束")
	}
	session, err := s.Engine.GetSession(id)
	if err != nil {
		return err
	}
	if err := s.Engine.saveSettings(id, v, source); err != nil {
		return err
	}
	if v.Closed() && session.ParentID != "" {
		return s.wake(session.ParentID)
	}
	if v.Status == "waiting" {
		return s.wake(id)
	}
	return nil
}

// The first outstanding execution for each agent owns its turn. No session
// lock or process is held while waiting for another agent.
func (s *Scheduler) pump(id string) {
	r := s.runs[id]
	if r == nil || s.ctx.Err() != nil {
		return
	}
	busy := map[string]bool{}
	for _, w := range slices.Clone(r.items) {
		if w.cancel != nil {
			busy[w.Agent] = true
			continue
		}
		if w.State == "withdrawn" || w.State == "cancelling" || w.batch.ctx.Err() != nil {
			s.finish(w, nil, context.Canceled)
			continue
		}
		if busy[w.Agent] {
			continue
		}
		if r.blocked[w.Agent] != "" {
			w.Error = "上一项结果待确认"
			continue
		}
		w.Error = ""
		sess, err := s.Engine.GetSession(id)
		if err != nil {
			s.finish(w, nil, err)
			continue
		}
		plan, wait, err := s.prepareTurn(sess, w)
		if err != nil {
			s.finish(w, nil, err)
			continue
		}
		if wait != "" {
			busy[w.Agent] = true
			w.Error = wait
			continue
		}
		t := plan.task
		w.Config = &execution.Snapshot{InitWorkspace: t.InitWorkspace, Provider: plan.thread.Provider, Harness: t.Harness, Model: t.Model, Effort: t.Effort, Cwd: t.Cwd, Workflow: sess.Workflow, Tools: t.Tools}
		w.State = "submitted"
		w.SubmittedAt = now()
		if err = s.save(w); err != nil {
			s.finish(w, nil, err)
			continue
		}
		busy[w.Agent] = true
		ctx, cancel := context.WithCancelCause(w.batch.ctx)
		w.cancel = cancel
		w.steer = make(chan protocol.Supplement, 1)
		s.wg.Add(1)
		go s.execute(ctx, sess, w, w.Assignment, plan)
	}
}

func (s *Scheduler) execute(ctx context.Context, sess *Session, w *work, j execution.Assignment, plan turnPlan) {
	defer s.wg.Done()
	if timeout := s.Engine.cfg.TurnTimeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := s.runTurn(ctx, sess, w, j, plan)
	s.mu.Lock()
	defer s.mu.Unlock()
	w.cancel(nil)
	s.finish(w, res, err)
	s.pump(sess.ID)
	r := s.runs[sess.ID]
	if errors.Is(err, protocol.ErrUnknown) {
		// A quick reconnect can finish registration before this goroutine
		// persists the disconnect. Check any receipt already reported.
		if sess, loadErr := s.Engine.GetSession(sess.ID); loadErr == nil {
			if restoreErr := s.restoreExecutions(sess); restoreErr != nil {
				r.Error = restoreErr.Error()
			}
		}
	}
	if !r.Active && len(r.blocked) == 0 {
		if wakeErr := s.wake(sess.ID); wakeErr != nil {
			r.Error = wakeErr.Error()
		}
	}
}

func (s *Scheduler) finish(w *work, res *TurnResult, err error) {
	s.release(w)
	id, b := w.session, w.batch
	r := s.runs[id]
	w.canSteer = false
	if res != nil {
		w.Outputs = res.Outputs
	}
	err = w.Finish(err, w.text.String(), res != nil)
	if w.State == "unknown" {
		r.blocked[w.Agent] = w.ID
	}
	if saveErr := s.save(w); saveErr != nil {
		r.blocked[w.Agent] = w.ID
		r.Error = saveErr.Error()
		err = errors.Join(err, saveErr)
	} else if w.Config != nil && w.State != "unknown" {
		if ep, ok := s.Engine.providers[w.Config.Provider].(receipts); ok {
			ep.Acknowledge(w.ID)
		}
	}
	r.items = slices.DeleteFunc(r.items, func(v *work) bool { return v == w })
	r.Active = len(r.items) > 0
	w.text.Reset()
	r.Agents[w.Agent] = w.progress()
	if w.Primary && res != nil {
		b.primary = res
	}
	if err == nil && w.State == "completed" && res != nil && s.ctx.Err() == nil {
		if !w.Primary {
			b.replies = append(b.replies, Delegation{From: w.From, To: w.Agent, Depth: w.Depth, Text: res.Text})
		}
		sess, e := s.Engine.GetSession(id)
		if body, ok := strings.CutPrefix(strings.TrimSpace(res.Text), "@session "); e == nil && ok {
			e = s.coordinate(sess, w, body)
		} else if e == nil {
			jobs, followErr := s.Engine.followups(sess, w.Execution, res.Text, &b.remaining)
			e = errors.Join(followErr, s.enqueue(id, w.RequestID, w.ID, "", jobs, b))
		}
		err = e
	}
	if err != nil {
		b.err = errors.Join(b.err, err)
		if w.State != "cancelled" {
			r.Error = err.Error()
		}
		s.Engine.event(id, TurnEvent{Type: "request.error", RequestID: w.RequestID, Agent: w.Agent, Error: err.Error()})
	}
	b.count--
	if b.count == 0 {
		if b.primary != nil {
			b.primary.Delegated = b.replies
		}
		close(b.done)
	}
}

// Only an explicit wait enables an automatic owner turn. Claim it before
// starting so repeated deliveries and subsequent turns cannot retrigger it.
func (s *Scheduler) wake(id string) error {
	if s.ctx.Err() != nil {
		return nil
	}
	if r := s.runs[id]; r != nil && (r.Active || len(r.blocked) > 0) {
		return nil
	}
	parent, err := s.Engine.GetSession(id)
	if err != nil {
		return err
	}
	if parent.Status != "waiting" {
		return nil
	}
	children, err := s.Engine.Children(id)
	if err != nil || len(children) == 0 {
		return err
	}
	var links []execution.Link
	for _, child := range children {
		if child.ResultExecution != "" {
			links = append(links, execution.Link{SessionID: child.ID, ExecutionID: child.ResultExecution, Relation: "aggregate"})
		}
		if !child.Closed() || child.PendingDelivery {
			return nil
		}
	}
	// A restart can restore deliveries before the execution machine reconnects.
	_, owner, err := s.Engine.agentState(parent, parent.coordinator())
	if err != nil {
		return err
	}
	ep := s.Engine.providers[owner.Provider]
	if ep == nil {
		return nil
	}
	if _, err := target(owner, ep.Machine()); err != nil {
		return nil
	}
	_, err = s.submit(s.ctx, submission{ID: id, Agent: parent.coordinator(), wake: true, links: links, Text: "所有直接子会话均已关闭。请核对回传内容，按会话目标和验收条件继续工作。"}, false)
	return err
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
		if err := s.restoreExecutions(p); err != nil {
			return err
		}
		if p.Status == "waiting" {
			if err := s.wake(p.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
