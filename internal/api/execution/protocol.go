// Package protocol defines the execution protocol shared by execution clients and Loom.
package protocol

import (
	"context"
	"encoding/json"
	"errors"

	"loom/internal/api/resource"
)

// Executor runs a single execution. Only the worker owns CLI processes.
type Executor interface {
	Machine() resource.Machine
	ConfigureMachine(resource.Settings)
	Execute(context.Context, ExecutionRequest, Stream) (*Result, error)
}

// Only report this condition before submitting any native input.
var ErrNativeSessionUnavailable = errors.New("native_session_unavailable_before_input")

var ErrUnknown = errors.New("执行结果未确认")

type Supplement struct {
	ID, Text string
	Index    int
}

type Stream struct {
	TakeInput func(bool) string
	OnReady   func()
	// OnStarted observes actual acceptance of the initial input by the adapter.
	OnStarted   func() error
	OnWorkspace func(string)
	OnRejected  func(string, string)
	OnUnknown   func(string)
	Steer       <-chan Supplement
	OnState     func(string, bool)
	OnDelivered func(Supplement)
	OnText      func(string)
	OnTool      func(ToolEvent)
}

// ToolEvent is a normalized tool call/result notification.
type ToolEvent struct {
	Name   string
	Detail string
	Done   bool
}

// Usage is token accounting, normalized across CLIs.
type Usage struct {
	InputTokens       int `json:"input_tokens,omitempty"`
	OutputTokens      int `json:"output_tokens,omitempty"`
	CacheReadTokens   int `json:"cache_read_tokens,omitempty"`
	CacheCreateTokens int `json:"cache_create_tokens,omitempty"`
}

// Result is the outcome of one turn.
type Result struct {
	Artifacts     []string `json:"artifacts,omitempty"`
	Model         string
	UsageReported bool
	// Text is the final textual answer (what gets persisted).
	Text string
	// NativeID is the CLI session id observed during this turn.
	NativeID string
	IsError  bool
	NumTurns int
	Usage    Usage
}

// Publisher is the only server-provided stdio service. Workers must
// validate the complete launch specification against their local policy.
type Publisher struct {
	Name     string `json:"name"`
	Command  string `json:"command"`
	Argument string `json:"argument"`
}
type ExecutionRequest struct {
	// Content preserves attachment positions until local file resolution.
	Content       []Block           `json:"-"`
	MemberGrant   string            `json:"member_grant,omitempty"`
	Publisher     *Publisher        `json:"publisher,omitempty"`
	ReadGrants    map[string]string `json:"read_grants,omitempty"`
	Artifacts     []string          `json:"-"`
	ID            string            `json:"-"`
	Generation    uint64            `json:"-"`
	Prompt        string            `json:"-"`
	ResumeID      string            `json:"-"`
	InitWorkspace bool              `json:"init_workspace,omitempty"`
	Tools         []string          `json:"tools,omitempty"`
	Effort        string            `json:"effort,omitempty"`
	SystemPrompt  string            `json:"system_prompt,omitempty"`
	Model         string            `json:"model,omitempty"`
	Harness       string            `json:"harness"`
	Cwd           string            `json:"cwd"`
	Record        *RecordMeta       `json:"-"`
}
type RecordMeta struct {
	Group   string          `json:"group"`
	Created string          `json:"group_created_at"`
	First   json.RawMessage `json:"first"`
	Next    json.RawMessage `json:"next"`
}
