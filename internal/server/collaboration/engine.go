// Package collaboration manages sessions and submits turns to runtimes.
package collaboration

import (
	"context"
	"errors"
	"slices"
	"strings"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/config"
	"loom/internal/server/knowledge"
)

// ErrBusy means the session already has a running turn.
var ErrBusy = errors.New("a turn is already running in this session")

// WorkflowSource supplies definitions. Selection and progress belong to a session.
type WorkflowSource interface {
	Publish(name, body string, replace bool) error
	Get(name string) (knowledge.Workflow, bool)
	List() ([]knowledge.Workflow, []error)
}

// Engine wires the workspace and AI member scheduler together. The workspace
// does not call back into the scheduler.
type Engine struct {
	*Workspace
	*Scheduler
}

type Workspace struct {
	coordinators     map[string]ai.Coordination
	coordinationHelp map[string]string
	selections       map[string]ai.ContextSelection
	interactions     map[string]ai.Interaction
	selection        ai.ContextSelection
	interaction      ai.Interaction
	cfg              *config.Config
	store            Repository
	workflows        WorkflowSource
	providers        map[string]protocol.Executor
}

// New builds an engine.
func New(ctx context.Context, cfg *config.Config, st Repository, providers map[string]protocol.Executor, wf WorkflowSource, selection ai.ContextSelection, interaction ai.Interaction, options ...PolicyOption) *Engine {
	if selection == nil || interaction == nil {
		panic("context and interaction policies required")
	}
	e := &Workspace{coordinationHelp: map[string]string{}, coordinators: map[string]ai.Coordination{}, cfg: cfg, store: st, workflows: wf, providers: providers,
		selections: make(map[string]ai.ContextSelection), interactions: make(map[string]ai.Interaction)}
	WithContextSelection(selection)(e)
	WithInteraction(interaction)(e)
	for _, option := range options {
		option(e)
	}
	return &Engine{Workspace: e, Scheduler: newScheduler(ctx, e)}
}

func (e *Workspace) SendTools() map[string]ai.SendTool {
	tools := map[string]ai.SendTool{}
	for id, p := range e.interactions {
		if tool := p.SendTool(); tool != nil {
			tools[id] = *tool
		}
	}
	return tools
}

func (e *Workspace) Home() string              { return e.store.Root() }
func (e *Workspace) Catalog() (Catalog, error) { return e.store.Catalog() }
func (e *Workspace) Messages(id string) ([]messaging.Message, error) {
	return e.store.ListMessages(id, 0)
}
func (e *Workspace) Events(id string) ([]TurnEvent, error) { return e.store.ListEvents(id, 0) }

func (e *Engine) Cancel(id string)      { e.Scheduler.Stop(id) }
func (e *Engine) Active(id string) bool { return e.Scheduler.Active(id) }

// ProviderInfo joins the machine inventory with user-defined model names.
type ProviderInfo struct {
	Name    string
	Machine resource.Machine
}

func (e *Workspace) Providers(c Catalog) []ProviderInfo {
	out := make([]ProviderInfo, 0, len(e.providers))
	for name, ep := range e.providers {
		m := ep.Machine()
		m.Harnesses = slices.Clone(m.Harnesses)
		for i, h := range m.Harnesses {
			m.Harnesses[i].Models = c.Models.Merge(h.Models, name, h.Name)
		}
		out = append(out, ProviderInfo{Name: name, Machine: m})
	}
	slices.SortFunc(out, func(a, b ProviderInfo) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// DefaultAgent returns the configured default agent name.
func (e *Workspace) DefaultAgent() string { return e.cfg.DefaultAgent }

// DefaultProvider returns the configured default provider name.
func (e *Workspace) DefaultProvider() string { return e.cfg.DefaultProvider }

func (e *Workspace) DefaultModel() string { return e.cfg.DefaultModel }

func (e *Workspace) DefaultWorkflow() string { return e.cfg.DefaultWorkflow }

// WorkflowList lists registered workflows.
func (e *Workspace) WorkflowList() ([]knowledge.Workflow, []error) {
	return e.workflows.List()
}
