package collaboration

import (
	"errors"

	"time"
)

func (s *Engine) Withdraw(id, mid string) error {
	return s.change(id, func(p *Session) error {
		if p.Message(mid) == nil || p.Closed() {
			return errors.New("消息不存在或已关闭")
		}
		protected := map[string]bool{}
		for _, x := range p.Executions {
			for _, input := range x.Inputs {
				for _, id := range input.BackgroundIDs {
					protected[id] = true
				}
			}
		}
		return p.Ledger.Withdraw(mid, p.HumanID, protected)
	})
}

func (s *Engine) DeliveryAction(id, mid, member, action string, risk bool) error {
	return s.change(id, func(p *Session) error {
		d := p.Delivery(mid, member)
		if d == nil || p.Closed() {
			return errors.New("收件不存在或会话已关闭")
		}
		switch action {
		case "skip":
			if d.State != "pending" || d.Attempt != "" {
				return errors.New("只能跳过尚未提交的收件")
			}
			d.State = "skipped"
			d.Reason = "manual"
		case "redeliver":
			a := p.Agents[d.Agent]
			if a.Offline || p.timedOut(a, time.Now()) {
				return errors.New("成员未上线")
			}
			if d.State == "unknown" && risk {
				for i, x := range p.Executions {
					if x.ID == d.Attempt {
						if x.FinishedAt == nil && !x.Confirmed {
							return errors.New("请先核对执行结果")
						}
						p.Executions[i].Confirmed = true
						clearThread(p, d.Agent)
					}
				}
			} else if d.State != "skipped" || d.Reason != "offline" {
				return errors.New("不能重投或需要确认重复风险")
			}
			p.LastOrder++
			d.Position = p.LastOrder
			p.Triggers.ResetIdle()
			d.NewTurn = true
			d.State = "pending"
			d.Reason = ""
			d.Created = time.Now().UTC()
		default:
			return errors.New("无效操作")
		}
		return nil
	})
}
func clearThread(p *Session, name string) {
	for k, t := range p.Threads {
		if t.Agent == name {
			delete(p.Threads, k)
		}
	}
}
func (s *Engine) Decide(id, mid string, allow bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.GetSession(id)
	if err != nil {
		return err
	}
	group := ""
	for _, a := range current.Approvals {
		if a.MessageID == mid {
			// Repeating a committed decision is a read. Never reset the
			// counter, redeliver, or wake another member a second time.
			if (allow && a.State == "approved") || (!allow && a.State == "cancelled") {
				return nil
			}
			group = a.Group
		}
	}
	err = s.store.UpdatePair(id, group, func(p, q *Session) error {
		for i, a := range p.Approvals {
			if a.MessageID != mid || a.State != "waiting" || p.Closed() {
				continue
			}
			if !allow {
				p.Approvals[i].State = "cancelled"
				return nil
			}
			m := p.Message(mid)
			if m == nil {
				return errors.New("原消息已不存在")
			}
			p.AutoCount = 0
			if _, err := p.applyPlan(q, *m, a); err != nil {
				return err
			}
			p.Approvals[i].State = "approved"
			return nil
		}
		return errors.New("审批已失效")
	})
	if err == nil && allow {
		if group != "" {
			s.pump(group)
		} else {
			s.pump(id)
		}
	}
	return err
}
