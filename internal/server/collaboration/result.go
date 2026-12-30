package collaboration

import (
	"errors"
	"slices"
	"strings"
	"time"

	"loom/internal/api/execution"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
)

// Live and recovered results use the same transaction. Never acknowledge
// the result before the reply, routing decisions and input facts are saved.
func (e *Workspace) commitResult(w *work, out *TurnResult) (int, string, error) {
	x := &w.Execution
	added := 0
	catalog, loadErr := e.Catalog()
	if loadErr != nil {
		return 0, "", loadErr
	}
	var final ai.Final
	target := ""
	matches := x.Config != nil && x.Config.Interaction == e.interaction.ID()
	if out != nil && matches {
		final = e.interaction.Decode(out.Text, slices.Contains(x.Config.Tools, ai.SendPermission))
		if final.Syntax != nil {
			target = final.Syntax.Group
		}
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
		if strings.TrimSpace(out.Text) == "" && len(out.Outputs) == 0 {
			x.Error = "未产生正式回复"
			return p.replace(*x)
		}
		if !matches {
			x.Error = "交互策略已改变，无法按原规则发布最终答复"
			return p.replace(*x)
		}
		if final.Text == "" && len(out.Outputs) == 0 {
			return nil
		}
		if !p.currentMember(x) {
			x.Error = "成员身份或上下文已失效"
			return p.replace(*x)
		}
		pending, forwarded := e.publishReply(p, q, w, out, final, catalog)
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
func (s *Scheduler) handleResult(w *work, out *TurnResult) (int, error) {
	added, target, err := s.workspace.commitResult(w, out)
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
func (s *Scheduler) finish(w *work, out *TurnResult, err error) {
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
	added, saveErr := s.handleResult(w, out)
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
		b.count += added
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
	s.complete(b, w.RequestID, out, err)
}
