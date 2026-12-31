package collaboration

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
)

// A preparation has a window reservation but no execution identity.
// Only the scheduler reads or changes the reservation and live queues.
type preparation struct {
	work       *work
	session    *Session
	catalog    Catalog
	binding    ai.Binding
	harness    resource.Harness
	instance   string
	generation uint64
	executor   protocol.Executor
	ledger     *messaging.Ledger
	delivery   *messaging.Delivery
	ids        []string
}

func (s *Scheduler) reserve(sess *Session, w *work) (*preparation, string, error) {
	// A change of route or eligibility must not leave a stale waiter at the head.
	keep := false
	defer func() {
		if !keep {
			s.release(w)
		}
	}()
	e := s.workspace
	if _, err := e.forPolicy(sess.Policy); err != nil {
		return nil, "", err
	}
	c, err := e.Catalog()
	if err != nil {
		return nil, "", err
	}
	_, a, err := e.resolveAgent(sess, w.Agent, c)
	if err != nil {
		return nil, "", err
	}
	ep := e.providers[a.Provider]
	if ep == nil {
		return nil, "", unknownMachine(a.Provider)
	}
	m := ep.Machine()
	if _, registered := ep.(liveReports); registered && m.Online && s.admitted[a.Provider] != m.Generation {
		return nil, "等待执行机完成在途核对", nil
	}
	if !w.batch.sync && !m.Online {
		return nil, "等待执行机上线", nil
	}
	h, err := target(a, m)
	if err != nil {
		return nil, "", err
	}
	if a.Cwd == "" {
		if w.batch.sync {
			return nil, "", errors.New("请设置助手工作目录")
		}
		return nil, "等待设置助手工作目录", nil
	}
	if h.QueueLimit <= 0 {
		if w.batch.sync {
			return nil, "", errors.New("无效的队列上限")
		}
		return nil, "等待 Runtime 注册有效的队列上限", nil
	}
	pool := execution.Pool{Runtime: a.Provider, Harness: h.Name, Generation: m.Generation}
	if w.pool != pool {
		s.release(w)
	}
	keep = true
	w.pool = pool
	q := s.windows[pool]
	if q == nil {
		q = &execution.Window{}
		s.windows[pool] = q
	}
	if !q.Reserve(h.QueueLimit, sess.ID, execution.Execution{ID: w.reservation, CreatedAt: w.CreatedAt}) {
		return nil, fmt.Sprintf("等待 %s / %s 队列空位", a.Provider, h.Name), nil
	}
	s.refill(pool)

	return &preparation{work: w, session: sess, catalog: c, binding: a, harness: h, instance: m.Instance, generation: m.Generation, executor: ep}, "", nil
}

func (s *Scheduler) firstInput(queue []*messaging.Delivery, ledger *messaging.Ledger, p *Session) []string {
	return ai.FirstInput(queue, ledger, p.InputHints, func(request string) bool { return s.batches[request] != nil })
}

// Only snapshot data and the policy implementations enter this phase.
func (e *Workspace) render(job *preparation) (turnPlan, execution.Assignment, []string, error) {
	p := *job.session
	d, a := job.delivery, job.binding
	var extra ai.Background
	if d.Origin == "" && (a.Epoch <= 1 || a.ClearedThrough != nil) {
		extra = ai.Background{Policy: e.selection, Limit: p.Policy.Recent}
		if a.ClearedThrough != nil {
			extra.After = *a.ClearedThrough
		}
	}
	j, background, err := ai.PrepareInput(e.interaction, job.ledger, d, job.ids, p.InputHints[d.MessageID], extra)
	if err != nil {
		return turnPlan{}, j, nil, err
	}
	key := ThreadKey(d.Agent, a.Provider)
	if th, ok := p.Threads[key]; ok && th.Instance != job.instance {
		p.Threads = maps.Clone(p.Threads)
		delete(p.Threads, key)
	}
	plan, err := e.plan(&p, j, job.catalog, a, job.harness)
	plan.thread.Instance = job.instance
	plan.executor = job.executor
	plan.task.Generation = job.generation
	return plan, j, background, err
}

var errStale = errors.New("成员输入已变更")

