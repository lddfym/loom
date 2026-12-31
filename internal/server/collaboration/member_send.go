package collaboration

import (
	"context"
	"errors"
	"slices"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
)

// BindSender binds the tool to a live attempt. Recheck the binding at commit:
// an HTTP request can finish decoding after the turn has been cancelled.
func (e *Engine) BindSender(token string) ai.SendingTool {
	if e == nil || token == "" {
		return ai.SendingTool{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.runs {
		for _, w := range r.items {
			if w.authorized(token) {
				return ai.SendingTool{Interaction: w.Config.Interaction, Send: func(ctx context.Context, cmd ai.Send) (ai.Receipt, error) {
					return e.sendAsMember(ctx, w, token, cmd)
				}}
			}
		}
	}
	return ai.SendingTool{}
}

func (w *work) authorized(token string) bool {
	return w.grant != "" && w.grant == token && w.grantCtx.Err() == nil && !w.StopRequested
}

func (e *Engine) sendAsMember(ctx context.Context, w *work, token string, cmd ai.Send) (ai.Receipt, error) {
	var receipt ai.Receipt
	e.mu.Lock()
	defer e.mu.Unlock()
	if !w.authorized(token) || !e.cfg.A2A.Enabled {
		return receipt, errors.New("inactive sender")
	}
	catalog, err := e.Catalog()
	if err != nil {
		return receipt, err
	}
	var group string
	for _, id := range cmd.Recipients {
		if w.Config != nil && w.Config.AllowsGroup(id) {
			group = id
			break
		}
	}
	var content []messaging.Block
	forwarded := false
	err = e.store.UpdatePair(w.session, group, func(p, q *Session) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		a := p.Agents[w.Agent]
		profile, err := grants(catalog, p, a)
		if err != nil || !p.currentMember(&w.Execution) || a.Offline ||
			!(slices.Contains(profile.Tools, ai.SendPermission) || w.Selection != nil && slices.Contains(w.Selection.Tools, ai.SendPermission) && slices.Contains(profile.Optional.Tools, ai.SendPermission)) {
			return errors.New("member no longer permitted to send")
		}
		out, err := cmd.Compose(&w.Execution, p.participants())
		if err != nil {
			return err
		}
		if op, ok := w.operations[cmd.Operation]; ok {
			if !slices.Equal(op.content, out.Message.Content) {
				return errors.New("operation identifier already used for different content")
			}
			receipt = op.receipt
			return nil
		}
		content = out.Message.Content
		out.Message.RequestID = NewUUID()
		m, _, sent, err := p.commitOutgoing(q, out)
		forwarded = sent
		if err != nil {
			return err
		}
		receipt = p.receipt(m, q, out)
		return nil
	})
	if err != nil {
		return ai.Receipt{}, err
	}
	// The execution grant and its retry window have the same lifetime.
	if w.operations == nil {
		w.operations = map[string]operation{}
	}
	if content != nil {
		w.operations[cmd.Operation] = operation{content, receipt}
	}
	receipt.Deliveries = slices.Clone(receipt.Deliveries)
	receipt.Recipients = slices.Clone(receipt.Recipients)
	if forwarded {
		e.pump(group)
	}
	e.pump(w.session)
	return receipt, nil
}

func (p *Session) receipt(m messaging.Message, q *Session, out member.Outgoing) ai.Receipt {
	ids := out.Recipients
	if out.Group != "" {
		ids = append(slices.Clone(ids), out.Group)
	}
	result := ai.Receipt{MessageID: m.ID, Recipients: ids, Status: "published"}
	ledger := p
	if q != nil && q.ID == m.SessionID {
		ledger = q
	}
	for _, a := range ledger.Approvals {
		if a.MessageID == m.ID {
			result.Status = a.State
			break
		}
	}
	for _, id := range ids {
		var delivery *messaging.Delivery
		if id == out.Group {
			if q != nil {
				for i, d := range q.Deliveries {
					if d.MessageID == m.ID {
						delivery = &q.Deliveries[i]
						break
					}
				}
			}
		} else {
			delivery = p.Delivery(m.ID, id)
		}
		decision := ai.Decision{MemberID: id, State: result.Status}
		if delivery != nil {
			decision.State, decision.Reason = delivery.State, delivery.Reason
		}
		result.Deliveries = append(result.Deliveries, decision)
	}
	return result
}

func (p *Session) currentMember(x *execution.Execution) bool {
	a, ok := p.Agents[x.Agent]
	return ok && !p.Closed() && a.ID == x.MemberID && a.Epoch == x.Epoch
}

type operation struct {
	content []messaging.Block
	receipt ai.Receipt
}
