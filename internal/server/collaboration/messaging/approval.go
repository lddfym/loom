package messaging

type Approval struct {
	Group     string   `json:"group,omitempty"`
	MessageID string   `json:"message_id"`
	MemberIDs []string `json:"member_ids,omitempty"`
	State     string   `json:"state"`
}

func (l *Ledger) DeferIfLimited(a Approval, limit int) bool {
	cost := len(a.MemberIDs)
	if a.Group != "" {
		cost = 1
	}
	if l.AutoCount+cost <= limit {
		return false
	}
	a.State = "waiting"
	l.Approvals = append(l.Approvals, a)
	return true
}
func (s *Ledger) ResetApprovals() {
	s.AutoCount = 0
	for i, a := range s.Approvals {
		if a.State == "waiting" {
			s.Approvals[i].State = "expired"
		}
	}
}
