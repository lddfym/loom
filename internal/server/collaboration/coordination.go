package collaboration

import (
	"errors"
)

func checkGroup(p, q *Session, m Message) error {
	if q == nil || q.Closed() || p.Closed() || m.Sender != p.Agents[p.coordinator()].ID || !(p.ParentID == q.ID || q.ParentID == p.ID) {
		return errors.New("仅负责人可向开放的直接父群或子群发送消息")
	}
	for _, b := range m.Content {
		if b.Type == "reference" || b.Type == "mention" || b.Type == "group" && b.Group != q.ID {
			return errors.New("跨群消息需独立完整，不能混用群内引用或多个收件地址")
		}
	}
	return nil
}
func forward(p, q *Session, m Message) {
	if q.message(m.ID) != nil {
		return
	}
	owner := q.coordinator()
	j := delegate(m, owner)
	m.Agent = "群 " + p.ID
	m.Sender = ""
	m.ExecutionID = ""
	m.Kind = "group"
	m.RequestID = NewUUID()
	m = q.Publish(m)
	q.deliver(m, j, true)
}
