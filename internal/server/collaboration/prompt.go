package collaboration

import (
	"fmt"
	"slices"
	"strings"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration/execution"
	"loom/internal/server/knowledge"
)

// One machine snapshot determines the advertised choices, directory and
// native thread identity for this turn.
func target(a AgentState, m resource.Machine) (resource.Harness, error) {
	if !m.Online {
		return resource.Harness{}, fmt.Errorf("Runtime %q 离线", a.Provider)
	}
	h := m.Resolve(a.Harness)
	if h.Name == "" {
		return h, fmt.Errorf("Runtime %q 未开放 Harness %q", a.Provider, a.Harness)
	}
	return h, nil
}

type turnPlan struct {
	groups       []string
	executor     protocol.Executor
	task         protocol.ExecutionRequest
	thread       Thread
	evidence     []knowledge.Evidence
	handoffCount int
}

func (e *Workspace) plan(s *Session, j execution.Assignment, c Catalog, a AgentState, h resource.Harness) (turnPlan, error) {
	var plan turnPlan
	profile, err := grants(c, s, a)
	if err != nil {
		return plan, err
	}
	dir := a.Cwd
	defaults := c.Machines[a.Provider]
	if a.Model == "" {
		a.Model = defaults.Models[h.Name]
	}
	if a.Effort == "" && (a.Model == "" || a.Model == defaults.Models[h.Name]) {
		a.Effort = defaults.Efforts[h.Name]
	}
	wf, ok := e.workflows.Get(s.Workflow)
	if !ok {
		return plan, fmt.Errorf("unknown workflow %q", s.Workflow)
	}
	h.Models = c.Models.Merge(h.Models, a.Provider, h.Name)
	available := choices(profile, h)
	hint := offer(s, available)
	if j.Selection != nil {
		if err := validateSelection(s, available, j.Selection); err != nil {
			return plan, err
		}
		if j.Selection.Model != "" {
			a.Model = j.Selection.Model
			a.Effort = ""
		}
		profile.Skills = append(profile.Skills, j.Selection.Skills...)
		profile.Tools = append(profile.Tools, j.Selection.Tools...)
		hint = ""
	}

	if a.Model == "" {
		a.Model = h.DefaultModel
	}
	if a.Effort == "" {
		a.Effort = h.Profiles[a.Model].DefaultEffort
	}
	th := s.thread(j.Agent, a.Provider, h.Name, dir, c.Knowledge, profile.Knowledge)
	if th.Model != a.Model {
		th.NativeID = ""
	}
	spec, tools := e.prepare(s, j.Agent, a, c, profile)
	if !slices.Equal(th.Tools, tools) || j.Selection != nil {
		th.NativeID = ""
	}
	th.Tools = slices.Clone(tools)
	th.Temporary = j.Selection != nil
	lookup := j.Input + " " + knowledge.Links(wf.Body)
	for _, key := range profile.Skills {
		lookup += " " + knowledge.Links(c.Skills[key])
	}
	refs, evidence := references(s, &th, c, profile, lookup)
	handoff, count := buildHandoff(s, th)
	prompt := j.Input

	if handoff != "" {
		prompt = handoff + "\n\n" + prompt
		th.Handoffs++
	}
	sys := BuildSystemPrompt(PromptInput{
		Base:      strings.TrimSpace(e.cfg.SystemPrompt + "\n\n" + spec.SystemPrompt),
		SessionID: s.ID, Cwd: dir, Agent: j.Agent, Description: spec.Description,
		Agents: names(s), Workflow: wf, Delegation: e.cfg.A2A.Enabled,
	})
	if e.cfg.A2A.Enabled && len(s.Agents) > 1 {
		for _, name := range names(s) {
			sys += fmt.Sprintf("\n@[%s] %s", s.Agents[name].ID, name)
		}
	}
	if j.Agent == s.coordinator() && e.cfg.A2A.Enabled {
		children, err := e.Children(s.ID)
		if err != nil {
			return plan, err
		}
		if s.ParentID != "" {
			plan.groups = append(plan.groups, s.ParentID)
			sys += "\nReport to parent with @群[" + s.ParentID + "]. Include full context, no references."
		}
		for _, child := range children {
			if !child.Closed() {
				plan.groups = append(plan.groups, child.ID)
				sys += "\nChild group @群[" + child.ID + "] " + child.Title
			}
		}
	}
	return turnPlan{groups: plan.groups, thread: th, evidence: evidence, handoffCount: count,
		task: protocol.ExecutionRequest{InitWorkspace: a.InitWorkspace, Effort: a.Effort, Harness: h.Name, Cwd: dir, Model: a.Model, Tools: tools, ResumeID: th.NativeID,
			SystemPrompt: sys, Prompt: s.contextPrompt() + hint + refs + prompt}}, nil
}

// A native thread may retain private references, permissions and the working
// directory. If its scope changed, resume from the visible transcript only.
func (s *Session) thread(agent, machine, harness, dir string, idx knowledge.Index, grants []string) Thread {
	th := s.Threads[ThreadKey(agent, machine)]
	var business string
	if s.Business != "" || s.Conditions != "" {
		business = s.Business + "\x00" + s.Conditions
	}
	fresh := Thread{Agent: agent, Provider: machine, Harness: harness, Cwd: dir, Business: business}
	if th.Temporary || th.Business != business || th.Harness != harness || th.Cwd != dir {
		return fresh
	}
	for _, key := range th.References {
		if !idx.Visible(key, grants) {
			return fresh
		}
	}
	return th
}
