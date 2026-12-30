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
	if a.Offline || s.timedOut(a, time.Now()) {
		d.State, d.Reason = "skipped", "offline"
	} else {
		s.Triggers.ResetIdle()
	}
}
func (s *Session) pending() []*messaging.Delivery { return member.Pending(s.Deliveries) }
func (s *Session) send(in submission, mid string) (messaging.Message, error) {
	if s.Closed() {
		return messaging.Message{}, errors.New("会话已关闭，请先重开")
	}
	out, err := human.Compose(human.Draft{PublishOnly: in.PublishOnly, Text: in.Text, Agent: in.Agent, Artifacts: in.Artifacts}, in.NewTurn, s.DefaultAgent, s.directory(), s.History)
	if err != nil {
		return messaging.Message{}, err
	}
	out.Message.ID, out.Message.RequestID, out.Message.Sender = mid, mid, s.HumanID
	s.ResetApprovals()
	m, _, _, err := s.commitOutgoing(nil, out)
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
	if out.Message.Sender == "" || d.Name(out.Message.Sender) == "" {
		return messaging.Message{}, 0, false, errors.New("无效发言身份")
	}
	for _, id := range out.Recipients {
		if id == "" || d.Name(id) == "" {
			return messaging.Message{}, 0, false, errors.New("未知成员")
		}
	}
	if out.Group != "" && out.Group == s.ParentID {
		return s.report(q, out.Message)
	}
	m := s.Publish(out.Message)
	if m.Sender != s.HumanID {
		n, forwarded, err := s.routePlan(q, m, messaging.Approval{MessageID: m.ID, MemberIDs: out.Recipients, Group: out.Group})
		return m, n, forwarded, err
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
