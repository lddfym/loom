package collaboration

import (
	"errors"
	"time"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/human"
	"loom/internal/server/collaboration/messaging"
)

func (s *Session) NewMemberID() string {
	for {
		id := NewUUID()[:8]
		if id != s.HumanID && s.name(id) == "" {
			return id
		}
	}
}
func (s *Session) name(id string) string {
	for k, m := range s.Agents {
		if m.ID == id {
			return k
		}
	}
	return ""
}
func (s *Session) Publish(m messaging.Message) messaging.Message {
	if m.ID == "" {
		m.ID = NewUUID()
	}
	if m.Ts.IsZero() {
		m.Ts = time.Now().UTC()
	}
	m.SessionID = s.ID
	return s.Ledger.Publish(m)
}

func (s *Session) deliver(m messaging.Message, name string, newTurn bool) {
	a := s.Agents[name]
	d, created := s.Ledger.Deliver(m, a.ID, name, newTurn)
	if !created {
		return
	}
	if a.IsOffline(time.Now()) {
		d.State, d.Reason = "skipped", "offline"
	} else {
		s.Triggers.ResetIdle()
	}
}
func (s *Session) pending() []*messaging.Delivery { return member.Pending(s.Deliveries) }
func (s *Session) send(in human.Draft, parsed member.Draft, mid string, q *Session) (messaging.Message, error) {
	if s.Closed() {
		return messaging.Message{}, errors.New("会话已关闭，请先重开")
	}
	out, err := in.Compose(parsed, s.DefaultAgent, s.directory(), s.History)
	if err != nil {
		return messaging.Message{}, err
	}
	out.Message.ID, out.Message.RequestID, out.Message.Sender = mid, mid, s.HumanID
	s.ResetApprovals()
	m, _, _, err := s.commitOutgoing(q, out)
	return m, err
}
func (s *Session) directory() member.Directory {
	d := make(member.Directory, len(s.Agents))
	for name, a := range s.Agents {
		d[name] = a.ID
	}
	return d
}

// Members who can be addressed, distinct from AI-only configuration targets.
func (s *Session) participants() member.Directory {
	d := s.directory()
	if s.HumanID != "" {
		d[s.humanName()] = s.HumanID
	}
	return d
}
func (s *Session) humanName() string {
	name := "Human"
	for s.Agents[name].ID != "" {
		name += "_"
	}
	return name
}

// commitOutgoing is the sole publication boundary for locally authored statements.
// The caller holds the session transaction. A statement can have no recipients.
func (s *Session) commitOutgoing(q *Session, out member.Outgoing) (messaging.Message, int, bool, error) {
	if s.Closed() {
		return messaging.Message{}, 0, false, errors.New("会话已关闭")
	}
	d := s.participants()
	if err := out.Message.ValidateContent(); err != nil {
		return messaging.Message{}, 0, false, err
	}
	if out.Message.Sender == "" || d.Name(out.Message.Sender) == "" {
		return messaging.Message{}, 0, false, errors.New("无效发言身份")
	}
	for _, id := range out.Recipients {
		if id == "" || d.Name(id) == "" {
			return messaging.Message{}, 0, false, errors.New("未知成员")
		}
	}
	if out.Group != "" {
		if err := checkGroup(s, q, out.Message, out.Recipients); err != nil {
			return messaging.Message{}, 0, false, err
		}
		if out.Group == s.ParentID {
			return s.report(q, out.Message)
		}
	}
	m := s.Publish(out.Message)
	if m.Sender != s.HumanID {
		n, forwarded, err := s.routePlan(q, m, messaging.Approval{MessageID: m.ID, MemberIDs: out.Recipients, Group: out.Group})
		return m, n, forwarded, err
	}
	if out.Group != "" {
		deliverToOwner(s, q, m, out.NewTurn)
	}
	for _, id := range out.Recipients {
		s.deliverTo(m, id, out.NewTurn)
	}
	return m, 0, false, nil
}

func (s *Session) deliverTo(m messaging.Message, id string, newTurn bool) *messaging.Delivery {
	if id == s.HumanID {
		d, _ := s.Ledger.Deliver(m, id, s.humanName(), newTurn)
		d.State = "available"
		return d
	}
	s.deliver(m, s.name(id), newTurn)
	return s.Delivery(m.ID, id)
}

func (p *Session) routePlan(q *Session, m messaging.Message, a messaging.Approval) (int, bool, error) {
	// Only new automatic AI deliveries share an approval. A human's
	// receipt is independent, even on the same statement.
	if a.Group != "" {
		if err := checkGroup(p, q, m, a.MemberIDs); err != nil {
			return 0, false, err
		}
	}

	immediate, a := p.Plan(a, p.HumanID, p.Policy.Limit)
	if immediate {
		p.deliverTo(m, p.HumanID, true)
	}
	if a.Cost() == 0 {
		return 0, false, nil
	}
	pending, err := p.applyPlan(q, m, a)
	return pending, err == nil && a.Group != "", err
}

func (p *Session) applyPlan(q *Session, m messaging.Message, a messaging.Approval) (int, error) {
	pending := 0
	directory := p.participants()
	for _, id := range a.MemberIDs {
		if directory.Name(id) == "" {
			return 0, errors.New("原收件人已退出")
		}
	}
	if a.Group != "" {
		if err := checkGroup(p, q, m, a.MemberIDs); err != nil {
			return 0, err
		}
		deliverToOwner(p, q, m, true)
	}
	for _, id := range a.MemberIDs {
		d := p.deliverTo(m, id, true)
		if d.State == "pending" {
			pending++
		}
	}
	p.Charge(a)
	return pending, nil
}
