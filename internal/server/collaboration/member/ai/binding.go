package ai

import "time"

// Binding is the current engine binding for one agent in one session.
type Binding struct {
	ID             string     `json:"id"`
	ClearedThrough *int64     `json:"cleared_through,omitempty"`
	Epoch          int        `json:"context_epoch"`
	Offline        bool       `json:"offline,omitempty"`
	Unavailable    *time.Time `json:"unavailable,omitempty"`

	Effort        string   `json:"effort,omitempty"`
	Profile       string   `json:"profile,omitempty"`
	Creator       string   `json:"creator,omitempty"`
	InitWorkspace bool     `json:"init_workspace,omitempty"`
	Cwd           string   `json:"cwd,omitempty"`
	Harness       string   `json:"harness,omitempty"`
	Prompt        string   `json:"prompt,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Skills        []string `json:"skills"`
	Tools         []string `json:"tools"`
	Provider      string   `json:"provider,omitempty"`
	Model         string   `json:"model,omitempty"`
}
