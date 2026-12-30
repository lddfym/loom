package collaboration

import (
	"context"
	"errors"
	"loom/internal/api/execution"
	"loom/internal/server/collaboration/execution"
	"slices"
	"time"
)

func (s *Scheduler) run(id string) *Run {
	if s.runs[id] == nil {
		s.runs[id] = &Run{Agents: map[string]*Progress{}, blocked: map[string]string{}}
	}
	return s.runs[id]
}

// pump holds the admission lock. The inbox is derived from persisted
// deliveries. Only submitted attempts have live goroutines or execution IDs.
func (s *Scheduler) pump(id string) {
	if s.ctx.Err() != nil {
		return
	}
	p, err := s.workspace.GetSession(id)
	if err != nil {
		return
	}
	r := s.run(id)
	queues := map[string][]*Delivery{}
	var order []string
	for _, d := range p.inbox() {
		if len(queues[d.Agent]) == 0 {
			order = append(order, d.Agent)
		}
		queues[d.Agent] = append(queues[d.Agent], d)
	}
	for k, w := range s.waiting {
		if w.session != id {
			continue
		}
		q := queues[w.Agent]
		if len(q) == 0 || q[0].MessageID != w.MessageID {
			s.release(w)
			delete(s.waiting, k)
		}
	}
	for agent, v := range r.Agents {
		if v.State == "pending" {
			delete(r.Agents, agent)
		}
	}
	r.Active = len(queues) > 0 || len(r.items) > 0
	for _, name := range order {
		a := p.Agents[name]
		q := queues[name]
		d := q[0]
		if r.blocked[name] != "" || a.Offline || p.timedOut(a, time.Now()) || p.Closed() {
			continue
		}
		if i := slices.IndexFunc(r.items, func(w *work) bool { return w.Agent == name }); i >= 0 {
			s.appendInput(p, r.items[i], d)
			continue
		}
		mid := d.MessageID
		m := p.message(mid)
		if m == nil {
			r.Error = "收件缺少原文"
			continue
		}
		b := s.batches[m.RequestID]
		if b == nil {
			b = &batch{ctx: s.ctx, count: 1, done: make(chan struct{})}
		}
		ids := []string{mid}
		if !b.sync && d.Job.Selection == nil {
			for _, next := range q[1:] {
				if next.NewTurn || len(next.Job.Artifacts) > 0 || next.Job.Selection != nil || s.batches[p.message(next.MessageID).RequestID] != nil {
					break
				}
				ids = append(ids, next.MessageID)
			}
		}
		j, background, err := jobFor(p, d, ids)
		w := &work{batch: b, session: id, reservation: mid + "/" + d.MemberID, Execution: execution.Execution{MemberID: d.MemberID, Epoch: a.Epoch, MessageID: mid, RequestID: m.RequestID, CreatedAt: &d.Created, Assignment: j, State: "pending"}}
		if old := s.waiting[w.reservation]; old != nil {
			w.pool = old.pool
		}
		var plan turnPlan
		var wait string
		if err == nil {
			plan, wait, err = s.prepareTurn(p, w)
		}
		if wait != "" {
			w.Error = wait
			r.Agents[name] = w.progress()
			s.waiting[w.reservation] = w
			continue
		}
		delete(s.waiting, w.reservation)
		if err != nil {
			if b.sync || d.Job.Selection != nil {
				_ = s.workspace.store.UpdateSession(id, func(v *Session) error {
					del := v.delivery(d.MessageID, d.MemberID)
					del.State = "rejected"
					del.Reason = err.Error()
					return nil
				})
			}
			s.release(w)
			r.Error = err.Error()
			r.Agents[name] = &Progress{State: "pending", Error: err.Error()}
			if b.sync {
				s.complete(b, m.RequestID, nil, err)
			}
			continue
		}
		t := plan.task
		w.ID = NewUUID()
		w.ReplyID = NewUUID()
		w.Resumed = t.ResumeID != ""
		w.Evidence = plan.evidence
		members := make(map[string]string, len(p.Agents))
		for name, agent := range p.Agents {
			members[name] = agent.ID
		}
		w.Config = &execution.Snapshot{Members: members, Groups: plan.groups, InitWorkspace: t.InitWorkspace, Provider: plan.thread.Provider, Harness: t.Harness, Model: t.Model, Effort: t.Effort, Cwd: t.Cwd, Workflow: p.Workflow, Tools: t.Tools}
		w.State = "submitted"
		w.SubmittedAt = now()
		w.Inputs = []execution.Input{{MessageIDs: ids, BackgroundIDs: background, State: "submitted"}}
		if err = s.save(w); err != nil {
			s.release(w)
			r.Error = err.Error()
			if b.sync {
				s.complete(b, m.RequestID, nil, err)
			}
			continue
		}
		ctx, cancel := context.WithCancelCause(b.ctx)
		w.cancel = cancel
		w.steer = make(chan protocol.Supplement, 1)
		r.items = append(r.items, w)
		s.wg.Add(1)
		go s.execute(ctx, p, w, w.Assignment, plan)
	}
}

