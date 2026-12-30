package collaboration

import (
	"errors"
	"strings"
	"time"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/collaboration/trigger"
)

func (s *Engine) Schedule(id string, t trigger.Schedule) error {
	return s.change(id, func(p *Session) error {
		if p.Closed() {
			return errors.New("会话已关闭")
		}
		if t.ID != "" {
			for i, v := range p.Triggers {
				if v.ID == t.ID {
					p.Triggers[i].Active = false
					return nil
				}
			}
			return errors.New("计划不存在")
		}
		if p.name(t.Target) == "" || strings.TrimSpace(t.Text) == "" || t.Every < 0 || t.Every > 31536000 || t.Idle < 0 || t.Idle > 31536000 || t.Idle > 0 && t.Every > 0 || t.Idle == 0 && t.Next.IsZero() {
			return errors.New("计划参数无效")
		}
		t.ID = NewUUID()
		t.Creator = p.HumanID
		t.Active = true
		if t.Idle > 0 {
			t.Next = time.Time{}
		}
		p.Triggers = append(p.Triggers, t)
		return nil
	})
}
func (s *Engine) tick(p *Session, at time.Time) error {
	if p.Closed() {
		return nil
	}
	r := s.runs[p.ID]
	busy := len(p.pending()) > 0 || r != nil && (r.Active || len(r.blocked) > 0)
	changed := false
	for name, a := range p.Agents {
		ep := s.providers[s.resolveDefaults(a, Agent{}).Provider]
		if ep == nil {
			continue
		}
		online := ep.Machine().Online
		if online && a.Unavailable != nil {
			p.skipOffline(at)
			a.Unavailable = nil
			changed = true
		} else if !online && a.Unavailable == nil {
			a.Unavailable = &at
			changed = true
		}
		p.Agents[name] = a
	}
	if p.skipOffline(at) {
		changed = true
	}
	fire, due := p.Triggers.Advance(at, busy)
	if !changed && !due {
		return nil
	}
	err := s.store.UpdateSession(p.ID, func(v *Session) error {
		v.Triggers = p.Triggers
		v.Deliveries = p.Deliveries
		for k, a := range v.Agents {
			a.Unavailable = p.Agents[k].Unavailable
			v.Agents[k] = a
		}
		for _, t := range fire {
			name := v.name(t.Target)
			if name == "" || t.Creator != v.HumanID {
				continue
			}
			// Trigger text is literal. It cannot redirect the fixed recipient or reset approvals.
			text := strings.TrimSpace(t.Text)
			mid := NewUUID()
			m := messaging.Message{ID: mid, RequestID: mid, Sender: t.Creator, Role: "user", Kind: "prompt", Text: text, TriggerID: t.ID, Content: []messaging.Block{{Type: "text", Text: text}}}
			if _, _, _, err := v.commitOutgoing(nil, member.Outgoing{Message: m, Recipients: []string{t.Target}, NewTurn: true}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.pump(p.ID)
	}
	return err
}

func (s *Engine) Tick(at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.ListSessions()
	if err != nil {
		return err
	}
	for _, p := range all {
		if err := s.tick(p, at); err != nil {
			return err
		}
	}
	return nil
}
