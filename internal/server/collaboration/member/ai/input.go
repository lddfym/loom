package ai

import (
	"errors"
	"strings"

	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
)

// A temporary selection is private to the receiving member.
type InputHint struct {
	Selection *execution.Selection `json:"selection,omitempty"`
	Primary   bool                 `json:"primary,omitempty"`
}

// assignment is constructed only when an AI member consumes the delivery.
func assignment(m messaging.Message, name string, primary bool, h InputHint) execution.Assignment {
	j := execution.Assignment{Agent: name, Kind: "prompt", Primary: primary}
	if m.Role != "assistant" {
		return j
	}
	j.Kind, j.From, j.Depth, j.Primary = "delegate", m.Agent, m.Depth+1, false
	link := execution.Link{ExecutionID: m.ExecutionID, SessionID: m.SessionID, Relation: "delegate"}
	j.Links = []execution.Link{link}
	if h.Selection != nil {
		j.Kind, j.Primary, j.Selection = "use", h.Primary, h.Selection
	}
	return j
}

func PrepareInput(policy Interaction, p *messaging.Ledger, d *messaging.Delivery, ids []string, hint InputHint, extra Background) (execution.Assignment, []string, error) {
	m := p.Message(d.MessageID)
	if m == nil {
		return execution.Assignment{}, nil, errors.New("收件缺少原文")
	}
	primary := true
	for _, other := range p.Deliveries {
		if other.MessageID == m.ID {
			primary = other.MemberID == d.MemberID
			break
		}
	}
	j := assignment(*m, d.Agent, primary, hint)
	if j.Selection != nil || d.Origin != "" {
		extra = Background{}
	}
	data, err := SelectContext(p, ids, extra)
	if err != nil {
		return j, nil, err
	}
	data.Origin = d.Origin
	j.Origin = d.Origin
	if j.Selection != nil {
		data.Task = j.Selection.Task
		data.Recent = nil
		j.Lookup = data.Task
	} else {
		var texts []string
		for _, group := range [][]messaging.Message{data.Recent, data.References, data.Messages} {
			for _, m := range group {
				texts = append(texts, m.Text)
			}
		}
		j.Lookup = strings.Join(texts, " ")
	}
	// Only required inputs and explicit references may grant file access.
	// Compute this list before a replaceable renderer sees the messages.
	for _, group := range [][]messaging.Message{data.References, data.Messages} {
		for _, m := range group {
			j.Artifacts = append(j.Artifacts, m.Artifacts()...)
		}
	}
	var background []string
	for _, m := range data.Recent {
		background = append(background, m.ID)
	}
	j.Input = policy.Render(data)
	return j, background, nil
}