func (s *Scheduler) appendInput(p *Session, w *work, d *Delivery) {
	if !w.canSteer || w.StopRequested || d.NewTurn || len(d.Job.Artifacts) > 0 || w.Epoch != p.Agents[w.Agent].Epoch || w.Inputs[len(w.Inputs)-1].State != "delivered" && w.AppendIndex > 0 {
		return
	}
	// Never append to a native session whose tool grants have changed.
	c, err := s.workspace.Catalog()
	if err != nil {
		return
	}
	profile, err := grants(c, p, p.Agents[d.Agent])
	if err != nil || !slices.Equal(profile.Tools, w.Config.Tools) || w.Selection != nil {
		return
	}
	data, err := selectContext(p, []string{d.MessageID}, false)
	if err != nil || len(data.References) > 0 {
		return
	}
	text := buildInput(data)
	if len(text) > 16384 {
		return
	}
	old := w.Execution
	w.AppendIndex++
	w.Pending = text
	w.PendingID = d.MessageID
	w.Inputs = append(w.Inputs, execution.Input{MessageIDs: []string{d.MessageID}, State: "submitted"})
	if err := s.save(w); err != nil {
		w.Execution = old
		s.run(p.ID).Error = err.Error()
		return
	}
	w.steer <- protocol.Supplement{ID: d.MessageID, Index: w.AppendIndex, Text: text}
}

func (s *Scheduler) complete(b *batch, request string, out *TurnResult, err error) {
	if out != nil {
		b.primary = out
	}
	b.err = errors.Join(b.err, err)
	b.count--
	if b.count == 0 {
		delete(s.batches, request)
		if b.primary != nil {
			b.primary.Delegated = b.replies
		}
		close(b.done)
	}
}

func (s *Scheduler) Restore() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.workspace.ListSessions()
	if err != nil {
		return err
	}
	// Freeze the generations before reading occupancy. A concurrent registration
	// needs its own restore pass before it may submit a first frame.
	ready := map[string]uint64{}
	for name, ep := range s.workspace.providers {
		if _, ok := ep.(liveReports); ok {
			if m := ep.Machine(); m.Online {
				ready[name] = m.Generation
			}
		}
	}
	s.restoreCapacity(all)
	// Recoveries can publish across groups. Freeze every unresolved lane
	// before any recovered result is allowed to wake a different session.
	for _, p := range all {
		for _, x := range p.Executions {
			if x.Config == nil || x.Confirmed || (x.FinishedAt != nil && !needsReview(x)) {
				continue
			}
			r := s.run(p.ID)
			if !slices.ContainsFunc(r.items, func(w *work) bool { return w.ID == x.ID }) {
				r.blocked[x.Agent] = x.ID
			}
		}
	}
	s.admitted = ready
	for _, p := range all {
		if p.skipOffline(time.Now()) {
			if err := s.workspace.store.UpdateSession(p.ID, func(v *Session) error { v.skipOffline(time.Now()); return nil }); err != nil {
				return err
			}
		}
		if err := s.restoreExecutions(p); err != nil {
			return err
		}
	}
	return nil
}

// Rebuild the outstanding part of the registration window before pumping
// any session. The old connection can only release its own generation.
func (s *Scheduler) restoreCapacity(sessions []*Session) {
	for id, pool := range s.recovered {
		if q := s.windows[pool]; q != nil {
			q.Remove(id)
			if q.Empty() {
				delete(s.windows, pool)
			}
		}
	}
	s.recovered = map[string]execution.Pool{}
	for _, p := range sessions {
		for _, x := range p.Executions {
			if x.Config == nil || x.FinishedAt != nil || x.Confirmed {
				continue
			}
			ep := s.workspace.providers[x.Config.Provider]
			probe, ok := ep.(interface{ AwaitingStart(string) bool })
			if !ok || !probe.AwaitingStart(x.ID) {
				continue
			}
			m := ep.Machine()
			if !m.Online || m.Instance != x.Instance {
				continue
			}
			pool := execution.Pool{Runtime: x.Config.Provider, Harness: x.Config.Harness, Generation: m.Generation}
			if r := s.runs[p.ID]; r != nil && slices.ContainsFunc(r.items, func(w *work) bool { return w.ID == x.ID && w.pool == pool }) {
				continue
			}
			if s.windows[pool] == nil {
				s.windows[pool] = &execution.Window{}
			}
			s.windows[pool].Hold(x.ID)
			s.recovered[x.ID] = pool
		}
	}
}
