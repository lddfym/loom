package collaboration

import (
	"errors"
	"fmt"
	"strings"

	"loom/internal/server/knowledge"
)

// Review is an explicit publication by the user. A model reply alone can
// never change global capabilities or publish raw conversation history.
type Review struct {
	Kind, Name, Body string
	Replace          bool
}

func (e *Workspace) Publish(id string, r Review) error {
	s, err := e.GetSession(id)
	if err != nil {
		return err
	}
	if !s.Closed() || !s.Accepted {
		return errors.New("仅能从已验收的会话发布成果")
	}
	r.Body = strings.TrimSpace(r.Body)
	if r.Body == "" || len(r.Body) > 32768 {
		return errors.New("请填写审核后的摘要，最大 32 KiB")
	}
	c, err := e.Catalog()
	if err != nil {
		return err
	}
	if r.Kind == "skill" || r.Kind == "workflow" {
		if err := c.Knowledge.CheckLinks(r.Body); err != nil {
			return err
		}
		owner, err := grants(c, s, s.Agents[s.coordinator()])
		if err != nil {
			return err
		}
		for _, ref := range knowledge.References(r.Body) {
			if !c.Knowledge.Visible(ref, owner.Knowledge) {
				return fmt.Errorf("负责人无权引用 %q", ref)
			}
		}
	}
	switch r.Kind {
	case "experience":
		profile := s.Agents[s.coordinator()].Profile
		a, ok := c.Agents[profile]
		if !ok || s.Business == "" {
			return errors.New("个人经验需要全局助手担任负责人，并填写会话业务")
		}
		if a.Experience == nil {
			a.Experience = map[string]Experience{}
		}
		if _, exists := a.Experience[s.Business]; exists != r.Replace {
			return errors.New("请核对该业务的已有经验")
		}
		a.Experience[s.Business] = Experience{Text: r.Body, Source: s.ID, Conditions: s.Conditions}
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
	e.event(s.ID, TurnEvent{Type: "review.publish", Agent: s.coordinator(), Detail: r.Kind + " " + r.Name})
	return nil
}

// SaveWorkflow registers operator-provided Markdown independently of a session.
// Publication from a session still has to pass the owner's review checks.
func (e *Workspace) SaveWorkflow(name, body string, replace bool) error {
	c, err := e.Catalog()
	if err != nil {
		return err
	}
	if err := c.Knowledge.CheckLinks(body); err != nil {
		return err
	}
	return e.workflows.Publish(name, body, replace)
}
