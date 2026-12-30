package collaboration

import (
	"errors"
	"strings"

	"loom/internal/server/collaboration/messaging"
)

// A team owner's posts in the parent are associated with the originating
// attempt privately. Only the parent stores the body and assigns a position.
type ProjectPost struct {
	MessageID   string `json:"message_id"`
	ExecutionID string `json:"execution_id"`
	Actor       string `json:"actor"`
}

func checkGroup(p, q *Session, m messaging.Message) error {
	if q == nil || q.Closed() || p.Closed() || !(p.ParentID == q.ID || q.ParentID == p.ID) ||
		(m.Sender != p.Agents[p.coordinator()].ID) {
		return errors.New("仅负责人可向开放的直接父群或子群发送消息")
	}
	for _, b := range m.Content {
		if b.Type == "mention" || b.Type == "group" && b.Group != q.ID || b.Type == "reference" && p.ParentID == q.ID {
			return errors.New("跨群消息需独立完整，不能混用群内引用或多个收件地址")
		}
	}
	return nil
}

// A project post is consumed in the owner's single queue. No statement is
// published in the team session. Only a reference crosses the storage boundary.
func deliverToOwner(project, team *Session, m messaging.Message) {
	name := team.coordinator()
	team.deliver(m, name, true)
	team.Delivery(m.ID, team.Agents[name].ID).Origin = project.ID
}

// The member chooses the audience. The session fixes the representative's
// signature. Never publish the internal name or the private attempt in P.
func (team *Session) report(project *Session, m messaging.Message) (messaging.Message, int, bool, error) {
	if err := checkGroup(team, project, m); err != nil {
		return messaging.Message{}, 0, false, err
	}
	link := ProjectPost{Actor: m.Sender, ExecutionID: m.ExecutionID}
	m.Sender, m.SenderSession = "", team.ID
	m.Agent = "团队 " + team.ID[:8]
	m.ExecutionID, m.SourceID, m.RequestID, m.Provider, m.Model = "", "", NewUUID(), "", ""
	m.Kind = "group"
	// Only structured addressing is removed. Literal MCP text stays intact.
	var text strings.Builder
	var content []messaging.Block
	for _, b := range m.Content {
		if b.Type != "group" {
			content = append(content, b)
			text.WriteString(b.Text)
		}
	}
	m.Content = content
	m.Text = text.String()
	m = project.Publish(m)
	link.MessageID = m.ID
	team.ProjectPosts = append(team.ProjectPosts, link)
	n, _, err := project.routePlan(nil, m, messaging.Approval{MessageID: m.ID, MemberIDs: []string{project.Agents[project.coordinator()].ID}})
	return m, 0, n > 0, err
}

func (e *Workspace) inputLedger(p *Session, d *messaging.Delivery) (*messaging.Ledger, error) {
	if d.Origin == "" {
		return &p.Ledger, nil
	}
	if d.Origin != p.ParentID || p.Agents[p.coordinator()].ID != d.MemberID {
		return nil, errors.New("原团队代表已变更")
	}
	project, err := e.GetSession(d.Origin)
	if err != nil {
		return nil, err
	}
	// The selector receives the originating history for same-session references.
	// Background selection is disabled for a representative's external input.
	return &messaging.Ledger{History: project.History, Deliveries: p.Deliveries}, nil
}
