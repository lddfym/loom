package ai

import "time"

// Binding is the current engine binding for one agent in one session.
type Binding struct {
	Workflow       string     `json:"workflow,omitempty"`
	ID             string     `json:"id"`
	ClearedThrough *int64     `json:"cleared_through,omitempty"`
	Epoch          int        `json:"context_epoch"`
	Offline        bool       `json:"offline,omitempty"`
	OfflineAt      *time.Time `json:"offline_at,omitempty"`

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

// Freeze the deadline on the first disconnected observation. Subsequent
// configuration changes only affect a future disconnect.
func (a *Binding) ObserveRuntime(online bool, at time.Time, grace time.Duration) bool {
	if online {
		if a.OfflineAt == nil {
			return false
		}
		a.OfflineAt = nil
	} else {
		if a.OfflineAt != nil {
			return false
		}
		deadline := at.Add(grace)
		a.OfflineAt = &deadline
	}
	return true
}
func (a Binding) IsOffline(at time.Time) bool {
	return a.Offline || a.OfflineAt != nil && !at.Before(*a.OfflineAt)
}
