package collaboration

import (
	"fmt"
	"strings"

	"loom/internal/knowledge"
	"loom/internal/runtime"
)

// One machine snapshot determines the advertised choices, directory and
// native thread identity for this turn.
func (e *Engine) target(a AgentState) (runtime.Executor, runtime.Harness, string, error) {
	ep := e.providers[a.Provider]
	if ep == nil {
		return nil, runtime.Harness{}, "", unknownMachine(a.Provider)
	}
	m := ep.Machine()
	if !m.Online {
		return nil, runtime.Harness{}, "", fmt.Errorf("Runtime %q 离线", a.Provider)
	}
	h, dir := m.Resolve(a.Harness, a.Cwd)
	if h.Name == "" {
		return nil, h, "", fmt.Errorf("Runtime %q 未开放 Harness %q", a.Provider, a.Harness)
	}
	return ep, h, dir, nil
}

type turnPlan struct {
	executor     runtime.Executor
	task         runtime.Task
	thread       Thread
	evidence     []knowledge.Evidence
	handoffCount int
}

func (e *Engine) plan(s *Session, j job) (turnPlan, error) {
	var plan turnPlan
	c, err := e.Catalog()
	if err != nil {
		return plan, err
	}
	_, a, err := e.resolveAgent(s, j.agent, c)
	if err != nil {
		return plan, err
	}
	profile, err := grants(c, s, a)
	if err != nil {
		return plan, err
	}
	ep, h, dir, err := e.target(a)
	if err != nil {
		return plan, err
	}
	wf, ok := e.workflows.Get(s.Workflow, s.Cwd)
	if !ok {
		return plan, fmt.Errorf("unknown workflow %q", s.Workflow)
	}
	h.Models = mergeModels(h.Models, c.Models, a.Provider, h.Name)
	available := choices(profile, h)
	hint := offer(s, available)
	if j.use != nil {
		if err := e.consume(s.ID, available, j.use); err != nil {
			return plan, err
		}
		if j.use.Model != "" {
			a.Model = j.use.Model
		}
		profile.Skills = append(profile.Skills, j.use.Skills...)
		profile.Tools = append(profile.Tools, j.use.Tools...)
		hint = ""
	}

	th := s.thread(j.agent, a.Provider, h.Name, dir, c.Knowledge, profile.Knowledge)
	th.Temporary = j.use != nil
	lookup := j.text + " " + knowledge.Links(wf.Body)
	for _, key := range profile.Skills {
		lookup += " " + knowledge.Links(c.Skills[key])
	}
	refs, evidence := references(s, &th, c, profile, lookup)
	handoff, count, err := e.buildHandoff(s.ID, th, s.LastSeq)
	if err != nil {
		return plan, err
	}
	prompt := j.text
	if j.from != "" {
		prompt = "Message from @" + j.from + ": " + prompt
	}
	if handoff != "" {
		prompt = handoff + "\n\n" + prompt
		th.Handoffs++
	}
	spec, tools := e.prepare(s, j.agent, a, c, profile)
	sys := BuildSystemPrompt(PromptInput{
		Base:      strings.TrimSpace(e.cfg.SystemPrompt + "\n\n" + spec.SystemPrompt),
		SessionID: s.ID, Cwd: dir, Agent: j.agent, Description: spec.Description,
		Agents: names(s), Workflow: wf, Delegation: e.cfg.A2A.Enabled,
	})
	return turnPlan{executor: ep, thread: th, evidence: evidence, handoffCount: count,
		task: runtime.Task{Harness: h.Name, Cwd: dir, Model: a.Model, Tools: tools, ResumeID: th.NativeID,
			SystemPrompt: sys, Prompt: taskContext(s.Task) + hint + refs + prompt}}, nil
}

// A native thread may retain private references, permissions and the working
// directory. If its scope changed, resume from the visible transcript only.
func (s *Session) thread(agent, machine, harness, dir string, idx knowledge.Index, grants []string) Thread {
	th := s.Threads[ThreadKey(agent, machine)]
	var business string
	if t := s.Task; t != nil && (t.Business != "" || t.Conditions != "") {
		business = t.Business + "\x00" + t.Conditions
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
