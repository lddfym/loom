package collaboration

import (
	"errors"
	"fmt"
	"strings"

	"loom/internal/server/collaboration/execution"
)

// A leading address starts a list of assignments. Preserve unaddressed
// multiline prompts, including code examples, as a single message.
func (e *Engine) assignments(sess *Session, prompt, fallback string) ([]execution.Assignment, error) {
	if !strings.HasPrefix(prompt, "@") {
		return []execution.Assignment{{Agent: fallback, Input: prompt, Kind: "prompt", Primary: true}}, nil
	}
	var jobs []execution.Assignment
	fenced := false
	for _, line := range strings.Split(prompt, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(trimmed, "@") {
			name, msg, ok := cutAddress(trimmed[1:])
			if !ok {
				return nil, fmt.Errorf("expected @name message, got %q", trimmed)
			}
			if _, ok := sess.Agents[name]; !ok {
				return nil, fmt.Errorf("unknown agent %q", name)
			}
			jobs = append(jobs, execution.Assignment{Agent: name, Input: msg, Kind: "prompt", Primary: len(jobs) == 0})
		} else {
			jobs[len(jobs)-1].Input += "\n" + line
		}
	}
	return jobs, nil
}

// Follow-up work enters the same per-recipient queue as user messages.
func (e *Engine) followups(sess *Session, c execution.Execution, answer string, remaining *int) ([]execution.Assignment, error) {
	requestID := c.RequestID
	var pending []execution.Assignment
	var failures []error
	if body, ok := strings.CutPrefix(strings.TrimSpace(answer), "@use "); ok {
		want, err := parseSelection(body)
		if err != nil {
			return nil, err
		}
		if c.Selection != nil || *remaining <= 0 {
			return nil, errors.New("自主调用不能递归或超出轮数限制")
		}
		*remaining--
		pending = append(pending, execution.Assignment{Agent: c.Agent, Kind: "use", Selection: want, Input: want.Task, Depth: c.Depth, Primary: c.Primary})
		return pending, nil
	}
	if !e.cfg.A2A.Enabled {
		return pending, nil
	}
	for _, d := range parseDelegations(answer, append(names(sess), "spawn", "invite"), c.Agent) {
		if c.Depth >= e.cfg.A2A.MaxDepth || *remaining <= 0 {
			e.event(sess.ID, TurnEvent{Type: "a2a.limit", Agent: c.Agent, RequestID: requestID, Detail: "delegation depth or count limit reached"})
			break
		}
		*remaining--
		if d.To == "invite" {
			// Reuse the same cap and grant checks as delegation to a new alias.
			name, text, ok := cutAddress(d.Text)
			if !ok {
				failures = append(failures, errors.New("格式为 @invite 助手名 任务"))
				continue
			}
			if _, exists := sess.Agents[name]; exists {
				d.To, d.Text = name, text
			} else {
				d.To, d.Text = "spawn", name+" "+name+" "+text
			}
		}
		if d.To == "spawn" {
			name, msg, err := e.spawn(sess, c.Agent, d.Text)
			if err != nil {
				failures = append(failures, fmt.Errorf("@%s: %w", c.Agent, err))
				_, _ = e.store.AppendMessage(Message{SessionID: sess.ID, Role: "system", Kind: "agent.denied", Agent: c.Agent, Text: err.Error(), RequestID: requestID})
				e.event(sess.ID, TurnEvent{Type: "agent.denied", RequestID: requestID, Agent: c.Agent, Error: err.Error()})
				continue
			}
			d.To, d.Text = name, msg
			e.event(sess.ID, TurnEvent{Type: "agent.created", RequestID: requestID, Agent: c.Agent, Detail: name})
		}
		e.event(sess.ID, TurnEvent{Type: "a2a.delegate", Agent: c.Agent, RequestID: requestID, Detail: c.Agent + " -> " + d.To})
		pending = append(pending, execution.Assignment{Agent: d.To, From: c.Agent, Input: d.Text, Kind: "delegate", Depth: c.Depth + 1})
	}
	return pending, errors.Join(failures...)
}
