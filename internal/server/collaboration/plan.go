package collaboration

import (
	"cmp"
	"fmt"
	"slices"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/knowledge"
)

// One machine snapshot determines the advertised choices, directory and
// native thread identity for this turn.
func target(a ai.Binding, m resource.Machine) (resource.Harness, error) {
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
	workflowHash string
	groups       []string
	executor     protocol.Executor
	task         protocol.ExecutionRequest
	thread       Thread
	evidence     []knowledge.Evidence
	handoffCount int
}

func (e *Workspace) plan(s *Session, j execution.Assignment, c Catalog, a ai.Binding, h resource.Harness) (turnPlan, error) {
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
	wf, ok := e.workflows.Get(a.Workflow)
	if !ok {
		return plan, fmt.Errorf("unknown workflow %q", a.Workflow)
	}
	h.Models = c.Models.Merge(h.Models, a.Provider, h.Name)
	available := choices(profile, h)
	remaining := s.Budget - s.Used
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
		remaining = 0
	}

	if a.Model == "" {
		a.Model = h.DefaultModel
	}
	if a.Effort == "" {
		a.Effort = h.Profiles[a.Model].DefaultEffort
	}
	th := s.thread(j.Agent, a.Provider, h.Name, dir, c.Resources, profile.Knowledge)
	if th.Model != a.Model {
		th.NativeID = ""
	}
	tools := interactionTools(e.interaction.SendTool() != nil, profile.Tools)
	spec, _ := e.cfg.Agent(j.Agent)
	if a.Profile != "" {
		spec.Description = profile.Description
		spec.SystemPrompt = profile.Prompt
	}
	if th.Interaction != e.interaction.ID() || th.ContextSelection != e.selection.ID() {
		th.NativeID = ""
	}
	th.Interaction = e.interaction.ID()
	th.ContextSelection = e.selection.ID()
	if !slices.Equal(th.Tools, tools) || j.Selection != nil {
		th.NativeID = ""
	}
	th.Tools = slices.Clone(tools)
	th.Temporary = j.Selection != nil
	lookup := j.Lookup + " " + knowledge.Links(wf.Body)
	for _, key := range profile.Skills {
		lookup += " " + knowledge.Links(c.Skills[key])
	}
	experience, evidence := references(s, c, profile, lookup)
	tool := slices.Contains(tools, ai.SendPermission)
	if tool && (e.interaction.SendTool() == nil || !e.cfg.A2A.Enabled) {
		return plan, fmt.Errorf("成员协作未启用")
	}
	in := ai.PromptInput{
		Identity: ai.Identity{Self: s.Agents[j.Agent].ID, Session: s.ID},
		Agent:    j.Agent, Description: spec.Description, Base: e.cfg.SystemPrompt, Profile: spec.SystemPrompt, Local: a.Prompt, Cwd: dir,
		Workflow: wf, Agents: names(s), Settings: s.Settings, Child: s.ParentID != "", Delegation: e.cfg.A2A.Enabled, Tool: tool,
		Options: available, Remaining: remaining, MaxAgents: s.MaxAgents, Experience: experience, Evidence: slices.Clone(evidence), Input: j.Input,
	}
	for _, key := range profile.Skills {
		if body, ok := c.Skills[key]; ok {
			in.Skills = append(in.Skills, ai.Resource{Name: key, Body: body})
		}
	}
	if in.Delegation {
		for _, key := range profile.Spawn {
			in.Invitations = append(in.Invitations, ai.Resource{Name: key, Body: c.Agents[key].Description})
		}
		in.Peers = append(in.Peers, ai.Peer{ID: s.HumanID, Name: s.humanName()})
		for _, name := range in.Agents {
			if name != j.Agent {
				in.Peers = append(in.Peers, ai.Peer{ID: s.Agents[name].ID, Name: name})
			}
		}
		children, err := e.Children(s.ID)
		if err != nil {
			return plan, err
		}
		if j.Agent == s.coordinator() && s.ParentID != "" {
			plan.groups = append(plan.groups, s.ParentID)
			in.Parent = s.ParentID
		}
		// Activity in a child session must not reorder the system prompt.
		slices.SortFunc(children, func(a, b *Session) int { return cmp.Compare(a.ID, b.ID) })
		for _, child := range children {
			if !child.Closed() {
				plan.groups = append(plan.groups, child.ID)
				in.Children = append(in.Children, ai.Peer{ID: child.ID, Name: child.ID[:8]})
			}
		}
	}
	prompt, err := e.buildPrompt(s, &th, in)
	if err != nil {
		return plan, err
	}
	text, files, err := (protocol.Frame{Content: prompt.Input}).Body()
	if err != nil {
		return plan, err
	}
	if !slices.Equal(files, j.Artifacts) {
		return plan, fmt.Errorf("交互策略改变了已授权的附件或顺序")
	}
	th.pinReferences(c.Resources, evidence)
	if prompt.HistoryCount > 0 {
		th.Handoffs++
	}
	return turnPlan{workflowHash: wf.Hash, groups: plan.groups, thread: th, evidence: evidence, handoffCount: prompt.HistoryCount,
		task: protocol.ExecutionRequest{InitWorkspace: a.InitWorkspace, Effort: a.Effort, Harness: h.Name, Cwd: dir, Model: a.Model, Tools: tools, ResumeID: th.NativeID,
			SystemPrompt: prompt.System, Prompt: text, Content: prompt.Input, Artifacts: files}}, nil
}

// A compatible native session needs only the increment. Compare the actual
// instructions produced by the policy, including the contents of named skills.
func (e *Workspace) buildPrompt(s *Session, th *Thread, in ai.PromptInput) (ai.Prompt, error) {
	if th.NativeID != "" {
		prompt, err := e.interaction.Build(in)
		if err != nil {
			return ai.Prompt{}, err
		}
		if th.Instructions == instructionsVersion(prompt.System) {
			return prompt, nil
		}
		th.NativeID = ""
	}
	history, err := e.memberHistory(s, in.Agent)
	if err != nil {
		return ai.Prompt{}, err
	}
	in.History = history
	prompt, err := e.interaction.Build(in)
	if err != nil {
		return ai.Prompt{}, err
	}
	th.Instructions = instructionsVersion(prompt.System)
	return prompt, nil
}

func interactionTools(allowSend bool, tools []string) []string {
	if allowSend {
		return tools
	}
	return slices.DeleteFunc(slices.Clone(tools), func(t string) bool { return t == ai.SendPermission })
}
