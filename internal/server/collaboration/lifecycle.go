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
	case "active", "waiting", "closed":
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

func (e *Engine) newChild(parent *Session, v SessionSettings, cwd, wf string) (*Session, error) {
	if parent.Closed() {
		return nil, errors.New("已关闭会话不能添加子会话")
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

func (e *Engine) Children(id string) ([]*Session, error) {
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

// A closed session can still be queried. A later user acceptance does not
// re-deliver its result or change the text already sent to the parent.
func (e *Engine) saveSettings(id string, v SessionSettings, source string) error {
	var pending bool
	err := e.store.UpdateSession(id, func(s *Session) error {
		if err := v.validate(s); err != nil {
			return err
		}
		if s.Closed() {
			if v.Owner == "" && v.Result != "" {
				v.Owner = s.Owner
			}
			old := s.SessionSettings
			if v.Accepted {
				old.Accepted = true
			}
			if v != old {
				return errors.New("会话已关闭，仅可确认验收或继续追问")
			}
			s.Accepted = v.Accepted
			pending = s.PendingDelivery
			return nil
		}
		if v.Budget < s.Used {
			return errors.New("预算不能小于已使用次数")
		}
		if v.Status == "waiting" || v.Closed() {
			children, err := e.Children(id)
			if err != nil {
				return err
			}
			open := false
			for _, child := range children {
				if !child.Closed() || child.PendingDelivery {
					open = true
					break
				}
			}
			if v.Closed() && open {
				return errors.New("还有子会话未关闭或未完成回传")
			}
			if v.Status == "waiting" && !open {
				return errors.New("当前没有需要等待的子会话")
			}
			if (v.Status == "waiting" || v.Result != "") && v.Owner == "" {
				v.Owner = s.DefaultAgent
			}
		}
		s.SessionSettings = v
		if v.Closed() {
			s.ResultExecution = source
		}
		pending = s.ParentID != "" && v.Closed()
		s.PendingDelivery = pending
		return nil
	})
	if err != nil {
		return err
	}
	if pending {
		return e.Deliver(id)
	}
	return nil
}

// Deliver completes an interrupted parent notification. The transcript
// deduplicates by child ID if a crash occurred before clearing the flag.
func (e *Engine) Deliver(id string) error {
	child, err := e.GetSession(id)
	if err != nil || !child.PendingDelivery {
		return err
	}
	parent, err := e.GetSession(child.ParentID)
	if err != nil {
		return err
	}
	result := cmp.Or(child.Result, "未提交结果")
	_, err = e.store.AppendMessage(Message{ID: "delivery-" + id, SessionID: parent.ID, Role: "system", Kind: "delivery", Agent: parent.coordinator(),
		Text: fmt.Sprintf("子会话已关闭 · @%s\n%s\n%s", child.coordinator(), cmp.Or(child.Goal, child.Title), result)})
	if err != nil {
		return err
	}
	return e.store.UpdateSession(id, func(s *Session) error { s.PendingDelivery = false; return nil })
}

func (s *Session) contextPrompt() string {
	if s.ParentID == "" && s.Goal == "" && s.Owner == "" && s.Acceptance == "" && s.Business == "" && s.Conditions == "" && s.Result == "" && !s.Closed() {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Loom session · %s]\n", s.Status)
	if s.ParentID != "" && !s.Closed() {
		b.WriteString("This is a child session. The coordinator should close it with a concise result when done.\n")
	}
	for _, item := range [][2]string{{"Owner", s.Owner}, {"Goal", s.Goal}, {"Acceptance", s.Acceptance}, {"Business", s.Business}, {"Conditions", s.Conditions}, {"Result", s.Result}} {
		if item[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", item[0], item[1])
		}
	}
	return b.String() + "\n"
}
