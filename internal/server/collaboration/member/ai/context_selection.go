package ai

import (
	"cmp"
	"errors"
	"slices"

	"loom/internal/server/collaboration/messaging"
)

// The selector owns history visibility and reference traversal. Prompt only
// receives the material selected for this member and this input.
type PromptData struct {
	Task       string
	Origin     string
	References []messaging.Message
	Messages   []messaging.Message
	Recent     []messaging.Message
}

// Only eligible text is offered to a policy. The policy can rank IDs,
// never modify the ledger, grant visibility or replace required inputs.
type Candidate struct {
	ID, Text, Author string
	Seq              int64
}
type ContextSelection interface {
	ID() string
	Select(current, history []Candidate, limit int) []string
}
type Background struct {
	Policy ContextSelection
	After  int64
	Limit  int
}

func detached(m messaging.Message) messaging.Message {
	m.Content = slices.Clone(m.Content)
	return m
}
func SelectContext(p *messaging.Ledger, ids []string, extra Background) (PromptData, error) {
	var data PromptData
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	expanded := map[messaging.Block]bool{}
	for _, id := range ids {
		expanded[messaging.Block{Type: "reference", MessageID: id}] = true
	}
	budget := 64000
	var expand func(*messaging.Message) error
	expand = func(m *messaging.Message) error {
		for _, b := range m.Content {
			if b.Type != "reference" {
				continue
			}
			ref := p.Message(b.MessageID)
			if ref == nil || ref.SessionID != m.SessionID || ref.Seq >= m.Seq {
				return errors.New("引用不存在或顺序无效")
			}
			if expanded[b] {
				continue
			}
			piece, err := ref.Excerpt(b)
			if err != nil {
				return err
			}
			expanded[b] = true
			budget -= len(piece.Text)
			if budget < 0 || len(expanded) > 256 {
				return errors.New("引用超出预算")
			}
			seen[ref.ID] = true
			if err := expand(&piece); err != nil {
				return err
			}
			data.References = append(data.References, detached(piece))
		}
		return nil
	}
	for _, id := range ids {
		m := p.Message(id)
		if m == nil {
			return data, errors.New("消息已撤回")
		}
		if err := expand(m); err != nil {
			return data, err
		}
		data.Messages = append(data.Messages, detached(*m))
	}
	if extra.Limit > 0 && extra.Policy != nil && len(data.Messages) > 0 {
		data.Recent = extra.selectBackground(p, data.Messages, seen, budget)
	}
	return data, nil
}

func (b Background) selectBackground(p *messaging.Ledger, messages []messaging.Message, seen map[string]bool, budget int) []messaging.Message {
	var current, history []Candidate
	eligible := map[string]int{}
	for _, m := range messages {
		current = append(current, Candidate{m.ID, m.Text, m.Sender + m.SenderSession, m.Seq})
	}
	for i, m := range p.History {
		if m.SessionID != messages[0].SessionID || seen[m.ID] || m.Seq <= b.After || m.Seq >= messages[0].Seq {
			continue
		}
		eligible[m.ID] = i
		history = append(history, Candidate{m.ID, m.Text, m.Sender + m.SenderSession, m.Seq})
	}
	var out []messaging.Message
	for _, id := range b.Policy.Select(current, history, b.Limit) {
		i, ok := eligible[id]
		if !ok {
			continue
		}
		delete(eligible, id)
		m := p.History[i]
		if len(m.Text) > budget {
			continue
		}
		budget -= len(m.Text)
		out = append(out, detached(m))
		if len(out) >= b.Limit {
			break
		}
	}
	slices.SortFunc(out, func(a, b messaging.Message) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}
