package messaging

import "slices"

type Approval struct {
	Group     string   `json:"group,omitempty"`
	MessageID string   `json:"message_id"`
	MemberIDs []string `json:"member_ids,omitempty"`
	State     string   `json:"state"`
}

// Plan separates an immediate human receipt from the indivisible automatic
// batch. Approval and delivery writes share the caller's transaction.
func (l *Ledger) Plan(a Approval, human string, limit int) (bool, Approval) {
	var immediate bool
	var ids []string
	for _, id := range a.MemberIDs {
		if l.Delivery(a.MessageID, id) != nil {
			continue
		}
		if id == human {
			immediate = true
			continue
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	a.MemberIDs = ids
	if cost := a.Cost(); cost > 0 && l.AutoCount+cost > limit {
		a.State = "waiting"
		l.Approvals = append(l.Approvals, a)
		return immediate, Approval{}
	}
	return immediate, a
}

func (a Approval) Cost() int {
	n := len(a.MemberIDs)
	if a.Group != "" {
		n++
	}
	return n
}

// Charge only after all recipients and the group representative are valid.
func (l *Ledger) Charge(a Approval) {
	if a.State == "waiting" {
		l.AutoCount = 0
	}
	l.AutoCount += a.Cost()
}

func (s *Ledger) ResetApprovals() {
	s.AutoCount = 0
	s.ExpireApprovals("")
}

// Expire the entire automatic decision, including any co-recipients.
// An empty group selects all pending decisions in this ledger.
func (s *Ledger) ExpireApprovals(group string) {
	for i, a := range s.Approvals {
		if a.State == "waiting" && (group == "" || a.Group == group) {
			s.Approvals[i].State = "expired"
		}
	}
}
