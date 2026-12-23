// Package collaboration manages sessions and submits turns to runtimes.
package collaboration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"loom/internal/config"
	"loom/internal/knowledge"
	"loom/internal/runtime"
)

// ErrBusy means the session already has a running turn.
var ErrBusy = errors.New("a turn is already running in this session")

// WorkflowSource supplies definitions. Selection and progress belong to a session.
type WorkflowSource interface {
	Publish(name, body string, replace bool) error
	Get(name, projectCwd string) (knowledge.Workflow, bool)
	List(projectCwd string) ([]knowledge.Workflow, []error)
}

// Engine coordinates sessions and individual turns.
type Engine struct {
	cfg       *config.Config
	store     Repository
	workflows WorkflowSource
	providers map[string]runtime.Executor

	mu     sync.Mutex
	active map[string]context.CancelFunc
}

// New builds an engine.
func New(cfg *config.Config, st Repository, providers map[string]runtime.Executor, wf WorkflowSource) *Engine {
	return &Engine{
		cfg:       cfg,
		store:     st,
		workflows: wf,
		providers: providers,
		active:    map[string]context.CancelFunc{},
	}
}

func (e *Engine) Home() string                          { return e.store.Root() }
func (e *Engine) Catalog() (Catalog, error)             { return e.store.Catalog() }
func (e *Engine) Messages(id string) ([]Message, error) { return e.store.ListMessages(id, 0) }
func (e *Engine) Events(id string) ([]TurnEvent, error) { return e.store.ListEvents(id, 0) }

// Cancel affects only this session's running batch.
func (e *Engine) Cancel(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	cancel := e.active[id]
	if cancel != nil {
		cancel()
	}
	return cancel != nil
}

// Active reports whether a session currently has a running turn.
func (e *Engine) Active(sessionID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active[sessionID] != nil
}

// ProviderInfo joins the machine inventory with user-defined model names.
type ProviderInfo struct {
	Name    string
	Machine runtime.Machine
}

func (e *Engine) Providers(c Catalog) []ProviderInfo {
	out := make([]ProviderInfo, 0, len(e.providers))
	for name, ep := range e.providers {
		m := ep.Machine()
		m.Harnesses = slices.Clone(m.Harnesses)
		for i, h := range m.Harnesses {
			m.Harnesses[i].Models = mergeModels(h.Models, c.Models, name, h.Name)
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

// WorkflowList returns merged workflows for a project directory.
func (e *Engine) WorkflowList(projectCwd string) ([]knowledge.Workflow, []error) {
	return e.workflows.List(projectCwd)
}

func mergeModels(base []string, models map[string][]string, machine, harness string) []string {
	out := slices.Clone(base)
	var extra []string
	for model, targets := range models {
		if len(targets) == 0 || slices.Contains(targets, machine) || (harness != "" && slices.Contains(targets, machine+"/"+harness)) {
			if !slices.Contains(out, model) {
				extra = append(extra, model)
			}
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}
