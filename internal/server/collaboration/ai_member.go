package collaboration

import (
	"context"
	"errors"
	"slices"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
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
	order, queues := member.Inboxes(p.pending())
	for k, w := range s.waiting {
		if w.session != id {
			continue
		}
		q := queues[w.MemberID]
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
	for _, memberID := range order {
		q := queues[memberID]
		name := q[0].Agent
		a, ok := p.Agents[name]
		if !ok || a.ID != memberID {
			r.Error = "收件人与当前成员身份不符"
			continue
		}
		d := q[0]
		if r.blocked[name] != "" || a.Offline || p.timedOut(a, time.Now()) || p.Closed() {
			continue
		}
		if i := slices.IndexFunc(r.items, func(w *work) bool { return w.Agent == name }); i >= 0 {
			s.appendInput(p, r.items[i], d)
			continue
		}
		mid := d.MessageID
		ledger, err := s.workspace.inputLedger(p, d)
		if err != nil {
			r.Error = err.Error()
			continue
		}
		m := ledger.Message(mid)
		if m == nil {
			r.Error = "收件缺少原文"
			continue
		}
		b := s.batches[m.RequestID]
		if d.Origin != "" {
			b = nil
		}
		if b == nil {
			b = &batch{ctx: s.ctx, count: 1, done: make(chan struct{})}
		}
		w := &work{batch: b, session: id, reservation: mid + "/" + d.MemberID, Execution: execution.Execution{MemberID: d.MemberID, Epoch: a.Epoch, MessageID: mid, RequestID: m.RequestID, CreatedAt: &d.Created, Assignment: execution.Assignment{Agent: name}, State: "pending"}}
		if old := s.waiting[w.reservation]; old != nil {
			w.pool = old.pool
		}
		plan, wait, err := s.prepareTurn(p, w, ledger, q)
		if wait != "" {
			w.Error = wait
			r.Agents[name] = w.progress()
			s.waiting[w.reservation] = w
			continue
		}
		delete(s.waiting, w.reservation)
		if err != nil {
			if b.sync || p.InputHints[d.MessageID].Selection != nil {
				_ = s.workspace.store.UpdateSession(id, func(v *Session) error {
					del := v.Delivery(d.MessageID, d.MemberID)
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
		w.Resumed = t.ResumeID != ""
		w.Evidence = plan.evidence
		w.Config = &execution.Snapshot{Members: p.participants(), Groups: plan.groups, InitWorkspace: t.InitWorkspace, Provider: plan.thread.Provider, Harness: t.Harness, Model: t.Model, Effort: t.Effort, Cwd: t.Cwd, Workflow: p.Workflow, Tools: t.Tools}
		w.Config.ContextSelection = s.workspace.selection.ID()
		w.Config.Interaction = s.workspace.interaction.ID()
		w.Lookup = ""
		w.State = "submitted"
		w.SubmittedAt = now()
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

func (s *Scheduler) appendInput(p *Session, w *work, d *messaging.Delivery) {
	if !w.canSteer || !ai.CanAppend(w.Execution, p.Agents[w.Agent].Epoch, d, p.Message(d.MessageID), p.InputHints[d.MessageID]) {
		return
	}
	// Never append to a native session whose tool grants have changed.
	c, err := s.workspace.Catalog()
	if err != nil {
		return
	}
	profile, err := grants(c, p, p.Agents[d.Agent])
	if err != nil || !slices.Equal(profile.Tools, w.Config.Tools) {
		return
	}
	data, err := ai.SelectContext(&p.Ledger, []string{d.MessageID}, ai.Background{})
	if err != nil || len(data.References) > 0 {
		return
	}
	text := s.workspace.interaction.Render(data)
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
		if s.batches[request] == b {
			delete(s.batches, request)
		}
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

func (p *Session) hint(id string, h ai.InputHint) {
	if p.InputHints == nil {
		p.InputHints = map[string]ai.InputHint{}
	}
	p.InputHints[id] = h
}
