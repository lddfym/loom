package messaging

type Ledger struct {
	History    []Message  `json:"history,omitempty"`
	Deliveries []Delivery `json:"deliveries,omitempty"`
	LastOrder  int64      `json:"last_order"`
	LastSeq    int64      `json:"last_seq"`
	Approvals  []Approval `json:"approvals,omitempty"`
	AutoCount  int        `json:"auto_count"`
}

func (l *Ledger) Publish(m Message) Message {
	l.LastSeq++
	m.Seq = l.LastSeq
	l.History = append(l.History, m)
	return m
}
func (s *Ledger) Message(id string) *Message {
	for i := range s.History {
		if s.History[i].ID == id {
			return &s.History[i]
		}
	}
	return nil
}
func (s *Ledger) Delivery(mid, member string) *Delivery {
	for i := range s.Deliveries {
		d := &s.Deliveries[i]
		if d.MessageID == mid && d.MemberID == member {
			return d
		}
	}
	return nil
}
