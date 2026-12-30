package messaging

import (
	"errors"
	"slices"
)

// Earlier-only references let one forward pass collect the complete cascade.
// Validate every dependent before removing any data.
func (p *Ledger) Withdraw(mid, author string, protected map[string]bool) error {
	if p.Message(mid) == nil {
		return errors.New("消息不存在")
	}
	remove := map[string]bool{mid: true}
	// References can only point to earlier positions, so one forward pass suffices.
	for _, m := range p.History {
		for _, b := range m.Content {
			if b.Type == "reference" && remove[b.MessageID] {
				remove[m.ID] = true
			}
		}
		if remove[m.ID] && m.Sender != author {
			return errors.New("消息已被其他成员引用或不属于本人")
		}
	}
	for id := range remove {
		if protected[id] {
			return errors.New("该消息已经作为背景提交，无法撤回")
		}
	}
	for _, d := range p.Deliveries {
		if remove[d.MessageID] && d.Attempt != "" {
			return errors.New("消息或其引用已提交，无法撤回")
		}
	}
	p.History = slices.DeleteFunc(p.History, func(m Message) bool { return remove[m.ID] })
	p.Deliveries = slices.DeleteFunc(p.Deliveries, func(d Delivery) bool { return remove[d.MessageID] })
	p.Approvals = slices.DeleteFunc(p.Approvals, func(a Approval) bool { return remove[a.MessageID] })
	return nil
}
