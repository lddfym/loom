package collaboration

import (
	"context"
	"fmt"
	"strings"
	"time"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/collaboration/trigger"
)

// Session is one continuous conversation. All agents and all providers that
// take part in it share one transcript; their native CLI threads are views
// over that transcript, tracked in Threads.
type Session struct {
	messaging.Ledger
	OwnerSince   int                     `json:"owner_since,omitempty"`
	Handoff      map[string]bool         `json:"handoff,omitempty"`
	ProjectPosts []ProjectPost           `json:"project_posts,omitempty"`
	HumanID      string                  `json:"human_id"`
	InputHints   map[string]ai.InputHint `json:"input_hints,omitempty"`
	Policy       session.Policy          `json:"policy"`
	Triggers     trigger.Schedules       `json:"triggers,omitempty"`

	Executions []execution.Execution `json:"executions,omitempty"`
	Used       int                   `json:"used,omitempty"`
	ParentID   string                `json:"parent_id,omitempty"`
	session.Settings
	Schema    int      `json:"schema"`
	MaxAgents int      `json:"max_agents"`
	Tags      []string `json:"tags,omitempty"`

	ID    string `json:"id"`
	Title string `json:"title,omitempty"`

	DefaultAgent string `json:"default_agent"`

	// Threads maps "agent|provider" to that pair's native CLI thread.
	Threads map[string]Thread `json:"threads,omitempty"`
	// Agents maps an agent name to the provider/model it currently speaks
	// through. A session may switch provider or model at any time.
	Agents map[string]ai.Binding `json:"agents,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NewSessionOptions describes a fresh session.
type NewSessionOptions struct {
	Harness  string
	Effort   string
	Agent    string
	Provider string
	Model    string
	Cwd      string
	Workflow string
	Title    string
}

// NewSession creates a session and resolves its initial agent binding.
func (e *Workspace) NewSession(_ context.Context, opts NewSessionOptions) (*Session, error) {
	agentName := opts.Agent
	if agentName == "" {
		agentName = e.cfg.DefaultAgent
	}
	members := make(map[string]ai.Binding)
	for _, a := range e.cfg.Agents {
		members[a.Name] = ai.Binding{Provider: a.Provider, Model: a.Model, Profile: a.Profile}
	}
	member, ok := members[agentName]
	if !ok {
		member.Profile = agentName
	}
	catalog, err := e.Catalog()
	if err != nil {
		return nil, err
	}
	if opts.Provider != "" {
		// The form can submit the same machine the agent already inherits.
		if opts.Provider != e.resolveDefaults(member, catalog.Agents[member.Profile]).Provider {
			member.Model = ""
		}
		member.Provider = opts.Provider
	}
	if opts.Model != "" {
		member.Model = opts.Model
	}
	member.Harness = opts.Harness
	member.Effort = opts.Effort
	member.Cwd = opts.Cwd
	members[agentName] = member
	_, initial, err := e.resolveAgent(&Session{Agents: members}, agentName, catalog)
	if err != nil {
		return nil, err
	}
	if initial.Provider != "" && e.providers[initial.Provider] == nil {
		return nil, unknownMachine(initial.Provider)
	}

	// Bind an explicit path to its resolved machine. Editing the global profile
	// cannot silently reinterpret that path on a different machine.
	if member.Cwd != "" {
		member.Provider = initial.Provider
		members[agentName] = member
	}
	wfName := opts.Workflow
	if wfName == "" {
		wfName = e.cfg.DefaultWorkflow
	}
	wf, ok := e.workflows.Get(wfName)
	if !ok {
		if wfName != "default" {
			return nil, fmt.Errorf("unknown workflow %q", wfName)
		}
		return nil, fmt.Errorf("built-in workflow \"default\" is missing")
	}

	member.Workflow = wf.Name
	members[agentName] = member
	sess, err := e.store.CreateSession(SessionSpec{
		Title: opts.Title,

		DefaultAgent: agentName,
		Members:      members,
		Limit:        max(20, len(members)),
	})
	if err != nil {
		return nil, err
	}
	e.event(sess.ID, TurnEvent{
		Type: "session.created", Agent: agentName, Provider: initial.Provider,
		Model: initial.Model, Workflow: wf.Name, Detail: member.Cwd,
	})
	return sess, nil
}

// GetSession loads a session.
func (e *Workspace) GetSession(id string) (*Session, error) { return e.store.GetSession(id) }

// ListSessions returns newest-updated first.
func (e *Workspace) ListSessions() ([]*Session, error) { return e.store.ListSessions() }

// RenameSession sets the display title.
func (e *Workspace) RenameSession(id, title string) error {
	return e.store.UpdateSession(id, func(s *Session) error { s.Title = strings.TrimSpace(title); return nil })
}

// DeleteSession removes only the idle session data.
func (e *Engine) DeleteSession(id string) error { return e.Scheduler.DeleteSession(id) }

func (e *Workspace) deleteSession(id string) error {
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
	if sess.ParentID != "" && !sess.Closed() {
		return fmt.Errorf("请先关闭子会话")
	}

	return e.store.DeleteSession(id)
}

func (e *Workspace) SetDefaultAgent(id, name string) error {
	return e.store.UpdateSession(id, func(s *Session) error {
		if _, ok := s.Agents[name]; !ok {
			return fmt.Errorf("unknown agent %q", name)
		}
		if s.Owner == "" && s.DefaultAgent != name {
			s.Owner = s.DefaultAgent
		}
		s.DefaultAgent = name
		return nil
	})
}

func unknownMachine(name string) error { return fmt.Errorf("未注册的 Runtime %q", name) }

func deriveTitle(prompt string) string {
	t := strings.TrimSpace(strings.ReplaceAll(prompt, "\n", " "))
	r := []rune(t)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return t
}
