package collaboration

import (
	"context"
	"errors"
	"reflect"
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
	pending := p.pending()
	s.settleRequests(p, r, pending)
	order, queues := member.Inboxes(pending)
	for key, w := range s.preparing {
		if w.session != id {
			continue
		}
		q := queues[w.MemberID]
		if len(q) == 0 || q[0].MessageID != w.MessageID {
			delete(s.preparing, key)
			s.release(w)
		}
	}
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
		var running *work
		var current *execution.Execution
		for _, item := range r.items {
			if item.MemberID == memberID {
				running = item
				current = &item.Execution
				break
			}
		}
		steer := running != nil && running.canSteer && !running.renderingAppend
		var msg *messaging.Message
		if steer {
			msg = p.Message(d.MessageID)
		}
		switch a.Next(time.Now(), p.Closed() || r.blocked[name] != "", current, steer, d, msg, p.InputHints[d.MessageID]) {
		case ai.Wait:
			continue
		case ai.Append:
			s.appendInput(p, running, d)
			continue
		}
		mid := d.MessageID
		if s.preparing[mid+"/"+memberID] != nil {
			continue
		}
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
			b = &batch{ctx: s.ctx}
		}
		w := &work{batch: b, session: id, reservation: mid + "/" + d.MemberID, Execution: execution.Execution{MemberID: d.MemberID, Epoch: a.Epoch, MessageID: mid, RequestID: m.RequestID, CreatedAt: &d.Created, Assignment: execution.Assignment{Agent: name}, State: "pending"}}
		if old := s.waiting[w.reservation]; old != nil {
			w.pool = old.pool
		}
		job, wait, err := s.reserve(p, w)
		if wait != "" {
			w.Error = wait
			r.Agents[name] = w.progress()
			s.waiting[w.reservation] = w
			continue
		}
		delete(s.waiting, w.reservation)
		if err != nil {
			s.reject(w, p, err)
			continue
		}
		job.ids = s.firstInput(q, ledger, p)
		job.ledger = ledger
		job.delivery = d
		s.preparing[w.reservation] = w
		r.Agents[name] = &Progress{State: "pending"}
		s.wg.Add(1)
		go s.prepare(job)
	}
}

func (s *Scheduler) appendInput(p *Session, w *work, d *messaging.Delivery) {
	policy := s.workspace.interactions[w.Config.Interaction]
	if policy == nil {
		return
	}
	w.renderingAppend = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		allowSend := policy.SendTool() != nil
		data, err := ai.SelectContext(&p.Ledger, []string{d.MessageID}, ai.Background{})
		var text string
		if err == nil && len(data.References) == 0 {
			rendered, files, err := (protocol.Frame{Content: policy.Render(data)}).Body()
			if err == nil && len(files) == 0 {
				text = rendered
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		w.renderingAppend = false
		if s.ctx.Err() != nil || !w.canSteer || w.StopRequested || w.FinishedAt != nil {
			return
		}
		curr, err := s.workspace.GetSession(p.ID)
		if err != nil {
			return
		}
		_, queues := member.Inboxes(curr.pending())
		queue := queues[d.MemberID]
		if len(queue) == 0 {
			return
		}
		if *queue[0] != *d {
			s.pump(p.ID)
			return
		}
		if text == "" || len(text) > 16384 || curr.Closed() || curr.Policy != p.Policy || !reflect.DeepEqual(curr.Agents, p.Agents) {
			return
		}
		if !ai.CanAppend(w.Execution, curr.Agents[d.Agent].Epoch, d, curr.Message(d.MessageID), curr.InputHints[d.MessageID]) {
			return
		}
		c, err := s.workspace.Catalog()
		if err != nil {
			return
		}
		profile, err := grants(c, curr, curr.Agents[d.Agent])
		if err != nil || !slices.Equal(interactionTools(allowSend, profile.Tools), w.Config.Tools) {
			return
		}
		s.commitAppend(curr, w, d, text)
	}()
}

func (s *Scheduler) commitAppend(p *Session, w *work, d *messaging.Delivery, text string) {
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

// A synchronous caller observes the live local work caused by its request.
// Withdrawal, skipping, retries and fan-out all change the same facts.
func (s *Scheduler) settleRequests(p *Session, r *Run, pending []*messaging.Delivery) {
	if len(s.batches) == 0 {
		return
	}
	active := map[string]bool{}
	for _, w := range r.items {
		active[w.RequestID] = true
	}
	if len(pending) > 0 {
		queued := make(map[string]bool, len(pending))
		for _, d := range pending {
			if d.Origin == "" {
				queued[d.MessageID] = true
			}
		}
		for i := range p.History {
			m := &p.History[i]
			if queued[m.ID] {
				active[m.RequestID] = true
			}
		}
	}
	for request, b := range s.batches {
		if b.session != p.ID || active[request] {
			continue
		}
		delete(s.batches, request)
		if b.primary != nil {
			b.primary.Delegated = b.replies
		}
		if b.err == nil && b.primary == nil && len(b.replies) == 0 && (p.Message(request) == nil || b.ctx.Err() != nil) {
			b.err = context.Canceled
		}
		for _, d := range p.Deliveries {
			if d.MessageID == request && d.State == "skipped" && b.err == nil {
				b.err = context.Canceled
				break
			}
		}
		close(b.done)
	}
}

func (b *batch) recordResult(out *TurnResult, err error) {
	if out != nil {
		b.primary = out
	}
	b.err = errors.Join(b.err, err)
}

func (s *Scheduler) Restore() error {
	var batch []recoveryJob
	s.mu.Lock()
	err := s.collectRecovery(&batch)
	if err == nil {
		s.claimRecovery(batch)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.publishRecoveries(batch)
}

func (s *Scheduler) collectRecovery(batch *[]recoveryJob) error {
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
		if err := s.restoreExecutions(p, batch); err != nil {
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
