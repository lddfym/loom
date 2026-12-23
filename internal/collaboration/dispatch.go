package collaboration

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type job struct {
	use                     *selection
	agent, text, from, kind string
	depth                   int
	primary                 bool
}

// A leading address starts a list of assignments. Preserve unaddressed
// multiline prompts, including code examples, as a single message.
func (e *Engine) assignments(sess *Session, prompt, fallback string) ([]job, error) {
	if !strings.HasPrefix(prompt, "@") {
		return []job{{agent: fallback, text: prompt, kind: "prompt", primary: true}}, nil
	}
	var jobs []job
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
			jobs = append(jobs, job{agent: name, text: msg, kind: "prompt", primary: len(jobs) == 0})
		} else {
			jobs[len(jobs)-1].text += "\n" + line
		}
	}
	return jobs, nil
}

type completion struct {
	job
	result *TurnResult
	err    error
}

// Only the dispatcher mutates the queue, per-agent occupancy and shared
// delegation budget. Workers never wait for another worker, even on A→B→A.
func (e *Engine) dispatch(ctx context.Context, sess *Session, jobs []job, opts AskOptions, requestID string, remaining *int) (*TurnResult, error) {
	busy := map[string]bool{}
	done := make(chan completion)
	var primary *TurnResult
	var replies []Delegation
	var failures []error
	pending := jobs
	for len(pending) > 0 || len(busy) > 0 {
		waiting := pending[:0]
		for _, j := range pending {
			if ctx.Err() != nil {
				break
			}
			if busy[j.agent] {
				waiting = append(waiting, j)
				continue
			}
			busy[j.agent] = true
			if opts.OnTurnStart != nil {
				opts.OnTurnStart(j.agent, j.kind, j.depth)
			}
			go func(j job) {
				snapshot, err := e.store.GetSession(sess.ID)
				var res *TurnResult
				if err == nil {
					res, err = e.runTurn(ctx, snapshot, j, opts, requestID)
				}
				done <- completion{j, res, err}
			}(j)
		}
		pending = waiting
		if len(busy) == 0 {
			break
		}
		c := <-done
		delete(busy, c.agent)
		if c.primary {
			primary = c.result
		}
		if opts.OnTurnEnd != nil {
			opts.OnTurnEnd(c.agent, c.err)
		}
		if c.err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", c.agent, c.err))
			e.event(sess.ID, TurnEvent{Type: "request.error", RequestID: requestID, Agent: c.agent, Error: c.err.Error()})
			continue
		}
		if !c.primary {
			replies = append(replies, Delegation{From: c.from, To: c.agent, Depth: c.depth, Text: c.result.Text})
		}
		if body, ok := strings.CutPrefix(strings.TrimSpace(c.result.Text), "@use "); ok {
			want, err := parseSelection(body)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if c.use != nil || *remaining <= 0 {
				failures = append(failures, errors.New("自主调用不能递归或超出轮数限制"))
				continue
			}
			*remaining--
			pending = append(pending, job{agent: c.agent, kind: "use", use: want, text: want.Task, depth: c.depth, primary: c.primary})
			continue
		}
		if !e.cfg.A2A.Enabled || ctx.Err() != nil {
			continue
		}
		for _, d := range parseDelegations(c.result.Text, append(names(sess), "spawn", "invite"), c.agent) {
			if c.depth >= e.cfg.A2A.MaxDepth || *remaining <= 0 {
				e.event(sess.ID, TurnEvent{Type: "a2a.limit", Agent: c.agent, RequestID: requestID, Detail: "delegation depth or count limit reached"})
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
				name, msg, err := e.spawn(sess, c.agent, d.Text)
				if err != nil {
					failures = append(failures, fmt.Errorf("@%s: %w", c.agent, err))
					_, _ = e.store.AppendMessage(Message{SessionID: sess.ID, Role: "system", Kind: "agent.denied", Agent: c.agent, Text: err.Error(), RequestID: requestID})
					e.event(sess.ID, TurnEvent{Type: "agent.denied", RequestID: requestID, Agent: c.agent, Error: err.Error()})
					continue
				}
				d.To, d.Text = name, msg
				e.event(sess.ID, TurnEvent{Type: "agent.created", RequestID: requestID, Agent: c.agent, Detail: name})
			}
			e.event(sess.ID, TurnEvent{Type: "a2a.delegate", Agent: c.agent, RequestID: requestID, Detail: c.agent + " -> " + d.To})
			pending = append(pending, job{agent: d.To, from: c.agent, text: d.Text, kind: "delegate", depth: c.depth + 1})
		}
	}
	if primary != nil {
		primary.Delegated = replies
	}
	if ctx.Err() != nil {
		return primary, ctx.Err()
	}
	return primary, errors.Join(failures...)
}
