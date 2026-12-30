package collaboration

import (
	"errors"
	"slices"

	"loom/internal/api/execution"
)

type liveReports interface {
	InputEvidence(instance, id string) ([]protocol.Frame, bool)
	Reconciling(id string) bool
}

type receipts interface {
	Receipt(string) (protocol.Frame, bool)
	Acknowledge(string)
}

// Only pending work was never handed to a Runtime. Never infer permission
// to replay from a missing receipt.
func (s *Scheduler) restoreExecutions(p *Session) error {
	r := s.run(p.ID)
	for _, x := range p.Executions {
		if x.Config == nil || slices.ContainsFunc(r.items, func(w *work) bool { return w.ID == x.ID }) {
			continue
		}
		ep, _ := s.workspace.providers[x.Config.Provider].(receipts)
		var f protocol.Frame
		var ok bool
		if ep != nil {
			f, ok = ep.Receipt(x.ID)
		}
		if x.Confirmed || x.FinishedAt != nil {
			if ok {
				ep.Acknowledge(x.ID)
			}
			if needsReview(x) {
				r.blocked[x.Agent] = x.ID
			}
			continue
		}
		statuses := f.Reports
		active := false
		if !ok {
			if live, exists := ep.(liveReports); exists {
				statuses, active = live.InputEvidence(x.Instance, x.ID)
			}
		}
		changed := false
		for _, status := range statuses {
			if status.Index == nil || *status.Index < 0 || *status.Index >= len(x.Inputs) {
				continue
			}
			v := &x.Inputs[*status.Index]
			switch status.State {
			case "delivered", "rejected", "unknown":
				if v.State != "delivered" && v.State != "rejected" && v.State != status.State {
					v.State = status.State
					changed = true
				}
			}
		}
		if !ok {
			// Missing outcome blocks the lane. It cannot undo a known delivery.
			state, reason := "unknown", protocol.ErrUnknown.Error()
			if active {
				state, reason = "running", ""
				for _, f := range statuses {
					if *f.Index == 0 && (f.State == "preparing" || f.State == "queued") {
						state = f.State
					}
				}
			}
			if changed || x.State != state || x.Error != reason {
				x.State, x.Error = state, reason
				if err := s.workspace.store.UpdateSession(p.ID, func(v *Session) error {
					return v.recordOutstanding(x)
				}); err != nil {
					return err
				}
			}
			r.blocked[x.Agent] = x.ID
			continue
		}
		if x.PendingID != "" && x.AppendIndex < len(x.Inputs) && x.Inputs[x.AppendIndex].State == "submitted" {
			// A complete same-instance terminal receipt includes every accepted index.
			if len(f.Reports) == x.AppendIndex && x.Instance != "" && x.Instance == s.workspace.providers[x.Config.Provider].Machine().Instance {
				x.Inputs[x.AppendIndex].State = "rejected"
			} else {
				x.Inputs[x.AppendIndex].State = "unknown"
			}
		}
		if x.FinishedAt == nil && len(x.Inputs) > 0 && x.Inputs[0].State == "submitted" {
			x.Inputs[0].State = "unknown"
		}
		x.PendingID, x.Pending = "", ""
		_, text := x.Recover(f)
		w := &work{Execution: x, session: p.ID}
		if _, err := s.handleResult(w, &TurnResult{Text: text, Outputs: x.Outputs}); err != nil {
			return err
		}
		if needsReview(w.Execution) {
			r.blocked[x.Agent] = x.ID
		} else if r.blocked[x.Agent] == x.ID {
			delete(r.blocked, x.Agent)
		}
		ep.Acknowledge(x.ID)
	}
	s.pump(p.ID)
	return nil
}

// An operator can unblock a lane after checking the workspace. The original
// execution remains unknown, and no retry is generated.
func (s *Scheduler) Confirm(id, xid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r == nil || xid == "" {
		return errors.New("执行不存在")
	}
	agent := ""
	err := s.workspace.store.UpdateSession(id, func(sess *Session) error {
		for i, x := range sess.Executions {
			if x.ID == xid && (x.State == "unknown" || x.FinishedAt != nil) && needsReview(x) && r.blocked[x.Agent] == xid {
				if x.Config != nil {
					if live, ok := s.workspace.providers[x.Config.Provider].(liveReports); ok && live.Reconciling(xid) {
						return errors.New("执行机仍在处理或核对该轮工作")
					}
				}
				agent = x.Agent
				sess.Executions[i].Confirmed = true
				for key, th := range sess.Threads {
					if th.Agent == agent {
						delete(sess.Threads, key)
					}
				}
				return nil
			}
		}
		return errors.New("无需确认")
	})
	if err == nil {
		delete(r.blocked, agent)
		r.Error = ""
		s.pump(id)
	}
	return err
}

// Reconcile runs before Runtime resumes dispatch. Only previously submitted
// work still owned by this machine may leave its queue.
func (s *Scheduler) Reconcile(name string, reports []protocol.Frame) ([]protocol.Frame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(reports) == 0 {
		return nil, nil
	}
	sessions, err := s.workspace.ListSessions()
	if err != nil {
		return nil, err
	}
	// Only a live interaction with a complete input prefix can prove an
	// append was never received. An absent execution is not proof of that.
	active := map[string]int{}
	for _, r := range reports {
		if r.Kind == "status" && r.Index != nil && *r.Index >= 0 {
			if last, exists := active[r.ID]; !exists && *r.Index != 0 || exists && *r.Index != last+1 {
				return nil, errors.New("恢复清单输入序号不连续")
			}
			active[r.ID] = *r.Index
		}
	}
	for _, r := range reports {
		if r.Terminal() {
			delete(active, r.ID)
		}
	}
	var actions []protocol.Frame
	for _, sess := range sessions {
		for _, x := range sess.Executions {
			last, ok := active[x.ID]
			if !ok || x.Config == nil || x.Config.Provider != name || (x.Instance != "" && x.Instance != s.workspace.providers[name].Machine().Instance) || x.SubmittedAt == nil || x.FinishedAt != nil || x.Confirmed || x.StopRequested || x.State == "cancelling" {
				continue
			}
			delete(active, x.ID)
			if x.PendingID != "" && x.AppendIndex == last+1 {
				actions = append(actions, protocol.Message(x.ID, "input", x.AppendIndex, x.Pending, nil))
			}
		}
	}
	for id := range active {
		actions = append(actions, protocol.Frame{Kind: "interrupt", ID: id})
	}
	return actions, nil
}
