package collaboration

import (
	"cmp"
	"errors"
	"fmt"
	"maps"

	"loom/internal/server/collaboration/session"
)

func (s *Session) coordinator() string { return cmp.Or(s.Owner, s.DefaultAgent) }

// NewChild serializes creation with closing and deletion of the parent.
func (e *Engine) NewChild(parentID string, settings session.Settings, cwd, wf string) (*Session, error) {
	e.Scheduler.mu.Lock()
	defer e.Scheduler.mu.Unlock()
	parent, err := e.GetSession(parentID)
	if err != nil {
		return nil, err
	}
	return e.newChild(parent, settings, cwd, wf)
}

func (e *Workspace) newChild(parent *Session, v session.Settings, cwd, wf string) (*Session, error) {
	if parent.Closed() {
		return nil, errors.New("已关闭会话不能添加子会话")
	}
	depth := 2
	root := parent
	for root.ParentID != "" {
		if depth > 32 {
			return nil, errors.New("群层级无效")
		}
		depth++
		var err error
		root, err = e.GetSession(root.ParentID)
		if err != nil {
			return nil, err
		}
	}
	if depth > root.Policy.Depth {
		return nil, errors.New("已达群深度上限")
	}
	v.Status = "active"
	v.Result = ""
	v.Accepted = false
	if err := v.Validate(parent.directory()); err != nil {
		return nil, err
	}
	wf = cmp.Or(wf, "default")
	if _, ok := e.workflows.Get(wf); !ok {
		return nil, fmt.Errorf("unknown workflow %q", wf)
	}
	target := cmp.Or(v.Owner, parent.DefaultAgent)
	members := maps.Clone(parent.Agents)
	if cwd != "" {
		a := members[target]
		a.Cwd = cwd
		a.InitWorkspace = false
		members[target] = a
	}
	s, err := e.store.CreateSession(SessionSpec{
		Title: deriveTitle(v.Goal), ParentID: parent.ID, Settings: v, DefaultAgent: target,
		Members: members, Limit: parent.MaxAgents, Workflow: wf,
	})
	if err != nil {
		return nil, err
	}
	e.event(s.ID, TurnEvent{Type: "session.created", Agent: target, Workflow: wf})
	return s, nil
}

func (e *Workspace) Children(id string) ([]*Session, error) {
	sessions, err := e.ListSessions()
	if err != nil {
		return nil, err
	}
	var children []*Session
	for _, child := range sessions {
		if child.ParentID == id {
			children = append(children, child)
		}
	}
	return children, nil
}

func (e *Workspace) saveSettings(id string, v session.Settings, transfer bool) error {
	return e.store.UpdateSession(id, func(s *Session) error {
		if err := v.Validate(s.directory()); err != nil {
			return err
		}
		if v.Budget < s.Used {
			return errors.New("预算不能小于已使用次数")
		}
		if v.Closed() {
			if len(s.pending()) > 0 {
				return ErrBusy
			}
			for i := range s.Triggers {
				s.Triggers[i].Active = false
			}
			for i, a := range s.Approvals {
				if a.State == "waiting" {
					s.Approvals[i].State = "expired"
				}
			}
		}
		next := cmp.Or(v.Owner, s.DefaultAgent)
		if prev := s.coordinator(); prev != next {
			if len(s.pending()) > 0 {
				return ErrBusy
			}
			if !transfer {
				s.Handoff = nil
			} else {
				if s.Handoff == nil {
					s.Handoff = map[string]bool{}
				}
				old := s.Agents[prev]
				for i, x := range s.Executions {
					if i >= s.OwnerSince && x.MemberID == old.ID && x.Epoch == old.Epoch {
						s.Handoff[x.ID] = true
					}
				}
			}
			s.OwnerSince = len(s.Executions)
			for _, name := range []string{prev, next} {
				clearThread(s, name)
			}
		}
		s.Settings = v
		return nil
	})
}
