package collaboration

import (
	"errors"
	"slices"
	"time"

	"loom/internal/api/execution"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
)

// Decode only against the immutable contract selected at admission.
func (e *Workspace) decodeResult(x *execution.Execution, out *TurnResult) *ai.Final {
	config := x.Config
	if out == nil || config == nil {
		return nil
	}
	policy := e.interactions[config.Interaction]
	if policy == nil {
		return nil
	}
	final := policy.Decode(out.Text, slices.Contains(config.Tools, ai.SendPermission))
	if config.Coordination != "" && e.cfg.A2A.Enabled {
		coordinator := e.coordinators[config.Coordination]
		if coordinator == nil {
			final.Invalid = errors.New("本次执行的协作策略不可用")
		} else {
			final.Coordinate(coordinator, x)
		}
	}
	return &final
}

// Live and recovered results use the same transaction. Never acknowledge
// the result before the reply, routing decisions and input facts are saved.
func (e *Workspace) commitResult(w *work, out *TurnResult, final *ai.Final) (int, string, error) {
	x := &w.Execution
	added := 0
	catalog, loadErr := e.Catalog()
	if loadErr != nil {
		return 0, "", loadErr
	}
	target := ""
	if final != nil && final.Invalid == nil && x.Config != nil && x.Config.AllowsGroup(final.Group) {
		target = final.Group
	}
	sent := false
	err := e.store.UpdatePair(w.session, target, func(p, q *Session) error {
		for _, old := range p.Executions {
			if old.ID == x.ID && (old.FinishedAt != nil || old.Confirmed) {
				return nil
			}
		}
		if x.State == "unknown" {
			return p.recordOutstanding(*x)
		}
		if err := p.record(*x); err != nil {
			return err
		}
		retryFresh := x.Resumed && x.Error == protocol.ErrNativeSessionUnavailable.Error() && !x.StopRequested && x.Epoch == p.Agents[x.Agent].Epoch && len(x.Inputs) > 0 && x.Inputs[0].State == "rejected"
		for index, input := range x.Inputs {
			for _, mid := range input.MessageIDs {
				d := p.Delivery(mid, x.MemberID)
				if input.State == "rejected" && !x.StopRequested && (retryFresh || index > 0) {
					if retryFresh {
						added++
					}
					d.State = "pending"
					d.NewTurn = index == 0 && mid == x.MessageID || index > 0
				}
				if input.State == "submitted" {
					d.State = "unknown"
				}
			}
		}
		// The cursor is the last committed position, including any actual
		// final publication. A silent finish must not reserve a position.
		defer func() {
			if p.Agents[x.Agent].Epoch == x.Epoch {
				if x.State == "completed" && w.thread.NativeID != "" && !needsReview(*x) {
					clearThread(p, x.Agent)
					th := w.thread
					th.UpdatedAt = time.Now().UTC()
					th.LastSeq = p.LastSeq
					p.Threads[ThreadKey(x.Agent, th.Provider)] = th
				} else if x.State != "cancelled" {
					clearThread(p, x.Agent)
				}
			}
		}()
		if out == nil || x.State != "completed" {
			return nil
		}
		if final == nil {
			x.Error = "交互策略已改变，无法按原规则发布最终答复"
			return p.replace(*x)
		}
		if final.Text() == "" && len(out.Outputs) == 0 {
			if final.Invalid != nil {
				x.Error = final.Invalid.Error()
				return p.replace(*x)
			}
			return nil
		}
		if !p.currentMember(x) {
			x.Error = "成员身份或上下文已失效"
			return p.replace(*x)
		}
		pending, forwarded := e.publishReply(p, q, w, out, *final, catalog)
		added += pending
		sent = forwarded
		return p.replace(*x)
	})
	if !sent || err != nil {
		target = ""
	}
	return added, target, err
}

// Only committed effects may wake another session.
func (s *Scheduler) handleResult(w *work, out *TurnResult, final *ai.Final) (int, error) {
	added, target, err := s.workspace.commitResult(w, out, final)
	if target != "" {
		s.pump(target)
	}
	return added, err
}
func (p *Session) replace(x execution.Execution) error {
	for i := range p.Executions {
		if p.Executions[i].ID == x.ID {
			p.Executions[i] = x
			return nil
		}
	}
	return errors.New("找不到对应执行")
}
func needsReview(x execution.Execution) bool {
	if x.Confirmed {
		return false
	}
	if x.State == "unknown" {
		return true
	}
	for _, i := range x.Inputs {
		if i.State == "unknown" || i.State == "submitted" {
			return true
		}
	}
	return false
}
func (s *Scheduler) finish(w *work, out *TurnResult, final *ai.Final, err error) {
	s.release(w)
	r := s.run(w.session)
	b := w.batch
	r.items = slices.DeleteFunc(r.items, func(v *work) bool { return v == w })
	w.canSteer = false
	if out != nil {
		w.Outputs = out.Outputs
	}
	if errors.Is(err, protocol.ErrNativeSessionUnavailable) {
		err = protocol.ErrNativeSessionUnavailable
	}
	err = w.Finish(err, w.text.String())
	if w.State != "unknown" {
		if w.Inputs[0].State == "submitted" {
			if w.StartedAt == nil && err != nil {
				w.Inputs[0].State = "rejected"
			} else {
				w.Inputs[0].State = "unknown"
			}
		}
		if w.PendingID != "" {
			select {
			case <-w.steer:
				w.Inputs[w.AppendIndex].State = "rejected"
				w.Error = "input_closed"
			default:
				w.Inputs[w.AppendIndex].State = "unknown"
			}
		}
	}
	added, saveErr := s.handleResult(w, out, final)
	if added > 0 && errors.Is(err, protocol.ErrNativeSessionUnavailable) {
		err = nil
	}
	err = errors.Join(err, w.routingErr)
	if saveErr != nil {
		r.blocked[w.Agent] = w.ID
		err = errors.Join(err, saveErr)
	} else {
		if needsReview(w.Execution) {
			r.blocked[w.Agent] = w.ID
		}
		if w.State != "unknown" {
			if ep, ok := s.workspace.providers[w.Config.Provider].(receipts); ok {
				ep.Acknowledge(w.ID)
			}
		}
	}
	w.text.Reset()
	r.Agents[w.Agent] = w.progress()
	if err != nil && w.State != "cancelled" {
		r.Error = err.Error()
	}
	if !w.Primary && out != nil {
		b.replies = append(b.replies, Delegation{From: w.From, To: w.Agent, Text: out.Text, Depth: w.Depth})
		out = nil
	}
	b.recordResult(out, err)
}
