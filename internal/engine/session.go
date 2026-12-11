package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"loom/internal/domain"
	"loom/internal/provider"
	"loom/internal/store"
	"loom/internal/workflow"
)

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
func (e *Engine) NewSession(_ context.Context, opts NewSessionOptions) (*domain.Session, error) {
	agentName := opts.Agent
	if agentName == "" {
		agentName = e.cfg.DefaultAgent
	}
	binding, err := e.cfg.Binding(agentName, opts.Provider, opts.Model)
	if err != nil {
		return nil, err
	}
	if !e.providerReady(binding.Provider.Name) {
		return nil, e.providerUnavailable(binding.Provider.Name)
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

	sess, err := e.store.CreateSession(store.NewSession{
		Title:        opts.Title,
		Cwd:          opts.Cwd,
		DefaultAgent: binding.Agent.Name,
		Workflow:     wf.Name,
		Provider:     binding.Provider.Name,
		Model:        binding.Model,
	})
	if err != nil {
		return nil, err
	}
	sess.DefaultAgent = binding.Agent.Name
	if sess.Agents == nil {
		sess.Agents = map[string]domain.AgentState{}
	}
	sess.Agents[binding.Agent.Name] = domain.AgentState{Provider: binding.Provider.Name, Model: binding.Model}

	if opts.Scaffold || e.isSandbox(sess.Cwd) {
		if _, err := workflow.Scaffold(sess.Cwd); err != nil {
			return nil, fmt.Errorf("scaffold workspace: %w", err)
		}
	}
	if err := e.store.SaveSession(sess); err != nil {
		return nil, err
	}
	e.event(sess, domain.TurnEvent{
		Type: "session.created", Agent: binding.Agent.Name, Provider: binding.Provider.Name,
		Model: binding.Model, Workflow: wf.Name, Detail: sess.Cwd,
	})
	return sess, nil
}

// GetSession loads a session.
func (e *Engine) GetSession(id string) (*domain.Session, error) { return e.store.GetSession(id) }

// ListSessions returns newest-updated first.
func (e *Engine) ListSessions() ([]*domain.Session, error) { return e.store.ListSessions() }

// RenameSession sets the display title.
func (e *Engine) RenameSession(id, title string) error {
	sess, err := e.store.GetSession(id)
	if err != nil {
		return err
	}
	sess.Title = strings.TrimSpace(title)
	return e.store.SaveSession(sess)
}

// InitWorkspace scaffolds the workflow directory layout.
func (e *Engine) InitWorkspace(dir string) ([]string, error) {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return workflow.Scaffold(abs)
}

// DeleteSession stops its processes and removes its data. A project cwd is
// never deleted; only sandboxes under <home>/workspaces are.
func (e *Engine) DeleteSession(id string) error {
	sess, err := e.store.GetSession(id)
	if err != nil {
		return err
	}
	e.Cancel(id)
	e.CloseSession(id)
	if err := e.store.DeleteSession(id); err != nil {
		return err
	}
	if e.isSandbox(sess.Cwd) {
		_ = os.RemoveAll(sess.Cwd)
	}
	return nil
}

// SwitchModel changes the model for one agent's next turn.
func (e *Engine) SwitchModel(sessionID, agentName, model string) error {
	if strings.TrimSpace(model) == "" {
		return fmt.Errorf("empty model")
	}
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return err
	}
	agentName, state, err := e.agentState(sess, agentName)
	if err != nil {
		return err
	}
	if !e.providerReady(state.Provider) {
		return e.providerUnavailable(state.Provider)
	}

	key := liveKey(sessionID, agentName, state.Provider)
	e.mu.Lock()
	lc := e.live[key]
	e.mu.Unlock()
	if lc != nil && lc.model != model {
		p := e.providers[state.Provider]
		if p.Capabilities().LiveModelSwitch {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := lc.conv.SetModel(ctx, model)
			cancel()
			if err != nil {
				return fmt.Errorf("live model switch failed: %w", err)
			}
			e.mu.Lock()
			lc.model = model
			e.mu.Unlock()
		} else {
			// The next turn reopens with resume + new model.
			e.closeLive(key)
		}
	}

	sess.Agents[agentName] = domain.AgentState{Provider: state.Provider, Model: model}
	if err := e.store.SaveSession(sess); err != nil {
		return err
	}
	e.event(sess, domain.TurnEvent{
		Type: "model.switch", Agent: agentName, Provider: state.Provider, Model: model,
		Detail: "previous=" + state.Model,
	})
	return nil
}

