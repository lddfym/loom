package collaboration

import (
	"errors"
	"loom/internal/server/collaboration/execution"
	"slices"
	"strings"
)

func delegate(m Message, name string) execution.Assignment {
	var files []string
	for _, b := range m.Content {
		if b.Type == "artifact" {
			files = append(files, b.Artifact)
		}
	}
	return execution.Assignment{Artifacts: files, Agent: name, Kind: "delegate", From: m.Agent, Depth: m.Depth + 1, Links: []execution.Link{{SessionID: m.SessionID, ExecutionID: m.ExecutionID, Relation: "delegate"}}}
}

// publishReply handles the messaging part of the result transaction. It has
// no scheduler or network dependencies.
func (e *Workspace) publishReply(p, q *Session, w *work, out *TurnResult, parsed parsedMessage, catalog Catalog) (int, bool) {
	x := &w.Execution
	blocks, targets, issue := parsed.resolve(p, x.Config)
	for _, file := range out.Outputs {
		blocks = append(blocks, Block{Type: "artifact", Artifact: file})
	}
	m := p.Publish(Message{ID: x.ReplyID, Role: "assistant", Kind: "reply", Sender: x.MemberID, Text: out.Text, Content: blocks, ExecutionID: x.ID, RequestID: x.RequestID, Agent: x.Agent, Depth: x.Depth, Provider: x.Config.Provider, Model: x.Config.Model})
	x.ReplyID = m.ID
	if issue != nil {
		x.Error = issue.Error()
	}
	if p.Title == "" {
		if src := p.message(x.MessageID); src != nil {
			p.Title = deriveTitle(src.Text)
		}
	}
	if issue != nil || !e.cfg.A2A.Enabled || p.Closed() || x.Epoch != p.Agents[x.Agent].Epoch {
		return 0, false
	}
	if parsed.group != "" {
		return p.route(q, m, Approval{MessageID: m.ID, Group: parsed.group}, x)
	}
	var jobs []execution.Assignment
	if strings.HasPrefix(strings.TrimSpace(out.Text), "@use ") && x.Selection == nil {
		want, err := parseSelection(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out.Text), "@use ")))
		if err != nil {
			x.Error = err.Error()
		} else {
			j := delegate(m, x.Agent)
			j.Kind = "use"
			j.Primary = x.Primary
			j.Selection = want
			jobs = append(jobs, j)
		}
	} else {
		for _, cmd := range extractDirectives(out.Text) {
			if cmd.To != "spawn" && cmd.To != "invite" {
				continue
			}
			profile, rest, ok := cutAddress(cmd.Text)
			if !ok {
				continue
			}
			name := profile
			if cmd.To == "spawn" {
				name, _, ok = cutAddress(rest)
				if !ok {
					continue
				}
			}
			if err := e.bind(p, catalog, name, AgentState{Profile: profile, Creator: x.Agent}, true); err != nil {
				w.routingErr = errors.Join(w.routingErr, err)
				x.Error = w.routingErr.Error()
				continue
			}
			if !slices.Contains(targets, name) {
				targets = append(targets, name)
			}
		}
		for _, target := range targets {
			if target != x.Agent {
				jobs = append(jobs, delegate(m, target))
			}
		}
	}

	plan := Approval{MessageID: m.ID}
	for _, j := range jobs {
		plan.Jobs = append(plan.Jobs, plannedDelivery{MemberID: p.Agents[j.Agent].ID, Job: j})
	}
	return p.route(q, m, plan, x)
}

// A deferred decision retains the entire plan, including capability selection.
// Approval and direct delivery use identical validation and materialization.
func (p *Session) route(q *Session, m Message, a Approval, x *execution.Execution) (int, bool) {
	cost := len(a.Jobs)
	if a.Group != "" {
		cost = 1
	}
	if cost == 0 {
		return 0, false
	}
	if p.AutoCount+cost > p.Policy.Limit {
		if a.Group != "" {
			if err := checkGroup(p, q, m); err != nil {
				x.Error = err.Error()
				return 0, false
			}
		}
		a.State = "waiting"
		p.Approvals = append(p.Approvals, a)
		return 0, false
	}
	pending, err := p.applyPlan(q, m, a)
	if err != nil {
		x.Error = err.Error()
		return 0, false
	}
	return pending, a.Group != ""
}

func (p *Session) applyPlan(q *Session, m Message, a Approval) (int, error) {
	if a.Group != "" {
		if err := checkGroup(p, q, m); err != nil {
			return 0, err
		}
		forward(p, q, m)
		p.AutoCount++
		return 0, nil
	}
	pending := 0
	for _, entry := range a.Jobs {
		if p.name(entry.MemberID) == "" {
			return 0, errors.New("原收件人已退出")
		}
	}
	for _, entry := range a.Jobs {
		j := entry.Job
		j.Agent = p.name(entry.MemberID)
		p.deliver(m, j, true)
		p.AutoCount++
		if p.delivery(m.ID, entry.MemberID).State == "pending" {
			pending++
		}
	}
	return pending, nil
}
