// Package protocol defines the execution protocol shared by execution clients and Loom.
package protocol

import (
	"context"
	"encoding/json"
	"errors"

	"loom/internal/api/resource"
	"loom/internal/api/storage"
)

// Executor runs a single execution. Only the worker owns CLI processes.
type Executor interface {
	Machine() resource.Machine
	ConfigureMachine(resource.Settings)
	Execute(context.Context, ExecutionRequest, Stream) (*Result, error)
}

var ErrUnknown = errors.New("执行结果未确认")

type Supplement struct{ ID, Text string }

type Stream struct {
	// OnStarted observes a running turn. It never grants permission.
	OnStarted   func() error
	OnRejected  func(string, string)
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
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheCreateTokens int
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
	Publisher     *Publisher        `json:"publisher,omitempty"`
	ReadGrants    map[string]string `json:"read_grants,omitempty"`
	Artifacts     []string          `json:"artifacts,omitempty"`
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
type Frame struct {
	Storage   *storage.Access    `json:"storage,omitempty"`
	Kind      string             `json:"kind"`
	ID        string             `json:"execution_id,omitempty"`
	InputID   string             `json:"input_id,omitempty"`
	Instance  string             `json:"instance_id,omitempty"`
	State     string             `json:"state,omitempty"`
	Op        string             `json:"op,omitempty"`
	Type      string             `json:"type,omitempty"`
	Outcome   string             `json:"outcome,omitempty"`
	Reports   []Frame            `json:"reports,omitempty"`
	Machine   *resource.Machine  `json:"machine,omitempty"`
	Settings  *resource.Settings `json:"settings,omitempty"`
	Stats     *resource.Stats    `json:"stats,omitempty"`
	Steer     bool               `json:"can_steer,omitempty"`
	Text      string             `json:"text,omitempty"`
	Tool      *ToolEvent         `json:"tool,omitempty"`
	Result    *Result            `json:"result,omitempty"`
	Error     string             `json:"error,omitempty"`
	Request   *ExecutionRequest  `json:"snapshot,omitempty"`
	Prompt    string             `json:"prompt,omitempty"`
	Native    string             `json:"native_session_id,omitempty"`
	Record    *RecordMeta        `json:"record_meta,omitempty"`
	Cancelled bool               `json:"-"`
}
type wire Frame

func (f Frame) MarshalJSON() ([]byte, error) {
	if t := f.Request; t != nil {
		f.ID = t.ID
		f.Prompt = t.Prompt
		f.Native = t.ResumeID
		f.Record = t.Record
	}
	if f.Kind == "finished" && f.Outcome == "" {
		switch {
		case f.Cancelled:
			f.Outcome = "cancelled"
		case f.Error != "" || f.Result == nil || f.Result.IsError:
			f.Outcome = "failed"
		default:
			f.Outcome = "completed"
		}
	}
	return json.Marshal(wire(f))
}
func (f *Frame) UnmarshalJSON(data []byte) error {
	var v wire
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = Frame(v)
	if t := f.Request; t != nil {
		t.ID = f.ID
		t.Prompt = f.Prompt
		t.ResumeID = f.Native
		t.Record = f.Record
	}
	f.Cancelled = f.Outcome == "cancelled"
	return nil
}
