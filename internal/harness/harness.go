// Package harness defines local CLI adapters used by the runtime worker.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"

	"loom/internal/runtime"
)

// Runner opens a conversation on the execution machine.
type Runner interface {
	Name() string
	Capabilities() runtime.Capabilities
	Models() []string
	// Open starts (or prepares) a conversation. Adapters may start the child
	// lazily on the first Turn.
	Open(ctx context.Context, opts OpenOptions) (Conversation, error)
}

// OpenOptions is the immutable configuration of one conversation.
type OpenOptions struct {
	Tools          []string // Approved service.tool names only.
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
	Turn(ctx context.Context, req TurnRequest) (*runtime.Result, error)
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
	OnTool  func(runtime.ToolEvent)
	OnEvent func(Event)
}

// Event is a raw provider event forwarded for observability. Kind is
// adapter-defined but conventionally one of init|assistant|tool|result|error.
type Event struct {
	Kind string
	Text string
	Raw  json.RawMessage
}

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
func LookPath(spec Spec) (string, error) {
	if spec.Command == "" {
		return "", &UnavailableError{Provider: spec.Name, Command: spec.Command, Err: errors.New("empty command")}
	}
	p, err := exec.LookPath(spec.Command)
	if err != nil {
		return "", &UnavailableError{Provider: spec.Name, Command: spec.Command, Err: err}
	}
	return p, nil
}
