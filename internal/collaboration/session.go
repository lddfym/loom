package collaboration

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// Session is one continuous conversation. All agents and all providers that
// take part in it share one transcript; their native CLI threads are views
// over that transcript, tracked in Threads.
type Session struct {
	Used            int      `json:"used,omitempty"`
	PendingDelivery bool     `json:"pending_delivery,omitempty"`
	ParentID        string   `json:"parent_id,omitempty"`
	Task            *Task    `json:"task,omitempty"`
	Schema          int      `json:"schema"`
	MaxAgents       int      `json:"max_agents"`
	Tags            []string `json:"tags,omitempty"`

	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	Cwd          string `json:"cwd"`
	DefaultAgent string `json:"default_agent"`
	Workflow     string `json:"workflow,omitempty"`

	// LastSeq is the highest message sequence written to the transcript.
	LastSeq int64 `json:"last_seq"`

	// Threads maps "agent|provider" to that pair's native CLI thread.
	Threads map[string]Thread `json:"threads,omitempty"`
	// Agents maps an agent name to the provider/model it currently speaks
	// through. A session may switch provider or model at any time.
	Agents map[string]AgentState `json:"agents,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NewSessionOptions describes a fresh session.
type NewSessionOptions struct {
	Agent    string
	Provider string
	Model    string
	Cwd      string
	Workflow string
	Title    string
	// Scaffold forces creation of the workflow workspace layout. Default
	// sandboxes are scaffolded automatically; an external project directory is
	// not, so Loom never litters a user's repository without being asked.
	Scaffold bool
}

// NewSession creates a session and resolves its initial agent binding.
func (e *Engine) NewSession(_ context.Context, opts NewSessionOptions) (*Session, error) {
	agentName := opts.Agent
	if agentName == "" {
		agentName = e.cfg.DefaultAgent
	}
	members := make(map[string]AgentState)
	for _, a := range e.cfg.Agents {
		members[a.Name] = AgentState{Provider: a.Provider, Model: a.Model, Profile: a.Profile}
	}
	member, ok := members[agentName]
	if !ok {
		member.Profile = agentName
	}
	if opts.Provider != "" && opts.Provider != member.Provider {
		member.Provider = opts.Provider
		member.Model = ""
	}
	if opts.Model != "" {
		member.Model = opts.Model
	}
	members[agentName] = member
	_, initial, err := e.agentState(&Session{Agents: members}, agentName)
	if err != nil {
		return nil, err
	}
	if initial.Provider != "" && e.providers[initial.Provider] == nil {
		return nil, unknownMachine(initial.Provider)
	}

	wfName := opts.Workflow
	if wfName == "" {
		wfName = e.cfg.DefaultWorkflow
	}
	wf, ok := e.workflows.Get(wfName, opts.Cwd)
	if !ok {
		if wfName != "default" {
			return nil, fmt.Errorf("unknown workflow %q", wfName)
		}
		return nil, fmt.Errorf("built-in workflow \"default\" is missing")
	}

	sess, err := e.store.CreateSession(SessionSpec{
		Title:        opts.Title,
		Cwd:          opts.Cwd,
		DefaultAgent: agentName,
		Workflow:     wf.Name,
		Members:      members,
		Limit:        max(20, len(members)),
	})
	if err != nil {
		return nil, err
	}
	if opts.Scaffold || opts.Cwd == "" {
		if _, err := Scaffold(sess.Cwd); err != nil {
			return nil, fmt.Errorf("scaffold workspace: %w", err)
		}
	}
	e.event(sess.ID, TurnEvent{
		Type: "session.created", Agent: agentName, Provider: initial.Provider,
		Model: initial.Model, Workflow: wf.Name, Detail: sess.Cwd,
	})
	return sess, nil
}

// GetSession loads a session.
func (e *Engine) GetSession(id string) (*Session, error) { return e.store.GetSession(id) }

// ListSessions returns newest-updated first.
func (e *Engine) ListSessions() ([]*Session, error) { return e.store.ListSessions() }

// RenameSession sets the display title.
func (e *Engine) RenameSession(id, title string) error {
	return e.store.UpdateSession(id, func(s *Session) error { s.Title = strings.TrimSpace(title); return nil })
}

// DeleteSession removes an idle session and its own sandbox only.
func (e *Engine) DeleteSession(id string) error {
	sess, err := e.store.GetSession(id)
	if err != nil {
		return err
	}
	children, err := e.Children(id)
	if err != nil {
		return err
	}
	if len(children) > 0 {
		return fmt.Errorf("请先处理并删除子会话")
	}
	if sess.ParentID != "" && (!sess.Task.Closed() || sess.PendingDelivery) {
		return fmt.Errorf("请先交付或取消子任务")
	}
	if e.Active(id) {
		return ErrBusy
	}
	if err := e.store.DeleteSession(id); err != nil {
		return err
	}
	if sess.Cwd == e.store.SandboxPath(id) {
		_ = os.RemoveAll(sess.Cwd)
	}
	return nil
}

// Clearing the model restores inheritance. A machine change invalidates local selectors.
func (e *Engine) SwitchProvider(id, agent, name, model string) error {
	if e.providers[name] == nil {
		return unknownMachine(name)
	}
	if e.Active(id) {
		return ErrBusy
	}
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
			a.Harness = ""
			a.Cwd = ""
			a.Provider = name
		}
		a.Model = model
		s.Agents[who] = a
		return nil
	})
	if err == nil {
		e.event(id, TurnEvent{Type: "provider.switch", Agent: agent, Provider: name, Model: model, Detail: "previous=" + previous})
	}
	return err
}

func (e *Engine) SetWorkflow(id, name string) error {
	if e.Active(id) {
		return ErrBusy
	}
	var ev TurnEvent
	err := e.store.UpdateSession(id, func(s *Session) error {
		wf, ok := e.workflows.Get(name, s.Cwd)
		if !ok {
			return fmt.Errorf("unknown workflow %q", name)
		}
		s.Workflow = wf.Name
		ev = TurnEvent{Type: "workflow.switch", Workflow: wf.Name, Detail: "hash=" + wf.Hash}
		return nil
	})
	if err == nil {
		e.event(id, ev)
	}
	return err
}

func (e *Engine) SetDefaultAgent(id, name string) error {
	return e.store.UpdateSession(id, func(s *Session) error {
		if _, ok := s.Agents[name]; !ok {
			return fmt.Errorf("unknown agent %q", name)
		}
		s.DefaultAgent = name
		return nil
	})
}

// Resolve profile defaults for this request without freezing them in the session.
func (e *Engine) agentState(sess *Session, agentName string) (string, AgentState, error) {
	c, err := e.store.Catalog()
	if err != nil {
		return "", AgentState{}, err
	}
	return e.resolveAgent(sess, agentName, c)
}

func (e *Engine) resolveAgent(sess *Session, agentName string, c Catalog) (string, AgentState, error) {
	name := agentName
	if name == "" {
		name = sess.DefaultAgent
	}
	if name == "" {
		name = e.cfg.DefaultAgent
	}
	st, ok := sess.Agents[name]
	if !ok {
		return "", AgentState{}, fmt.Errorf("unknown agent %q", name)
	}
	profile, exists := c.Agents[st.Profile]
	if st.Profile != "" && !exists {
		return "", st, fmt.Errorf("找不到全局助手 %s", st.Profile)
	}
	return name, e.resolveDefaults(st, profile), nil
}

func (e *Engine) resolveDefaults(a AgentState, profile Agent) AgentState {
	a.Provider = cmp.Or(a.Provider, profile.Provider, e.cfg.DefaultProvider)
	if profile.Provider == "" || profile.Provider == a.Provider {
		a.Model = cmp.Or(a.Model, profile.Model)
	}
	a.Model = cmp.Or(a.Model, e.cfg.DefaultModel)
	return a
}

func unknownMachine(name string) error { return fmt.Errorf("未注册的 Runtime %q", name) }

func deriveTitle(prompt string) string {
	t := strings.TrimSpace(strings.ReplaceAll(prompt, "\n", " "))
	if t == "" {
		return "untitled"
	}
	r := []rune(t)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return t
}
