package collaboration

import (
	"errors"
	"fmt"
	"strings"
)

// Review is an explicit publication by the user. A model reply alone can
// never change global capabilities or publish raw conversation history.
type Review struct {
	Kind, Name, Body string
	Replace          bool
}

func (e *Engine) Publish(id string, r Review) error {
	s, err := e.GetSession(id)
	if err != nil {
		return err
	}
	if s.Task == nil || s.Task.Status != "done" {
		return errors.New("仅已验收交付的任务可以沉淀方法")
	}
	r.Body = strings.TrimSpace(r.Body)
	if r.Body == "" || len(r.Body) > 32768 {
		return errors.New("请填写审核后的摘要，最大 32 KiB")
	}
	c, err := e.Catalog()
	if err != nil {
		return err
	}
	switch r.Kind {
	case "experience":
		profile := s.Agents[s.Task.Owner].Profile
		a, ok := c.Agents[profile]
		if !ok || s.Task.Business == "" {
			return errors.New("个人经验需要全局负责人和明确的任务业务")
		}
		if a.Experience == nil {
			a.Experience = map[string]Experience{}
		}
		if _, exists := a.Experience[s.Task.Business]; exists != r.Replace {
			return errors.New("请核对该业务的已有经验")
		}
		a.Experience[s.Task.Business] = Experience{Text: r.Body, Source: s.ID, Conditions: s.Task.Conditions}
		c.Agents[profile] = a
	case "skill":
		if _, exists := c.Skills[r.Name]; exists != r.Replace {
			return fmt.Errorf("请核对技能 %q 是否已存在", r.Name)
		}
		c.Skills[r.Name] = r.Body
	case "workflow":
		if err := e.workflows.Publish(r.Name, r.Body, r.Replace); err != nil {
			return err
		}
	default:
		return errors.New("未知沉淀类型")
	}
	if r.Kind != "workflow" {
		if err := e.SaveCatalog(c); err != nil {
			return err
		}
	}
	e.event(s.ID, TurnEvent{Type: "review.publish", Agent: s.Task.Owner, Detail: r.Kind + " " + r.Name})
	return nil
}
