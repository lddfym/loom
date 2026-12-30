package collaboration

import (
	"errors"
	"time"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
)

func (s *Engine) SetPolicy(id string, v session.Policy) error {
	if err := v.Validate(); err != nil {
		return err
	}
	return s.change(id, func(p *Session) error {
		if p.ParentID != "" && v.Depth != p.Policy.Depth {
			return errors.New("群深度请在根群设置")
		}
		p.Policy = v
		p.skipOffline(time.Now())
		return nil
	})
}

func (p *Session) timedOut(a ai.Binding, at time.Time) bool {
	return a.Unavailable != nil && !at.Before(a.Unavailable.Add(time.Duration(p.Policy.Grace)*time.Second))
}
func (p *Session) skipOffline(at time.Time) bool {
	changed := false
	for i, d := range p.Deliveries {
		a := p.Agents[d.Agent]
		if d.State == "pending" && (a.Offline || p.timedOut(a, at)) {
			p.Deliveries[i].State = "skipped"
			p.Deliveries[i].Reason = "offline"
			changed = true
		}
	}
	return changed
}
func (s *Engine) Participation(id, member, action string) error {
	return s.change(id, func(p *Session) error {
		name := p.name(member)
		if name == "" {
			return errors.New("成员不存在")
		}
		a := p.Agents[name]
		switch action {
		case "offline":
			a.Offline = true
		case "online":
			a.Offline = false
		case "clear":
			a.Epoch++
			through := p.LastSeq
			a.ClearedThrough = &through
			if name == p.coordinator() {
				p.Handoff = nil
				p.OwnerSince = len(p.Executions)
			}
			clearThread(p, name)
		default:
			return errors.New("未知操作")
		}
		p.Agents[name] = a
		p.skipOffline(time.Now())
		return nil
	})
}
