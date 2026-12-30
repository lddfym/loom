package messaging

import "time"

type Delivery struct {
	Origin    string    `json:"origin_session,omitempty"`
	MessageID string    `json:"message_id"`
	MemberID  string    `json:"member_id"`
	Agent     string    `json:"agent"`
	Order     int64     `json:"order"`
	Position  int64     `json:"position"`
	NewTurn   bool      `json:"new_turn"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	Attempt   string    `json:"execution_id,omitempty"`
	Index     int       `json:"index"`
	Created   time.Time `json:"created"`
}

// Deliver is idempotent for a message and member, including skipped receipts.
func (l *Ledger) Deliver(m Message, memberID, name string, newTurn bool) (*Delivery, bool) {
	if d := l.Delivery(m.ID, memberID); d != nil {
		return d, false
	}
	l.LastOrder++
	l.Deliveries = append(l.Deliveries, Delivery{MessageID: m.ID, MemberID: memberID, Agent: name, Order: l.LastOrder, Position: l.LastOrder, NewTurn: newTurn, State: "pending", Created: m.Ts})
	return &l.Deliveries[len(l.Deliveries)-1], true
}