// SwitchProvider changes the CLI an agent uses. The old native thread is kept
// so switching back can resume it and replay only the missed transcript.
func (e *Engine) SwitchProvider(sessionID, agentName, providerName, model string) error {
	if providerName == "" {
		return fmt.Errorf("empty provider")
	}
	spec, ok := e.cfg.Provider(providerName)
	if !ok {
		return fmt.Errorf("unknown provider %q (configured: %s)", providerName, strings.Join(e.cfg.ProviderNames(), ", "))
	}
	if !e.providerReady(providerName) {
		return e.providerUnavailable(providerName)
	}
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return err
	}
	agentName, state, err := e.agentState(sess, agentName)
	if err != nil {
		return err
	}
	if state.Provider == providerName && (model == "" || model == state.Model) {
		return nil
	}
	if model == "" || state.Provider != providerName {
		model = spec.DefaultModel
		if model == "" {
			model = e.cfg.DefaultModel
		}
	}
	sess.Agents[agentName] = domain.AgentState{Provider: providerName, Model: model}
	if err := e.store.SaveSession(sess); err != nil {
		return err
	}
	e.event(sess, domain.TurnEvent{
		Type: "provider.switch", Agent: agentName, Provider: providerName, Model: model,
		Detail: "previous=" + state.Provider,
	})
	return nil
}

// SetWorkflow activates a workflow for the session. Live conversations are
// closed so the new system prompt takes effect; their native ids are kept.
func (e *Engine) SetWorkflow(sessionID, name string) error {
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return err
	}
	wf, ok := e.workflows.Get(name, sess.Cwd)
	if !ok {
		return fmt.Errorf("unknown workflow %q", name)
	}
	if e.Active(sessionID) {
		return ErrBusy
	}
	sess.Workflow = wf.Name
	if err := e.store.SaveSession(sess); err != nil {
		return err
	}
	e.CloseSession(sessionID)
	e.event(sess, domain.TurnEvent{Type: "workflow.switch", Workflow: wf.Name, Detail: "hash=" + wf.Hash})
	return nil
}

// SetDefaultAgent changes which agent answers a bare prompt.
func (e *Engine) SetDefaultAgent(sessionID, agentName string) error {
	agent, err := e.ResolveAgent(agentName)
	if err != nil {
		return err
	}
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return err
	}
	sess.DefaultAgent = agent.Name
	return e.store.SaveSession(sess)
}

// agentState resolves the current provider/model binding for an agent in a
// session, filling defaults from agents.json when the session has no state.
func (e *Engine) agentState(sess *domain.Session, agentName string) (string, domain.AgentState, error) {
	name := agentName
	if name == "" {
		name = sess.DefaultAgent
	}
	if name == "" {
		name = e.cfg.DefaultAgent
	}
	agent, ok := e.cfg.Agent(name)
	if !ok {
		return "", domain.AgentState{}, fmt.Errorf("unknown agent %q", name)
	}
	st := sess.Agents[name]
	if st.Provider == "" {
		st.Provider = agent.Provider
	}
	if st.Model == "" {
		st.Model = agent.Model
	}
	if st.Provider == "" {
		st.Provider = e.cfg.DefaultProvider
	}
	if st.Model == "" {
		if p, ok := e.cfg.Provider(st.Provider); ok {
			st.Model = p.DefaultModel
		}
	}
	if st.Model == "" {
		st.Model = e.cfg.DefaultModel
	}
	return name, st, nil
}

func (e *Engine) providerReady(name string) bool {
	_, ok := e.providers[name]
	return ok
}

func (e *Engine) providerUnavailable(name string) error {
	spec, ok := e.cfg.Provider(name)
	if !ok {
		return fmt.Errorf("unknown provider %q", name)
	}
	if _, err := provider.LookPath(spec); err != nil {
		return fmt.Errorf("provider %q unavailable: %w", name, err)
	}
	return fmt.Errorf("provider %q has no adapter registered (type %q)", name, spec.Type)
}

func (e *Engine) isSandbox(dir string) bool {
	root := e.store.WorkspaceRoot()
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	return rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func (e *Engine) closeLive(key string) {
	e.mu.Lock()
	lc := e.live[key]
	delete(e.live, key)
	e.mu.Unlock()
	if lc != nil {
		_ = lc.conv.Close()
	}
}

func (e *Engine) event(sess *domain.Session, ev domain.TurnEvent) {
	ev.SessionID = sess.ID
	_, _ = e.store.AppendEvent(ev)
}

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
