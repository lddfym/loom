// Package domain holds the pure data types shared by every layer of Loom.
//
// It deliberately has no dependencies: no IO, no config loading, no CLI
// knowledge. Anything that might one day be serialized lives here; behaviour
// lives in the layer that owns it.
package domain

import "time"

// Session is one continuous conversation. All agents and all providers that
// take part in it share one transcript; their native CLI threads are views
// over that transcript, tracked in Threads.
type Session struct {
	Schema int `json:"schema"`

	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	Cwd          string `json:"cwd"`
	DefaultAgent string `json:"default_agent"`
	Workflow     string `json:"workflow,omitempty"`

	// LastSeq is the highest message sequence written to the transcript.
	LastSeq int64 `json:"last_seq"`

	// Threads maps "agent|provider" to that pair's native CLI thread.
	Threads map[string]Thread `json:"threads,omitempty"`
	// Agents maps an agent name to the provider/model it currently speaks
	// through. A session may switch provider or model at any time.
	Agents map[string]AgentState `json:"agents,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ThreadKey is the canonical map key for an (agent, provider) pair.
func ThreadKey(agent, provider string) string { return agent + "|" + provider }

// Thread records how far a native CLI thread has consumed the shared
// transcript. LastSeq is what makes cross-provider context sync possible: it
// is the highest Seq the native thread has already seen.
type Thread struct {
	Agent    string `json:"agent"`
	Provider string `json:"provider"`
	NativeID string `json:"native_id,omitempty"`
	Model    string `json:"model,omitempty"`
	LastSeq  int64  `json:"last_seq"`
	// Handoffs counts how many times this thread was seeded/re-synced from
	// the transcript instead of continuing natively. Observability only.
	Handoffs  int64     `json:"handoffs,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AgentState is the current engine binding for one agent in one session.
type AgentState struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// Message is one line of the shared transcript. Messages are append-only.
type Message struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`

	// Role is user | assistant | system.
	Role string `json:"role"`
	// Kind is prompt | reply | steer | delegate | interrupted | handoff |
	// event. It lets history readers distinguish user intent from routing.
	Kind string `json:"kind,omitempty"`

	Agent    string `json:"agent,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`

	Text string `json:"text"`
	// From is the delegating agent for Kind=delegate (empty for the user).
	From string `json:"from,omitempty"`
	// Depth is the A2A hop depth at which this message was produced.
	Depth int `json:"depth,omitempty"`

	TaskID string    `json:"task_id,omitempty"`
	Ts     time.Time `json:"ts"`
}

// TurnEvent is an append-only audit record for engine-level decisions:
// turn start/end, model/provider switches, handoffs, A2A limits, errors.
type TurnEvent struct {
	ID           string    `json:"id"`
	SessionID    string    `json:"session_id"`
	TaskID       string    `json:"task_id,omitempty"`
	Agent        string    `json:"agent,omitempty"`
	Provider     string    `json:"provider,omitempty"`
	Model        string    `json:"model,omitempty"`
	Workflow     string    `json:"workflow,omitempty"`
	Type         string    `json:"type"` // turn.start | turn.end | provider.switch | ...
	Detail       string    `json:"detail,omitempty"`
	Error        string    `json:"error,omitempty"`
	DurationMS   int64     `json:"duration_ms,omitempty"`
	InputTokens  int       `json:"input_tokens,omitempty"`
	OutputTokens int       `json:"output_tokens,omitempty"`
	Ts           time.Time `json:"ts"`
}

// AgentSpec is a configured participant.
type AgentSpec struct {
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
	SystemPrompt     string `json:"system_prompt,omitempty"`
	SystemPromptFile string `json:"system_prompt_file,omitempty"`
}

// ProviderSpec is a configured CLI adapter instance.
type ProviderSpec struct {
	Name           string   `json:"-"`
	Type           string   `json:"type"`
	Command        string   `json:"command"`
	Args           []string `json:"args,omitempty"`
	ExtraArgs      []string `json:"extra_args,omitempty"`
	DefaultModel   string   `json:"default_model,omitempty"`
	Models         []string `json:"models,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	Env            []string `json:"env,omitempty"`
}

// Workflow is a Markdown instruction set, never code.
type Workflow struct {
	Name        string
	Description string
	WhenToUse   string
	Version     string
	Body        string
	Source      string // builtin | global | project
	Path        string
	Hash        string
}

// AgentBinding is a resolved (agent, provider, model) triple for one turn.
type AgentBinding struct {
	Agent    AgentSpec
	Provider ProviderSpec
	Model    string
}
