package collaboration

import (
	"errors"
	"fmt"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
)

// Resolve the route and build the prompt from the same catalog snapshot.
// A nonempty wait reason leaves the configuration editable.
func (s *Scheduler) prepareTurn(sess *Session, w *work, ledger *messaging.Ledger, queue []*messaging.Delivery) (turnPlan, string, error) {
	// A change of route or eligibility must not leave a stale waiter at the head.
	keep := false
	defer func() {
		if !keep {
			s.release(w)
		}
	}()
	e := s.workspace
	c, err := e.Catalog()
	if err != nil {
		return turnPlan{}, "", err
	}
	_, a, err := e.resolveAgent(sess, w.Agent, c)
	if err != nil {
		return turnPlan{}, "", err
	}
	ep := e.providers[a.Provider]
	if ep == nil {
		return turnPlan{}, "", unknownMachine(a.Provider)
	}
	m := ep.Machine()
	if _, registered := ep.(liveReports); registered && m.Online && s.admitted[a.Provider] != m.Generation {
		return turnPlan{}, "等待执行机完成在途核对", nil
	}
	if !w.batch.sync && !m.Online {
		return turnPlan{}, "等待执行机上线", nil
	}
	h, err := target(a, m)
	if err != nil {
		return turnPlan{}, "", err
	}
	if a.Cwd == "" {
		if w.batch.sync {
			return turnPlan{}, "", errors.New("请设置助手工作目录")
		}
		return turnPlan{}, "等待设置助手工作目录", nil
	}
	if h.QueueLimit <= 0 {
		if w.batch.sync {
			return turnPlan{}, "", errors.New("无效的队列上限")
		}
		return turnPlan{}, "等待 Runtime 注册有效的队列上限", nil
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
		return turnPlan{}, fmt.Sprintf("等待 %s / %s 队列空位", a.Provider, h.Name), nil
	}
	s.refill(pool)

	// Waiting and withdrawn deliveries never enter the prompt policy.
	if err := s.prepareInput(sess, w, ledger, queue); err != nil {
		return turnPlan{}, "", err
	}

	// Session data loaded for this turn is private to the planner.
	key := ThreadKey(w.Agent, a.Provider)
	if thread, ok := sess.Threads[key]; ok && thread.Instance != m.Instance {
		delete(sess.Threads, key)
	}
	plan, err := e.plan(sess, w.Assignment, c, a, h)
	plan.thread.Instance = m.Instance
	w.Instance = m.Instance
	plan.executor = ep
	plan.task.Generation = m.Generation
	return plan, "", err
}

func (s *Scheduler) prepareInput(p *Session, w *work, ledger *messaging.Ledger, q []*messaging.Delivery) error {
	d := q[0]
	a := p.Agents[w.Agent]
	ids := ai.FirstInput(q, ledger, p.InputHints, func(request string) bool { return s.batches[request] != nil })
	var backgroundPolicy ai.Background
	if d.Origin == "" && (a.Epoch <= 1 || a.ClearedThrough != nil) {
		backgroundPolicy = ai.Background{Policy: s.workspace.selection, Limit: p.Policy.Recent}
		if a.ClearedThrough != nil {
			backgroundPolicy.After = *a.ClearedThrough
		}
	}
	j, background, err := ai.PrepareInput(s.workspace.interaction, ledger, d, ids, p.InputHints[d.MessageID], backgroundPolicy)
	if err != nil {
		return err
	}
	w.Assignment = j
	w.Inputs = []execution.Input{{MessageIDs: ids, BackgroundIDs: background, State: "submitted"}}
	return nil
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
