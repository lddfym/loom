// Package provider defines the seam between Loom's engine and any coding-agent
// CLI. An adapter implements Provider + Conversation; the engine only ever
// sees capabilities and normalized events.
//
// The contract is intentionally small. Anything a CLI cannot do is declared
// in Capabilities and degraded by the engine, not hidden in an adapter.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sync"

	"loom/internal/domain"
)

// Capabilities describes what an adapter can actually do.
type Capabilities struct {
	Streaming       bool // text arrives in chunks while the turn runs
	SoftInterrupt   bool // an interrupt ends the turn but keeps the process
	Steer           bool // new user text can be injected into a running turn
	LiveModelSwitch bool // model changes without restarting the process
	NativeResume    bool // a native session id can be resumed later
}

// Provider is one configured CLI adapter instance (e.g. "claude", "codex").
type Provider interface {
	Name() string
	Capabilities() Capabilities
	Models() []string
	// Open starts (or prepares) a conversation. Adapters may start the child
	// lazily on the first Turn.
	Open(ctx context.Context, opts OpenOptions) (Conversation, error)
}

// OpenOptions is the immutable configuration of one conversation.
type OpenOptions struct {
	Model          string
	ResumeID       string
	Cwd            string
	SystemPrompt   string
	PermissionMode string
	Env            []string
}

// Conversation is one logical (session, agent, provider) thread.
type Conversation interface {
	// Turn runs one turn. It blocks until the turn ends or ctx is cancelled.
	// Cancelling ctx should soft-interrupt when the adapter supports it.
	Turn(ctx context.Context, req TurnRequest) (*TurnResult, error)
	// Interrupt asks the CLI to stop the current turn (Esc semantics).
	Interrupt() error
	// SetModel changes the model for subsequent turns.
	SetModel(ctx context.Context, model string) error
	// NativeID returns the CLI's own session/thread id, if known.
	NativeID() string
	// Model returns the model the conversation will use next.
	Model() string
	// Close releases the process. It must be safe to call twice.
	Close() error
}

// TurnRequest is one user turn plus streaming callbacks.
type TurnRequest struct {
	Prompt string

	// Supplement receives text inserted while the turn is running. Only used
	// when Capabilities.Steer is true.
	Supplement <-chan string
	// OnSupplementDelivered fires when queued text actually reached the model.
	OnSupplementDelivered func(text, hookEvent string)

	OnText  func(text string)
	OnTool  func(ToolEvent)
	OnEvent func(Event)
}

// ToolEvent is a normalized tool call/result notification.
type ToolEvent struct {
	Name   string
	Detail string
	Done   bool
}

// Event is a raw provider event forwarded for observability. Kind is
// adapter-defined but conventionally one of init|assistant|tool|result|error.
type Event struct {
	Kind string
	Text string
	Raw  json.RawMessage
}

// Usage is token accounting, normalized across CLIs.
type Usage struct {
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheCreateTokens int
}

// TurnResult is the outcome of one turn.
type TurnResult struct {
	// Text is the final textual answer (what gets persisted).
	Text string
	// NativeID is the CLI session id observed during this turn.
	NativeID string
	IsError  bool
	NumTurns int
	Usage    Usage
}

// ErrUnavailable means the CLI binary is missing or not executable.
var ErrUnavailable = errors.New("provider unavailable")

// UnavailableError carries which command could not be found.
type UnavailableError struct {
	Provider string
	Command  string
	Err      error
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("provider %q unavailable: command %q: %v", e.Provider, e.Command, e.Err)
}

func (e *UnavailableError) Unwrap() error { return e.Err }

// LookPath verifies the configured command exists.
func LookPath(spec domain.ProviderSpec) (string, error) {
	if spec.Command == "" {
		return "", &UnavailableError{Provider: spec.Name, Command: spec.Command, Err: errors.New("empty command")}
	}
	p, err := exec.LookPath(spec.Command)
	if err != nil {
		return "", &UnavailableError{Provider: spec.Name, Command: spec.Command, Err: err}
	}
	return p, nil
}

// Factory builds one provider from its config.
type Factory func(spec domain.ProviderSpec) (Provider, error)

// Registry maps a provider type ("claude", "codex", ...) to its factory.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{factories: map[string]Factory{}} }

// Register adds or replaces a factory for a type.
func (r *Registry) Register(typeName string, f Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[typeName] = f
}

// Build instantiates every configured provider. Missing adapters and
// unavailable commands are returned as errors alongside the usable set, so
// Loom can still run with the providers that work.
func (r *Registry) Build(specs map[string]domain.ProviderSpec) (map[string]Provider, []error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := map[string]Provider{}
	var errs []error
	for name, spec := range specs {
		if spec.Name == "" {
			spec.Name = name
		}
		f, ok := r.factories[spec.Type]
		if !ok {
			errs = append(errs, fmt.Errorf("provider %q: unknown adapter type %q", name, spec.Type))
			continue
		}
		p, err := f(spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out[name] = p
	}
	return out, errs
}
