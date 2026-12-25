package collaboration

import (
	"errors"

	"loom/internal/api/execution"
)

type receipts interface {
	Receipt(string) (protocol.Frame, bool)
	Acknowledge(string)
}

// Only pending work was never handed to a Runtime. Never infer permission
// to replay from a missing receipt.
func (s *Scheduler) restoreExecutions(sess *Session) error {
	if len(sess.Executions) == 0 {
		return nil
	}
	id := sess.ID
	r := s.runs[id]
	fresh := r == nil
	if fresh {
		r = &Run{Agents: map[string]*Progress{}, blocked: map[string]string{}}
		s.runs[id] = r
	}
	batches := map[string]*batch{}
	for _, x := range sess.Executions {
		var ep receipts
		if x.Config != nil {
			ep, _ = s.Engine.providers[x.Config.Provider].(receipts)
		}
		if ep != nil && (x.FinishedAt != nil || x.Confirmed) {
			// A crash after persisting the result can lose only the ACK.
			if _, ok := ep.Receipt(x.ID); ok {
				ep.Acknowledge(x.ID)
			}
			continue
		}
		switch x.State {
		case "pending":
			if !fresh {
				continue
			}
			b := batches[x.RequestID]
			if b == nil {
				b = &batch{ctx: s.ctx, remaining: s.Engine.cfg.A2A.MaxTurns, done: make(chan struct{})}
				for _, other := range sess.Executions {
					if other.RequestID == x.RequestID && len(other.Links) > 0 && other.Links[0].SessionID == id {
						b.remaining--
					}
				}
				batches[x.RequestID] = b
			}
			b.count++
			r.items = append(r.items, &work{Execution: x, session: id, batch: b})
			r.Active = true
			continue
		case "submitted", "preparing", "queued", "running", "cancelling":
			if !fresh {
				continue
			}
			x.State = "unknown"
			x.Error = protocol.ErrUnknown.Error()
		case "unknown":
			if x.Confirmed {
				continue
			}
		default:
			continue
		}
		if x.Config == nil {
			return errors.New("执行记录缺少配置")
		}

		var f protocol.Frame
		var known bool
		if ep != nil {
			f, known = ep.Receipt(x.ID)
		}
		if !known {
			r.blocked[x.Agent] = x.ID
		} else {
			// The socket can disappear before either running or delivered reaches us.
			if (f.Result != nil || f.State == "running") && x.Input != "" {
				role := "user"
				if x.Kind == "wake" || x.Kind == "use" {
					role = "system"
				}
				_, err := s.Engine.store.AppendMessage(Message{ID: "input-" + x.ID, SourceID: x.MessageID, ExecutionID: x.ID, RequestID: x.RequestID, SessionID: id, Agent: x.Agent, Provider: x.Config.Provider, Model: x.Config.Model, Role: role, Kind: x.Kind, Text: x.Input, From: x.From, Depth: x.Depth})
				if err != nil {
					return err
				}
				x.Input = ""
			}
			for _, input := range f.Reports {
				if x.PendingID == "" || input.InputID != x.PendingID || input.Op != "steer" {
					continue
				}
				if input.State == "delivered" {
					_, err := s.Engine.store.AppendMessage(Message{ID: x.PendingID, ExecutionID: x.ID, RequestID: x.RequestID, SessionID: id, Agent: x.Agent, Provider: x.Config.Provider, Model: x.Config.Model, Role: "user", Kind: "steer", Text: x.Pending})
					if err != nil {
						return err
					}
				}
				if input.State == "delivered" || input.State == "rejected" {
					x.Pending = ""
					x.PendingID = ""
				}
			}
			kind, text := x.Recover(f)
			if text != "" {
				_, err := s.Engine.store.AppendMessage(Message{ID: x.ID, ExecutionID: x.ID, RequestID: x.RequestID, SessionID: id, Agent: x.Agent, Provider: x.Config.Provider, Model: x.Config.Model, Role: "assistant", Kind: kind, Text: text})
				if err != nil {
					return err
				}
			}

			delete(r.blocked, x.Agent)
			r.Agents[x.Agent] = &Progress{ID: x.ID, State: x.State, Error: x.Error}
			if len(r.blocked) == 0 {
				r.Error = ""
			}
		}
		if known || fresh {
			if err := s.save(&work{Execution: x, session: id}); err != nil {
				return err
			}
			if known {
				ep.Acknowledge(x.ID)
			}
		}
	}
	s.pump(id)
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
	err := s.Engine.store.UpdateSession(id, func(sess *Session) error {
		for i, x := range sess.Executions {
			if x.ID == xid && x.State == "unknown" && r.blocked[x.Agent] == xid {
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
	sessions, err := s.Engine.ListSessions()
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, sess := range sessions {
		for _, x := range sess.Executions {
			if x.Config != nil && x.Config.Provider == name && x.SubmittedAt != nil && x.FinishedAt == nil && !x.Confirmed && !x.StopRequested && x.State != "cancelling" {
				keep[x.ID] = true
			}
		}
	}
	var stops []protocol.Frame
	for _, r := range reports {
		if r.Kind == "status" && !keep[r.ID] {
			stops = append(stops, protocol.Frame{Kind: "interrupt", ID: r.ID})
		}
	}
	return stops, nil
}
