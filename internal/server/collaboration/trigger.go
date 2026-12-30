package collaboration

import (
	"errors"
	"strings"
	"time"
)

type Policy struct {
	Depth  int `json:"max_session_depth"`
	Limit  int `json:"max_auto_deliveries"`
	Grace  int `json:"offline_grace_seconds"`
	Recent int `json:"recent_history_limit"`
}

func DefaultPolicy() Policy { return Policy{Depth: 3, Limit: 30, Grace: 60} }
func (s *Engine) SetPolicy(id string, v Policy) error {
	if v.Depth == 0 {
		v.Depth = DefaultPolicy().Depth
	}
	if v.Depth < 1 || v.Depth > 32 || v.Limit < 1 || v.Grace < 0 || v.Grace > 86400 || v.Recent < 0 || v.Recent > 100 {
		return errors.New("策略超出范围")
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

type Trigger struct {
	ID      string    `json:"id"`
	Creator string    `json:"creator_member_id"`
	Target  string    `json:"member_id"`
	Text    string    `json:"text"`
	Next    time.Time `json:"next"`
	Every   int       `json:"interval_seconds"`
	Idle    int       `json:"idle_seconds"`
	Active  bool      `json:"active"`
}

func (s *Engine) Schedule(id string, t Trigger) error {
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
func (p *Session) timedOut(a AgentState, at time.Time) bool {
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
			clearThread(p, name)
		default:
			return errors.New("未知操作")
		}
		p.Agents[name] = a
		p.skipOffline(time.Now())
		return nil
	})
}

// A short job can start and finish between clock ticks.
func (p *Session) resetIdle() {
	for i := range p.Triggers {
		t := &p.Triggers[i]
		if t.Active && t.Idle > 0 {
			t.Next = time.Time{}
		}
	}
}

func (s *Engine) tick(p *Session, at time.Time) error {
	if p.Closed() {
		return nil
	}
	r := s.runs[p.ID]
	busy := len(p.inbox()) > 0 || r != nil && (r.Active || len(r.blocked) > 0)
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
	var fire []Trigger
	for i, t := range p.Triggers {
		if !t.Active {
			continue
		}
		if t.Idle > 0 {
			if busy {
				if !t.Next.IsZero() {
					p.Triggers[i].Next = time.Time{}
					changed = true
				}
				continue
			}
			if t.Next.IsZero() {
				p.Triggers[i].Next = at.Add(time.Duration(t.Idle) * time.Second)
				changed = true
				continue
			}
		}
		if t.Next.After(at) {
			continue
		}
		fire = append(fire, t)
		changed = true
		if t.Every > 0 {
			step := time.Duration(t.Every) * time.Second
			p.Triggers[i].Next = t.Next.Add((at.Sub(t.Next)/step + 1) * step)
		} else {
			p.Triggers[i].Active = false
		}
	}
	if !changed {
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
			if _, err := v.send(submission{Agent: name, Text: t.Text, TriggerID: t.ID, NewTurn: true}, NewUUID()); err != nil {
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
