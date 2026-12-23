package collaboration

import (
	"errors"
	"fmt"
	"strings"

	"loom/internal/knowledge"
)

// Task is the optional delivery contract of a session. Its identity is the session ID.
type Task struct {
	Business   string `json:"business,omitempty"`
	Conditions string `json:"conditions,omitempty"`
	Budget     int    `json:"budget,omitempty"`
	Goal       string `json:"goal"`
	Owner      string `json:"owner"`
	Acceptance string `json:"acceptance"`
	Status     string `json:"status"`
	Result     string `json:"result,omitempty"`
}

func (t *Task) Closed() bool {
	return t != nil && (t.Status == "done" || t.Status == "cancelled")
}

func validateTask(s *Session, t *Task) error {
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
	if t.Goal == "" {
		return errors.New("请填写交付目标")
	}
	if _, ok := s.Agents[t.Owner]; !ok {
		return errors.New("负责人必须是当前会话成员")
	}
	switch t.Status {
	case "active", "waiting", "review", "cancelled":
	case "done":
		if t.Result == "" {
			return errors.New("完成任务前请填写交付结果")
		}
	default:
		return errors.New("未知任务状态")
	}
	return nil
}

// NewChild shares membership and an explicitly selected project, never native
// threads, transcript, parent instructions or a parent-owned sandbox.
func (e *Engine) NewChild(parentID string, task Task, cwd, wf string) (*Session, error) {
	parent, err := e.GetSession(parentID)
	if err != nil {
		return nil, err
	}
	if parent.Task.Closed() {
		return nil, errors.New("已结束的任务不能添加子任务")
	}
	task.Status = "active"
	task.Result = ""
	if err := validateTask(parent, &task); err != nil {
		return nil, err
	}
	if wf == "" {
		wf = "default"
	}
	if _, ok := e.workflows.Get(wf, cwd); !ok {
		return nil, fmt.Errorf("unknown workflow %q", wf)
	}
	s, err := e.store.CreateSession(SessionSpec{
		Title: deriveTitle(task.Goal), ParentID: parentID, Task: &task, DefaultAgent: task.Owner,
		Members: parent.Agents, Limit: parent.MaxAgents, Workflow: wf, Cwd: cwd,
	})
	if err != nil {
		return nil, err
	}
	if cwd == "" {
		if _, err = Scaffold(s.Cwd); err != nil {
			_ = e.store.DeleteSession(s.ID)
			return nil, err
		}
	}
	e.event(s.ID, TurnEvent{Type: "session.created", Agent: task.Owner, Workflow: wf})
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

// SetTask updates just the contract. A completed delivery remains available for
// follow-up dialogue. Retrying the same delivery is safe after an IO failure.
func (e *Engine) SetTask(id string, task Task) error {
	var pending bool
	err := e.store.UpdateSession(id, func(s *Session) error {
		if err := validateTask(s, &task); err != nil {
			return err
		}
		pending = s.PendingDelivery
		if s.Task.Closed() {
			if *s.Task == task {
				return nil
			}
			return errors.New("任务已结束，仍可在原会话追问")
		}
		if task.Budget < s.Used {
			return errors.New("预算不能小于已使用次数")
		}
		if task.Status == "waiting" || task.Status == "done" {
			children, err := e.Children(id)
			if err != nil {
				return err
			}
			open := 0
			for _, child := range children {
				if !child.Task.Closed() || child.PendingDelivery {
					open++
				}
			}
			if task.Status == "done" && open > 0 {
				return errors.New("还有未结束的子任务")
			}
			if task.Status == "waiting" && open == 0 {
				return errors.New("当前没有需要等待的子任务")
			}
		}
		if task.Owner != s.DefaultAgent && (s.Task == nil || s.Task.Owner != task.Owner) {
			s.DefaultAgent = task.Owner
		}
		s.Task = &task
		pending = s.ParentID != "" && task.Closed()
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
	parent, t := child.ParentID, child.Task
	s, err := e.GetSession(parent)
	if err != nil {
		return err
	}
	owner := s.DefaultAgent
	if s.Task != nil {
		owner = s.Task.Owner
	}
	label := "已交付"
	if t.Status == "cancelled" {
		label = "已取消"
	}
	_, err = e.store.AppendMessage(Message{ID: "delivery-" + id, SessionID: parent, Role: "system", Kind: "delivery", Agent: owner,
		Text: fmt.Sprintf("子任务%s · @%s\n%s\n%s", label, t.Owner, t.Goal, t.Result)})
	if err != nil {
		return err
	}
	return e.store.UpdateSession(id, func(s *Session) error { s.PendingDelivery = false; return nil })
}

func taskContext(t *Task) string {
	if t == nil {
		return ""
	}
	return fmt.Sprintf("[Loom task · %s · owner @%s]\nGoal: %s\nAcceptance: %s\nBusiness: %s\nConditions: %s\nResult: %s\n\n", t.Status, t.Owner, t.Goal, t.Acceptance, t.Business, t.Conditions, t.Result)
}
