// Package runtime defines the task protocol shared by execution clients and Loom.
package runtime

import "context"

// Executor runs a single task. Only the worker owns CLI processes.
type Executor interface {
	Machine() Machine
	ConfigureMachine(Settings)
	Execute(context.Context, Task, Stream) (*Result, error)
}

type Stream struct {
	OnText func(string)
	OnTool func(ToolEvent)
}

// Capabilities describes what an adapter can actually do.
type Capabilities struct {
	Streaming       bool // text arrives in chunks while the turn runs
	SoftInterrupt   bool // an interrupt ends the turn but keeps the process
	Steer           bool // new user text can be injected into a running turn
	LiveModelSwitch bool // model changes without restarting the process
	NativeResume    bool // a native session id can be resumed later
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

// Only turn data travels to the client. The client owns its local CLI config.
type Task struct {
	Tools                                                   []string
	ID, Prompt, SystemPrompt, Model, ResumeID, Harness, Cwd string
}

// An empty update checks that a task is still active.
type Update struct {
	ID     string
	Text   string     `json:",omitempty"`
	Tool   *ToolEvent `json:",omitempty"`
	Result *Result    `json:",omitempty"`
	Error  string     `json:",omitempty"`
}

type Harness struct {
	Capabilities Capabilities
	Cwd          string
	Used, Limit  int
	Tools        []string
	Primary      bool
	Name         string
	Models       []string
	DefaultModel string
}

type Machine struct {
	Settings              Settings
	Capacity, Used, Limit int
	Online                bool
	Harnesses             []Harness
}

// Settings is keyed by stable runtime identity. Zero limits inherit capacity.
type Settings struct {
	Label  string         `json:"label,omitempty"`
	Cwd    string         `json:"cwd,omitempty"`
	Limit  int            `json:"limit,omitempty"`
	Limits map[string]int `json:"limits,omitempty"`
}

func (m Machine) Resolve(name, dir string) (Harness, string) {
	for _, h := range m.Harnesses {
		if name == h.Name || name == "" && h.Primary {
			if dir == "" {
				dir = m.Settings.Cwd
			}
			if dir == "" {
				dir = h.Cwd
			}
			if dir == "" {
				dir = "."
			}
			return h, dir
		}
	}
	return Harness{}, dir
}