func (s *Scheduler) prepare(job *preparation) {
	defer s.wg.Done()
	env, _ := s.workspace.forPolicy(job.session.Policy)
	plan, j, background, err := env.render(job)
	s.mu.Lock()
	defer s.mu.Unlock()
	w, p := job.work, job.session
	if s.preparing[w.reservation] != w {
		return
	}
	delete(s.preparing, w.reservation)
	if s.ctx.Err() != nil {
		s.release(w)
		return
	}
	if w.batch.ctx.Err() != nil {
		s.reject(w, p, w.batch.ctx.Err())
		return
	}
	if current, loadErr := s.workspace.Catalog(); loadErr != nil {
		s.reject(w, p, loadErr)
		return
	} else if !reflect.DeepEqual(current, job.catalog) || !job.available() {
		s.release(w)
		s.pump(p.ID)
		return
	}
	if err != nil {
		latest, loadErr := s.workspace.GetSession(p.ID)
		if loadErr == nil && !s.valid(job, latest, background) {
			s.release(w)
			s.pump(p.ID)
			return
		}
		s.reject(w, p, err)
		return
	}
	if wf, ok := s.workspace.workflows.Get(job.binding.Workflow); !ok || wf.Hash != plan.workflowHash {
		s.release(w)
		s.pump(p.ID)
		return
	}
	t := plan.task
	w.Assignment = j
	w.Instance = job.instance
	w.Inputs = []execution.Input{{MessageIDs: job.ids, BackgroundIDs: background, State: "submitted"}}
	w.ID = NewUUID()
	w.Resumed = t.ResumeID != ""
	w.Evidence = plan.evidence
	w.Config = &execution.Snapshot{
		Members: p.participants(), Groups: plan.groups, OwnerID: p.Agents[p.coordinator()].ID,
		InitWorkspace: t.InitWorkspace, Provider: plan.thread.Provider, Harness: t.Harness, Model: t.Model,
		Effort: t.Effort, Cwd: t.Cwd, Workflow: job.binding.Workflow, Tools: t.Tools,
		ContextSelection: env.selection.ID(), Interaction: env.interaction.ID(), Coordination: p.Policy.Coordination,
	}
	w.Lookup = ""
	w.State = "submitted"
	w.SubmittedAt = now()
	err = s.workspace.store.UpdateSession(p.ID, func(current *Session) error {
		if !s.valid(job, current, background) {
			return errStale
		}
		return current.record(w.Execution)
	})
	if errors.Is(err, errStale) {
		s.release(w)
		s.pump(p.ID)
		return
	}
	if err != nil {
		s.reject(w, p, err)
		return
	}
	ctx, cancel := context.WithCancelCause(w.batch.ctx)
	w.cancel = cancel
	w.steer = make(chan protocol.Supplement, 1)
	r := s.run(p.ID)
	r.items = append(r.items, w)
	s.wg.Add(1)
	go s.execute(ctx, p, w, w.Assignment, plan)
}

func (job *preparation) available() bool {
	m := job.executor.Machine()
	h, err := target(job.binding, m)
	if err != nil || m.Generation != job.generation || m.Instance != job.instance {
		return false
	}
	old := job.harness
	h.Stats, old.Stats = resource.Stats{}, resource.Stats{}
	return reflect.DeepEqual(old, h)
}

// Recheck the selected member and prefix inside the submission write.
// Unrelated members may complete work while this input is being rendered.
func (s *Scheduler) valid(job *preparation, p *Session, background []string) bool {
	w, old := job.work, job.session
	a := p.Agents[w.Agent]
	if p.Closed() || a.IsOffline(time.Now()) || s.run(p.ID).blocked[w.Agent] != "" ||
		!reflect.DeepEqual(old.Agents, p.Agents) || p.Settings != old.Settings || p.Policy != old.Policy || p.Used != old.Used || p.MaxAgents != old.MaxAgents {
		return false
	}
	_, inbox := member.Inboxes(p.pending())
	q := inbox[w.MemberID]
	if len(q) == 0 || *q[0] != *job.delivery {
		return false
	}
	ledger := job.ledger
	if job.delivery.Origin == "" {
		ledger = &p.Ledger
	}
	if !slices.Equal(job.ids, s.firstInput(q, ledger, p)) {
		return false
	}
	for _, id := range background {
		if p.Message(id) == nil {
			return false
		}
	}
	return true
}

func (s *Scheduler) reject(w *work, p *Session, err error) {
	if w.batch.sync || p.InputHints[w.MessageID].Selection != nil {
		err = errors.Join(err, s.workspace.store.UpdateSession(p.ID, func(v *Session) error {
			if d := v.Delivery(w.MessageID, w.MemberID); d != nil && d.State == "pending" {
				d.State, d.Reason = "rejected", err.Error()
			}
			return nil
		}))
	}
	s.release(w)
	r := s.run(p.ID)
	r.Error = err.Error()
	r.Agents[w.Agent] = &Progress{State: "pending", Error: err.Error()}
	if w.batch.sync {
		w.batch.recordResult(nil, err)
		s.pump(p.ID)
	}
}

func (s *Scheduler) release(w *work) {
	pool := w.pool
	w.pool = execution.Pool{}
	if q := s.windows[pool]; q != nil {
		q.Remove(w.reservation)
		if q.Empty() {
			delete(s.windows, pool)
		} else {
			s.refill(pool)
		}
	}
}

// Defer cross-session work until the current state transition has committed.
// Recheck capacity and the oldest eligible session under the same lock.
func (s *Scheduler) refill(pool execution.Pool) {
	if s.ctx.Err() != nil || s.waking[pool] || s.windows[pool].Next() == "" {
		return
	}
	s.waking[pool] = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.waking, pool)
		if q := s.windows[pool]; q != nil {
			if id := q.Next(); id != "" {
				s.pump(id)
			}
		}
	}()
}
