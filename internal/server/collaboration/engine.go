// Package collaboration manages sessions and submits turns to runtimes.
package collaboration

import (
	"context"
	"errors"
	"slices"
	"strings"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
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

// Engine coordinates sessions and individual turns.
type Engine struct {
	cfg       *config.Config
	store     Repository
	workflows WorkflowSource
	providers map[string]protocol.Executor

	Scheduler *Scheduler
}

// New builds an engine.
func New(ctx context.Context, cfg *config.Config, st Repository, providers map[string]protocol.Executor, wf WorkflowSource) *Engine {
	e := &Engine{
		cfg:       cfg,
		store:     st,
		workflows: wf,
		providers: providers,
	}
	e.Scheduler = newScheduler(ctx, e)
	return e
}

func (e *Engine) Home() string                          { return e.store.Root() }
func (e *Engine) Catalog() (Catalog, error)             { return e.store.Catalog() }
func (e *Engine) Messages(id string) ([]Message, error) { return e.store.ListMessages(id, 0) }
func (e *Engine) Events(id string) ([]TurnEvent, error) { return e.store.ListEvents(id, 0) }

func (e *Engine) Cancel(id string)      { e.Scheduler.Stop(id) }
func (e *Engine) Active(id string) bool { return e.Scheduler.Active(id) }

// ProviderInfo joins the machine inventory with user-defined model names.
type ProviderInfo struct {
	Name    string
	Machine resource.Machine
}

func (e *Engine) Providers(c Catalog) []ProviderInfo {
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
func (e *Engine) DefaultAgent() string { return e.cfg.DefaultAgent }

// DefaultProvider returns the configured default provider name.
func (e *Engine) DefaultProvider() string { return e.cfg.DefaultProvider }

// WorkflowList lists registered workflows.
func (e *Engine) WorkflowList() ([]knowledge.Workflow, []error) {
	return e.workflows.List()
}
