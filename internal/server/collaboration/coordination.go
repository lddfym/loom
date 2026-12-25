package collaboration

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"loom/internal/server/collaboration/execution"
)

// Only the coordinator may issue a single complete directive. Keep local
// permissions, workspace choices, budgets and user acceptance out of it.
type sessionDirective struct {
	Goal, Owner, Acceptance, Status, Result *string
	Children                                []struct{ Goal, Owner, Acceptance, Workflow string }
}

func (s *Scheduler) coordinate(parent *Session, w *work, body string) error {
	cfg := s.Engine.cfg.A2A
	if !cfg.Enabled || parent.Closed() || w.Agent != parent.coordinator() || w.Selection != nil {
		return errors.New("只有当前会话负责人或未指定负责人时的默认助手可协调会话")
	}
	var cmd sessionDirective
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("无效的 @session 指令")
	}
	v := parent.SessionSettings
	if cmd.Goal != nil {
		v.Goal = *cmd.Goal
	}
	if cmd.Owner != nil {
		v.Owner = *cmd.Owner
	}
	if cmd.Acceptance != nil {
		v.Acceptance = *cmd.Acceptance
	}
	if cmd.Status != nil {
		v.Status = *cmd.Status
	}
	if cmd.Result != nil {
		v.Result = *cmd.Result
	}
	if v.Closed() && strings.TrimSpace(v.Result) == "" {
		return errors.New("助手关闭会话前需提供结果")
	}
	if len(cmd.Children) == 0 {
		return s.updateSession(parent.ID, v, w.ID)
	}
	if v.Closed() || len(cmd.Children) > w.batch.remaining {
		return errors.New("不能关闭同时分派，或已超出委派次数")
	}
	if cmd.Status == nil {
		v.Status = "waiting"
	}
	if v.Owner == "" {
		v.Owner = w.Agent
	}
	if err := v.validate(parent); err != nil {
		return err
	}
	if err := s.checkBranchLimit(parent, len(cmd.Children)); err != nil {
		return err
	}

	// Validate the entire proposal before creating or starting any child.
	for i := range cmd.Children {
		c := &cmd.Children[i]
		c.Owner = cmp.Or(c.Owner, w.Agent)
		c.Workflow = cmp.Or(c.Workflow, "default")
		c.Goal = strings.TrimSpace(c.Goal)
		if _, ok := parent.Agents[c.Owner]; !ok || c.Goal == "" {
			return errors.New("分派子会话需要目标和已有成员")
		}
		if _, ok := s.Engine.workflows.Get(c.Workflow); !ok {
			return fmt.Errorf("未知工作流 %q", c.Workflow)
		}
	}
	var children []*Session
	for _, c := range cmd.Children {
		child, err := s.Engine.newChild(parent, SessionSettings{Goal: c.Goal, Owner: c.Owner, Acceptance: c.Acceptance}, "", c.Workflow)
		if err != nil {
			return err
		}
		children = append(children, child)
	}
	if err := s.updateSession(parent.ID, v, w.ID); err != nil {
		return err
	}
	w.batch.remaining -= len(children)
	for _, child := range children {
		// A goal is data for one recipient, never parse it as a list of @messages.
		job := execution.Assignment{Links: []execution.Link{{ExecutionID: w.ID, SessionID: parent.ID, Relation: "delegate"}}, Agent: child.Owner, Kind: "delegate", From: w.Agent, Input: child.Goal, Primary: true}
		b := &batch{ctx: s.ctx, remaining: cfg.MaxTurns, done: make(chan struct{})}
		if err := s.enqueue(child.ID, NewUUID(), "", "", []execution.Assignment{job}, b); err != nil {
			return err
		}
		s.pump(child.ID)
	}
	return nil
}

// Fresh executions and owner wakeups must not reset the expansion limit.
// Count the existing session tree so the same bounds apply after restart.
func (s *Scheduler) checkBranchLimit(parent *Session, add int) error {
	cfg := s.Engine.cfg.A2A
	all, err := s.Engine.ListSessions()
	if err != nil {
		return err
	}
	byID := map[string]*Session{}
	children := map[string][]string{}
	for _, v := range all {
		byID[v.ID] = v
		children[v.ParentID] = append(children[v.ParentID], v.ID)
	}
	root := parent
	for depth := 1; root.ParentID != ""; depth++ {
		if depth >= cfg.MaxDepth {
			return errors.New("已达到子会话委派深度上限")
		}
		root = byID[root.ParentID]
		if root == nil {
			return errors.New("父会话不存在")
		}
	}
	queue := []string{root.ID}
	for len(queue) > 0 {
		ids := children[queue[0]]
		add += len(ids)
		if add > cfg.MaxTurns {
			return errors.New("会话树已达到自主委派数量上限")
		}
		queue = append(queue[1:], ids...)
	}
	return nil
}
