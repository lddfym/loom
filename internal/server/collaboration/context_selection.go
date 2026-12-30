package collaboration

import (
	"errors"
	"fmt"
	"loom/internal/server/collaboration/execution"
	"slices"
	"strings"
)

// The selector owns history visibility and reference traversal. Prompt only
// receives the material selected for this member and this input.
type PromptData struct {
	References []Message
	Messages   []Message
	Recent     []Message
}

func selectContext(p *Session, ids []string, initial bool) (PromptData, error) {
	var data PromptData
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	budget := 64000
	var expand func(*Message) error
	expand = func(m *Message) error {
		for _, b := range m.Content {
			if b.Type != "reference" || seen[b.MessageID] {
				continue
			}
			ref := p.message(b.MessageID)
			if ref == nil || ref.Seq >= m.Seq {
				return errors.New("引用不存在或顺序无效")
			}
			budget -= len(ref.Text)
			if budget < 0 || len(seen) > 256 {
				return errors.New("引用超出预算")
			}
			seen[ref.ID] = true
			if err := expand(ref); err != nil {
				return err
			}
			data.References = append(data.References, *ref)
		}
		return nil
	}
	for _, id := range ids {
		m := p.message(id)
		if m == nil {
			return data, errors.New("消息已撤回")
		}
		if err := expand(m); err != nil {
			return data, err
		}
		data.Messages = append(data.Messages, *m)
	}
	if initial {
		for i := len(p.History) - 1; i >= 0 && len(data.Recent) < p.Policy.Recent; i-- {
			m := p.History[i]
			if seen[m.ID] || m.Seq >= data.Messages[0].Seq {
				continue
			}
			budget -= len(m.Text)
			if budget < 0 {
				break
			}
			data.Recent = append([]Message{m}, data.Recent...)
		}
	}
	return data, nil
}

func (p *Session) memberHistory(agent string) []Message {
	var out []Message
	for _, x := range p.Executions {
		if x.Agent != agent || x.Epoch != p.Agents[agent].Epoch {
			continue
		}
		for _, input := range x.Inputs {
			if input.State != "delivered" {
				continue
			}
			for _, mid := range input.MessageIDs {
				if m := p.message(mid); m != nil {
					out = append(out, *m)
				}
			}
		}
		if m := p.message(x.ReplyID); m != nil {
			out = append(out, *m)
		}
	}
	return out
}
func buildInput(data PromptData) string {
	var lines []string
	for _, m := range data.Recent {
		lines = append(lines, fmt.Sprintf("[群历史 #%d] %s", m.Seq, m.Text))
	}
	for _, m := range data.References {
		lines = append(lines, fmt.Sprintf("[引用 #%d] %s", m.Seq, m.Text))
	}
	for _, m := range data.Messages {
		text := m.Text
		if m.Role == "assistant" {
			text = "Message from @" + m.Agent + ": " + text
		}
		if len(data.Messages) > 1 {
			text = fmt.Sprintf("[#%d] %s", m.Seq, text)
		}
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n\n")
}
func jobFor(p *Session, d *Delivery, ids []string) (execution.Assignment, []string, error) {
	j := d.Job
	data, err := selectContext(p, ids, p.Agents[d.Agent].Epoch <= 1)
	if err != nil {
		return j, nil, err
	}
	j.Input = buildInput(data)
	if j.Selection != nil {
		j.Input = j.Selection.Task
	}
	for _, m := range data.References {
		for _, b := range m.Content {
			if b.Type == "artifact" && !slices.Contains(j.Artifacts, b.Artifact) {
				j.Artifacts = append(j.Artifacts, b.Artifact)
			}
		}
	}
	var background []string
	if j.Selection == nil {
		for _, m := range data.Recent {
			background = append(background, m.ID)
		}
	}
	return j, background, nil
}
