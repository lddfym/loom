package collaboration

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"loom/internal/api/resource"
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/knowledge"
)

// Catalog combines global agent profiles with independently managed resources.
type Catalog struct {
	Machines map[string]resource.Settings `json:"machines,omitempty"`
	Agents   map[string]Agent             `json:"agents"`
	knowledge.Resources
	Models resource.Models `json:"models"`
}

type Experience = knowledge.Experience
type Options = ai.Options

// Agent is a reusable identity. Sessions hold references and local overrides.
type Agent struct {
	Effort      string                `json:"effort,omitempty"`
	Optional    Options               `json:"optional,omitempty"`
	Experience  map[string]Experience `json:"experience,omitempty"`
	Knowledge   []string              `json:"knowledge,omitempty"`
	Tags        []string              `json:"tags,omitempty"`
	Description string                `json:"description,omitempty"`
	Prompt      string                `json:"prompt,omitempty"`
	Provider    string                `json:"provider,omitempty"`
	Model       string                `json:"model,omitempty"`
	Skills      []string              `json:"skills,omitempty"`
	Tools       []string              `json:"tools,omitempty"`
	Spawn       []string              `json:"spawn,omitempty"`
}

func names(s *Session) []string {
	out := make([]string, 0, len(s.Agents))
	for name := range s.Agents {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// MemberView is the effective binding shown to the user, without private instructions.
type MemberView struct {
	Name, Description, Provider, Model string
	Profile, ConfiguredModel           string
}

// Members keeps configured order and appends session-only participants.
func (e *Workspace) Members(s *Session, c Catalog) []MemberView {
	var out []MemberView
	add := func(name, desc string, state ai.Binding) {
		profile := c.Agents[state.Profile]
		if state.Profile != "" {
			desc = profile.Description
		}
		a := e.resolveDefaults(state, profile)
		out = append(out, MemberView{Name: name, Description: desc, Provider: a.Provider, Model: a.Model, Profile: state.Profile, ConfiguredModel: state.Model})
	}
	for _, a := range e.cfg.Agents {
		if s == nil {
			add(a.Name, a.Description, ai.Binding{Provider: a.Provider, Model: a.Model, Profile: a.Profile})
		} else if st, ok := s.Agents[a.Name]; ok {
			add(a.Name, a.Description, st)
		}
	}
	if s != nil {
		for _, name := range names(s) {
			if !e.cfg.HasAgent(name) {
				add(name, "", s.Agents[name])
			}
		}
	}
	return out
}

func cleanTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func (e *Workspace) SetTeam(id string, limit int, tags []string) error {
	return e.store.UpdateSession(id, func(s *Session) error {
		if limit < len(s.Agents) {
			return fmt.Errorf("人数上限不能低于现有的 %d 名助手", len(s.Agents))
		}
		s.MaxAgents = limit
		s.Tags = cleanTags(tags)
		return nil
	})
}

func (e *Workspace) SaveCatalog(c Catalog) error {
	if c.Agents == nil {
		return errors.New("缺少助手列表")
	}
	if err := c.Models.Validate(); err != nil {
		return err
	}
	if err := c.Resources.Validate(); err != nil {
		return err
	}
	workflows, _ := e.WorkflowList()
	for _, wf := range workflows {
		if err := c.Knowledge.CheckLinks(wf.Body); err != nil {
			return fmt.Errorf("工作流 %s: %w", wf.Name, err)
		}
	}
	for k, r := range c.Agents {
		if !member.ValidName(k) || k == "use" || k == "spawn" || k == "invite" || k == "session" || e.cfg.HasAgent(k) {
			return fmt.Errorf("全局助手名 %q 无效或与初始助手重名", k)
		}
		for business, exp := range r.Experience {
			if strings.TrimSpace(business) == "" || strings.TrimSpace(exp.Text) == "" || len(exp.Text) > 4096 || exp.Source == "" {
				return fmt.Errorf("助手 %s 的经验需要业务、依据与简洁摘要", k)
			}
		}
		if r.Provider != "" {
			if e.providers[r.Provider] == nil {
				return fmt.Errorf("未知执行机 %q", r.Provider)
			}
		}
		if _, err := permissions(c, ai.Binding{Profile: k}); err != nil {
			return err
		}
	}
	sessions, err := e.ListSessions()
	if err != nil {
		return err
	}
	for _, s := range sessions {
		for name, a := range s.Agents {
			if _, err := permissions(c, a); err != nil {
				return fmt.Errorf("会话 %s 的 @%s: %w", s.Title, name, err)
			}
		}
	}
	for name, m := range c.Machines {
		if len(m.Label) > 128 {
			return fmt.Errorf("无效机器设置 %s", name)
		}
		if m.IdleTimeout != "" {
			if d, err := time.ParseDuration(m.IdleTimeout); err != nil || d <= 0 {
				return errors.New("空闲回收时间须为正数，例如 30m")
			}
		}
		for _, v := range m.Limits {
			if v < 0 {
				return errors.New("并发上限不能为负")
			}
		}
	}
	if err := e.store.SaveCatalog(c); err != nil {
		return err
	}
	e.ConfigureMachines(c)
	return nil
}

func (e *Workspace) ConfigureMachines(c Catalog) {
	for name, runner := range e.providers {
		runner.ConfigureMachine(c.Machines[name])
	}
}

// nil uses profile defaults. An explicit empty list removes all grants.
func permissions(c Catalog, a ai.Binding) (Agent, error) {
	r, ok := c.Agents[a.Profile]
	if a.Profile != "" && !ok {
		return r, fmt.Errorf("找不到全局助手 %q", a.Profile)
	}
	if a.Skills != nil {
		r.Skills = a.Skills
		r.Optional.Skills = nil
	}
	if a.Tools != nil {
		r.Tools = a.Tools
		r.Optional.Tools = nil
	}
	if err := c.Resources.Check(nil, r.Optional.Skills, r.Optional.Tools); err != nil {
		return r, err
	}
	for _, model := range r.Optional.Models {
		if strings.TrimSpace(model) == "" || strings.HasPrefix(model, "-") {
			return r, errors.New("无效的可选模型")
		}
	}
	if err := c.Resources.Check(r.Knowledge, r.Skills, r.Tools); err != nil {
		return r, err
	}
	for _, k := range r.Spawn {
		if _, ok := c.Agents[k]; !ok {
			return r, fmt.Errorf("找不到可创建的全局助手 %q", k)
		}
	}
	return r, nil
}

func subset(grants, requested []string) bool {
	for _, name := range requested {
		if !slices.Contains(grants, name) {
			return false
		}
	}
	return true
}

// Recheck the entire creation chain on use, including after profile edits.
func grants(c Catalog, s *Session, a ai.Binding) (Agent, error) {
	profile, err := permissions(c, a)
	if err != nil {
		return profile, err
	}
	child := profile
	for depth := 0; a.Creator != ""; depth++ {
		parent, ok := s.Agents[a.Creator]
		if !ok || depth >= len(s.Agents) {
			return profile, errors.New("无效的创建关系")
		}
		p, err := permissions(c, parent)
		if err != nil {
			return profile, err
		}
		if !slices.Contains(p.Spawn, a.Profile) || !subset(p.Skills, child.Skills) || !subset(p.Tools, child.Tools) || !subset(p.Spawn, child.Spawn) || !subset(p.Knowledge, child.Knowledge) ||
			!subset(p.Optional.Tools, child.Optional.Tools) || !subset(p.Optional.Skills, child.Optional.Skills) || !subset(p.Optional.Models, child.Optional.Models) {
			return profile, fmt.Errorf("@%s 无权创建全局助手 %s 或授予其所需能力", a.Creator, a.Profile)
		}
		a, child = parent, p
	}
	return profile, nil
}

func (e *Engine) SaveAgent(id, name string, a ai.Binding, create bool) error {
	e.Scheduler.mu.Lock()
	defer e.Scheduler.mu.Unlock()
	a.Creator = ""
	err := e.saveAgent(id, name, a, create)
	if err == nil {
		e.Scheduler.pump(id)
	}
	return err
}

func (e *Workspace) saveAgent(id, name string, a ai.Binding, create bool) error {
	c, err := e.store.Catalog()
	if err != nil {
		return err
	}
	return e.store.UpdateSession(id, func(s *Session) error { return e.bind(s, c, name, a, create) })
}
func (e *Workspace) bind(s *Session, c Catalog, name string, a ai.Binding, create bool) error {
	if !member.ValidName(name) || name == "use" || name == "spawn" || name == "invite" || name == "session" {
		return errors.New("助手名仅支持字母、数字、短横线和下划线，use、spawn、invite、session 为保留名")
	}
	old, exists := s.Agents[name]
	if exists && create {
		return fmt.Errorf("助手 @%s 已存在", name)
	}
	if !exists && !create {
		return fmt.Errorf("找不到助手 @%s", name)
	}
	if create && len(s.Agents) >= s.MaxAgents {
		return fmt.Errorf("创建 @%s 失败，会话人数已达上限 %d", name, s.MaxAgents)
	}
	a.Workflow = old.Workflow
	a.ClearedThrough = old.ClearedThrough
	a.ID, a.Epoch, a.Offline, a.OfflineAt = old.ID, old.Epoch, old.Offline, old.OfflineAt
	if create {
		a.ID = s.NewMemberID()
		a.Epoch = 1
	}
	if !create {
		a.Creator = old.Creator
	}
	if create && a.Creator != "" {
		_, parent, err := e.resolveAgent(s, a.Creator, c)
		if err != nil {
			return err
		}
		a.Provider, a.Cwd, a.Harness = parent.Provider, parent.Cwd, parent.Harness
	}
	profile, err := grants(c, s, a)
	if err != nil {
		return err
	}
	machine := e.resolveDefaults(a, profile).Provider
	if !create && machine != e.resolveDefaults(old, c.Agents[old.Profile]).Provider {
		a.OfflineAt = nil
	}
	if a.Cwd != "" {
		a.Provider = machine
	}
	if machine != "" && e.providers[machine] == nil {
		return unknownMachine(machine)
	}
	a.Tags = cleanTags(a.Tags)
	if old.Profile != a.Profile {
		for k, t := range s.Threads {
			if t.Agent == name {
				delete(s.Threads, k)
			}
		}
	}
	s.Agents[name] = a
	return nil
}

// Clearing the model restores inheritance. A machine change invalidates local selectors.
func (e *Engine) SwitchProvider(id, agent, name, harness, model, effort string) error {
	if e.providers[name] == nil {
		return unknownMachine(name)
	}

	e.Scheduler.mu.Lock()
	defer e.Scheduler.mu.Unlock()
	var previous string
	err := e.store.UpdateSession(id, func(s *Session) error {
		who, resolved, err := e.agentState(s, agent)
		if err != nil {
			return err
		}
		agent = who
		previous = resolved.Provider
		a := s.Agents[who]
		if previous != name {
			a.Cwd = ""
			a.InitWorkspace = false
			a.OfflineAt = nil
			a.Provider = name
		}
		a.Harness = harness
		a.Model = model
		a.Effort = effort
		s.Agents[who] = a
		return nil
	})
	if err == nil {
		e.Scheduler.pump(id)
		e.event(id, TurnEvent{Type: "provider.switch", Agent: agent, Provider: name, Model: model, Detail: "previous=" + previous})
	}
	return err
}

// Workflows are reusable instructions selected for a particular member.
func (e *Engine) SetMemberWorkflow(id, agent, name string) error {
	wf, ok := e.workflows.Get(name)
	if !ok {
		return fmt.Errorf("unknown workflow %q", name)
	}
	err := e.change(id, func(p *Session) error {
		a, ok := p.Agents[agent]
		if !ok {
			return fmt.Errorf("unknown member %q", agent)
		}
		a.Workflow = wf.Name
		p.Agents[agent] = a
		return nil
	})
	if err == nil {
		e.event(id, TurnEvent{Type: "workflow.switch", Agent: agent, Workflow: wf.Name, Detail: "hash=" + wf.Hash})
	}
	return err
}

// Resolve profile defaults for this request without freezing them in the session.
func (e *Workspace) agentState(sess *Session, agentName string) (string, ai.Binding, error) {
	c, err := e.store.Catalog()
	if err != nil {
		return "", ai.Binding{}, err
	}
	return e.resolveAgent(sess, agentName, c)
}

func (e *Workspace) resolveAgent(sess *Session, agentName string, c Catalog) (string, ai.Binding, error) {
	name := agentName
	if name == "" {
		name = sess.DefaultAgent
	}
	if name == "" {
		name = e.cfg.DefaultAgent
	}
	st, ok := sess.Agents[name]
	if !ok {
		return "", ai.Binding{}, fmt.Errorf("unknown agent %q", name)
	}
	profile, exists := c.Agents[st.Profile]
	if st.Profile != "" && !exists {
		return "", st, fmt.Errorf("找不到全局助手 %s", st.Profile)
	}
	return name, e.resolveDefaults(st, profile), nil
}

func (e *Workspace) resolveDefaults(a ai.Binding, profile Agent) ai.Binding {
	a.Workflow = cmp.Or(a.Workflow, e.cfg.DefaultWorkflow, "default")
	a.Provider = cmp.Or(a.Provider, profile.Provider, e.cfg.DefaultProvider)
	if profile.Provider == "" || profile.Provider == a.Provider {
		if a.Model == "" || a.Model == profile.Model {
			a.Effort = cmp.Or(a.Effort, profile.Effort)
		}
		a.Model = cmp.Or(a.Model, profile.Model)
	}
	a.Model = cmp.Or(a.Model, e.cfg.DefaultModel)
	return a
}
