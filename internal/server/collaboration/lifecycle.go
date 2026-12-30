package collaboration

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"strings"

	"loom/internal/server/knowledge"
)

// SessionSettings is embedded in Session. Its fields are edited together,
// independently of execution state, message history and member bindings.
type SessionSettings struct {
	Accepted   bool   `json:"accepted,omitempty"`
	Business   string `json:"business,omitempty"`
	Conditions string `json:"conditions,omitempty"`
	Budget     int    `json:"budget,omitempty"`
	Goal       string `json:"goal"`
	Owner      string `json:"owner"`
	Acceptance string `json:"acceptance"`
	Status     string `json:"status"`
	Result     string `json:"result,omitempty"`
}

func (v SessionSettings) Closed() bool { return v.Status == "closed" }
func (s *Session) coordinator() string { return cmp.Or(s.Owner, s.DefaultAgent) }

func (t *SessionSettings) validate(s *Session) error {
	t.Conditions = strings.TrimSpace(t.Conditions)
	t.Owner = strings.TrimSpace(t.Owner)
	t.Business = strings.TrimSpace(t.Business)
	if t.Budget < 0 || t.Budget > 100 || len(t.Business) > 128 || len(t.Conditions) > 512 {
		return errors.New("业务、条件或自主调用预算无效")
	}
	if conditions, err := knowledge.Conditions(t.Conditions); conditions["业务"] != "" {
		return errors.New("请单独填写业务")
	} else if err != nil {
		return err
	}
	t.Goal = strings.TrimSpace(t.Goal)
	t.Result = strings.TrimSpace(t.Result)
	t.Acceptance = strings.TrimSpace(t.Acceptance)
	if _, ok := s.Agents[t.Owner]; t.Owner != "" && !ok {
		return errors.New("负责人必须是当前会话成员")
	}
	switch t.Status {
	case "active", "closed":
	default:
		return errors.New("未知会话状态")
	}
	if t.Accepted && (!t.Closed() || t.Result == "") {
		return errors.New("请填写结果并关闭会话后再确认验收")
	}
	return nil
}

// NewChild serializes creation with closing and deletion of the parent.
func (e *Engine) NewChild(parentID string, settings SessionSettings, cwd, wf string) (*Session, error) {
	e.Scheduler.mu.Lock()
	defer e.Scheduler.mu.Unlock()
	parent, err := e.GetSession(parentID)
	if err != nil {
		return nil, err
	}
	return e.newChild(parent, settings, cwd, wf)
}

func (e *Workspace) newChild(parent *Session, v SessionSettings, cwd, wf string) (*Session, error) {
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
	if err := v.validate(parent); err != nil {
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
		Title: deriveTitle(v.Goal), ParentID: parent.ID, SessionSettings: v, DefaultAgent: target,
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

func (e *Workspace) saveSettings(id string, v SessionSettings, source string) error {
	return e.store.UpdateSession(id, func(s *Session) error {
		if err := v.validate(s); err != nil {
			return err
		}
		if v.Budget < s.Used {
			return errors.New("预算不能小于已使用次数")
		}
		if v.Closed() {
			if len(s.inbox()) > 0 {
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
		s.SessionSettings = v
		return nil
	})
}
func (s *Session) contextPrompt() string {
	if s.ParentID == "" && s.Goal == "" && s.Owner == "" && s.Acceptance == "" && s.Business == "" && s.Conditions == "" && s.Result == "" && !s.Closed() {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Loom session · %s]\n", s.Status)
	if s.ParentID != "" && !s.Closed() {
		b.WriteString("This is a child session. The owner reports explicitly to the parent group.\n")
	}
	for _, item := range [][2]string{{"Owner", s.Owner}, {"Goal", s.Goal}, {"Acceptance", s.Acceptance}, {"Business", s.Business}, {"Conditions", s.Conditions}, {"Result", s.Result}} {
		if item[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", item[0], item[1])
		}
	}
	return b.String() + "\n"
}
