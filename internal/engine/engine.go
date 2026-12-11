// Package engine orchestrates Loom sessions. It owns turn serialization,
// provider/model/workflow selection, context handoff between native CLI
// threads, and agent-to-agent delegation.
//
// It never speaks a CLI protocol: all interaction goes through provider
// adapters, and all state through the store.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"loom/internal/config"
	"loom/internal/domain"
	"loom/internal/provider"
	"loom/internal/store"
	"loom/internal/workflow"
)

// ErrBusy means the session already has a running turn.
var ErrBusy = errors.New("a turn is already running in this session")

// Engine is the single-process orchestrator.
type Engine struct {
	cfg       *config.Config
	store     *store.Store
	workflows *workflow.Registry
	providers map[string]provider.Provider

	mu     sync.Mutex
	live   map[string]*liveConv
	active map[string]*activeTurn
	closed bool
}

type liveConv struct {
	conv        provider.Conversation
	agent       string
	provider    string
	model       string
	fingerprint string
	lastUsed    time.Time
}

type activeTurn struct {
	cancel  context.CancelFunc
	agent   string
	started time.Time
}

// New builds an engine.
func New(cfg *config.Config, st *store.Store, providers map[string]provider.Provider, wf *workflow.Registry) *Engine {
	return &Engine{
		cfg:       cfg,
		store:     st,
		workflows: wf,
		providers: providers,
		live:      map[string]*liveConv{},
		active:    map[string]*activeTurn{},
	}
}

// Config exposes the resolved configuration (read-only use).
func (e *Engine) Config() *config.Config { return e.cfg }

// Store exposes the store (read-only use by the CLI).
func (e *Engine) Store() *store.Store { return e.store }

// WorkflowRegistry exposes the workflow registry.
func (e *Engine) WorkflowRegistry() *workflow.Registry { return e.workflows }

func liveKey(sessionID, agent, providerName string) string {
	return sessionID + "\x00" + agent + "\x00" + providerName
}

// fingerprint covers everything that requires a fresh process when it changes.
// The model is deliberately excluded: it is switched in place when the provider
// supports it, and compared separately otherwise.
func fingerprint(providerName, systemPrompt, cwd, permission string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{providerName, systemPrompt, cwd, permission}, "\x00")))
	return hex.EncodeToString(h[:])[:16]
}

// Cancel interrupts the running turn of a session. The CLI process and its
// native context survive when the provider supports soft interrupt.
func (e *Engine) Cancel(sessionID string) bool {
	e.mu.Lock()
	a := e.active[sessionID]
	e.mu.Unlock()
	if a == nil {
		return false
	}
	a.cancel()
	return true
}

// Active reports whether a session currently has a running turn.
func (e *Engine) Active(sessionID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active[sessionID] != nil
}

// Close stops every live CLI process.
func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	convs := make([]provider.Conversation, 0, len(e.live))
	for _, lc := range e.live {
		convs = append(convs, lc.conv)
	}
	e.live = map[string]*liveConv{}
	e.mu.Unlock()
	for _, c := range convs {
		_ = c.Close()
	}
}

// CloseSession stops live processes for one session (all agents/providers).
func (e *Engine) CloseSession(sessionID string) {
	prefix := sessionID + "\x00"
	e.mu.Lock()
	var convs []provider.Conversation
	for key, lc := range e.live {
		if strings.HasPrefix(key, prefix) {
			convs = append(convs, lc.conv)
			delete(e.live, key)
		}
	}
	e.mu.Unlock()
	for _, c := range convs {
		_ = c.Close()
	}
}

// Status is the observable state of one session.
type Status struct {
	Session *domain.Session
	Active  bool
	Live    []LiveStatus
}

// LiveStatus describes one open native conversation.
type LiveStatus struct {
	Agent    string
	Provider string
	Model    string
	NativeID string
}

// GetStatus returns session metadata plus live process state.
func (e *Engine) GetStatus(sessionID string) (*Status, error) {
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return nil, err
	}
	prefix := sessionID + "\x00"
	e.mu.Lock()
	st := &Status{Session: sess, Active: e.active[sessionID] != nil}
	for key, lc := range e.live {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		st.Live = append(st.Live, LiveStatus{
			Agent:    lc.agent,
			Provider: lc.provider,
			Model:    lc.model,
			NativeID: lc.conv.NativeID(),
		})
	}
	e.mu.Unlock()
	sort.Slice(st.Live, func(i, j int) bool {
		if st.Live[i].Agent == st.Live[j].Agent {
			return st.Live[i].Provider < st.Live[j].Provider
		}
		return st.Live[i].Agent < st.Live[j].Agent
	})
	return st, nil
}

// ProviderInfo is the CLI-facing description of a provider.
type ProviderInfo struct {
	Name         string
	Type         string
	Command      string
	Available    bool
	Error        string
	DefaultModel string
	Models       []string
	Capabilities provider.Capabilities
}

// Providers lists configured providers and whether their binary resolves.
func (e *Engine) Providers() []ProviderInfo {
	var out []ProviderInfo
	for _, name := range e.cfg.ProviderNames() {
		spec, _ := e.cfg.Provider(name)
		info := ProviderInfo{
			Name:         name,
			Type:         spec.Type,
			Command:      spec.Command,
			DefaultModel: spec.DefaultModel,
		}
		if p, ok := e.providers[name]; ok {
			info.Available = true
			info.Models = p.Models()
			info.Capabilities = p.Capabilities()
		} else if _, err := provider.LookPath(spec); err != nil {
			info.Error = err.Error()
		} else {
			info.Error = fmt.Sprintf("no adapter registered for type %q", spec.Type)
		}
		out = append(out, info)
	}
	return out
}

// Agents returns configured agent specs.
func (e *Engine) Agents() []domain.AgentSpec { return e.cfg.Agents }

// DefaultAgent returns the configured default agent name.
func (e *Engine) DefaultAgent() string { return e.cfg.DefaultAgent }

// DefaultProvider returns the configured default provider name.
func (e *Engine) DefaultProvider() string { return e.cfg.DefaultProvider }

// ResolveAgent resolves a name ("" = default).
func (e *Engine) ResolveAgent(name string) (domain.AgentSpec, error) {
	a, ok := e.cfg.Agent(name)
	if !ok {
		return domain.AgentSpec{}, fmt.Errorf("unknown agent %q (configured: %s)", name, strings.Join(e.cfg.AgentNames(), ", "))
	}
	return a, nil
}

// WorkflowList returns merged workflows for a project directory.
func (e *Engine) WorkflowList(projectCwd string) ([]domain.Workflow, []error) {
	return e.workflows.List(projectCwd)
}
