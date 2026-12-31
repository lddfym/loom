package collaboration

import (
	"errors"
	"time"
)

// Expire old receipts before clearing a deadline on reconnect.
func (e *Workspace) observeAvailability(p *Session, at time.Time, c Catalog) bool {
	changed := p.skipOffline(at)
	for name, a := range p.Agents {
		ep := e.providers[e.resolveDefaults(a, c.Agents[a.Profile]).Provider]
		if ep != nil && a.ObserveRuntime(ep.Machine().Online, at, time.Duration(p.Policy.Grace)*time.Second) {
			p.Agents[name] = a
			changed = true
		}
	}
	return p.skipOffline(at) || changed
}

func (p *Session) skipOffline(at time.Time) bool {
	changed := false
	for i, d := range p.Deliveries {
		a := p.Agents[d.Agent]
		if d.State == "pending" && a.IsOffline(at) {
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
