package collaboration

import (
	"errors"
	"maps"
	"slices"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/messaging"
)

// Resolve output against the execution snapshot before the shared commit.
func (e *Workspace) publishReply(p, q *Session, w *work, out *TurnResult, final ai.Final, catalog Catalog) (int, bool) {
	x := &w.Execution
	text := final.Text
	m := messaging.Message{Role: "assistant", Kind: "reply", Sender: x.MemberID, Text: text, ExecutionID: x.ID, RequestID: x.RequestID, Agent: x.Agent, Depth: x.Depth, Provider: x.Config.Provider, Model: x.Config.Model}
	action := member.Outgoing{Message: m, NewTurn: true}
	hint := e.resolveReply(p, w, final, catalog, &action)
	if action.Group != "" {
		if err := checkGroup(p, q, action.Message); err != nil {
			x.Error = err.Error()
			action.Group = ""
		}
	}
	for _, file := range out.Outputs {
		action.Message.Content = append(action.Message.Content, messaging.Block{Type: "artifact", Artifact: file})
	}
	published, count, forwarded, err := p.commitOutgoing(q, action)
	if err != nil {
		x.Error = err.Error()
	}
	if published.ID != "" {
		x.ReplyID = published.ID
		if hint != nil {
			p.hint(published.ID, *hint)
		}
		if p.Title == "" && published.SessionID == p.ID {
			if src := p.Message(x.MessageID); src != nil {
				p.Title = deriveTitle(src.Text)
			}
		}
	}
	return count, forwarded
}

func (p *Session) routePlan(q *Session, m messaging.Message, a messaging.Approval) (int, bool, error) {
	// Only new automatic AI deliveries share an approval. A human's
	// receipt is independent, even on the same statement.
	if a.Group == "" {
		var automatic []string
		for _, id := range a.MemberIDs {
			if p.Delivery(m.ID, id) != nil {
				continue
			}
			if id == p.HumanID {
				p.deliverTo(m, id, true)
			} else if !slices.Contains(automatic, id) {
				automatic = append(automatic, id)
			}
		}
		if len(automatic) == 0 {
			return 0, false, nil
		}
		a.MemberIDs = automatic
	}
	if a.Group != "" {
		if err := checkGroup(p, q, m); err != nil {
			return 0, false, err
		}
	}
	if p.DeferIfLimited(a, p.Policy.Limit) {
		return 0, false, nil
	}
	pending, err := p.applyPlan(q, m, a)
	return pending, err == nil && a.Group != "", err
}

func (p *Session) applyPlan(q *Session, m messaging.Message, a messaging.Approval) (int, error) {
	if a.Group != "" {
		if err := checkGroup(p, q, m); err != nil {
			return 0, err
		}
		deliverToOwner(p, q, m)
		p.AutoCount++
		return 0, nil
	}
	pending := 0
	for _, id := range a.MemberIDs {
		if p.participants().Name(id) == "" {
			return 0, errors.New("原收件人已退出")
		}
	}
	for _, id := range a.MemberIDs {
		d := p.deliverTo(m, id, true)
		p.AutoCount++
		if d.State == "pending" {
			pending++
		}
	}
	return pending, nil
}

func (e *Workspace) resolveReply(p *Session, w *work, final ai.Final, catalog Catalog, action *member.Outgoing) *ai.InputHint {
	x := &w.Execution
	if final.Invalid != nil {
		x.Error = final.Invalid.Error()
		action.Message.Content = []messaging.Block{{Type: "text", Text: final.Text}}
		return nil
	}
	if final.Syntax == nil {
		if final.Text != "" {
			action.Message.Content = []messaging.Block{{Type: "text", Text: final.Text}}
		}
		return nil
	}
	directory := p.participants()
	blocks, targets, err := final.Syntax.Resolve(directory, p.History, x.Config)
	action.Message.Content = blocks
	if err != nil {
		x.Error = err.Error()
		return nil
	}
	if !e.cfg.A2A.Enabled {
		return nil
	}
	if final.Syntax.Group != "" {
		action.Group = final.Syntax.Group
		return nil
	}
	if final.Selection != "" && x.Selection == nil {
		want, err := parseSelection(final.Selection)
		if err != nil {
			x.Error = err.Error()
			return nil
		}
		action.Recipients = []string{x.MemberID}
		return &ai.InputHint{Selection: want, Primary: x.Primary}
	}
	for _, target := range targets {
		if target != x.Agent {
			action.Recipients = append(action.Recipients, directory[target])
		}
	}
	if len(final.Invitations) == 0 {
		return nil
	}
	// Stage the whole invitation batch. A bad grant must leave neither
	// a new member nor any deliveries from the rejected action.
	next := *p
	next.Agents = maps.Clone(p.Agents)
	next.Threads = maps.Clone(p.Threads)
	for _, invite := range final.Invitations {
		if err := e.bind(&next, catalog, invite.Name, ai.Binding{Profile: invite.Profile, Creator: x.Agent}, true); err != nil {
			w.routingErr = errors.Join(w.routingErr, err)
			x.Error = w.routingErr.Error()
			continue
		}
		id := next.Agents[invite.Name].ID
		if !slices.Contains(action.Recipients, id) {
			action.Recipients = append(action.Recipients, id)
		}
	}
	if w.routingErr != nil {
		action.Recipients = nil
		return nil
	}
	p.Agents, p.Threads = next.Agents, next.Threads
	return nil
}
