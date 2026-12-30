package collaboration

import (
	"time"
)

// TurnEvent is an append-only audit record for engine-level decisions:
// turn start/end, model/provider switches, handoffs, A2A limits, errors.
type TurnEvent struct {
	ExecutionID   string    `json:"execution_id,omitempty"`
	ID            string    `json:"id"`
	SessionID     string    `json:"session_id"`
	RequestID     string    `json:"request_id,omitempty"`
	Agent         string    `json:"agent,omitempty"`
	Provider      string    `json:"provider,omitempty"`
	Model         string    `json:"model,omitempty"`
	Workflow      string    `json:"workflow,omitempty"`
	Type          string    `json:"type"` // turn.start | turn.end | provider.switch | ...
	Detail        string    `json:"detail,omitempty"`
	Error         string    `json:"error,omitempty"`
	ReportedModel string    `json:"reported_model,omitempty"`
	UsageReported bool      `json:"usage_reported,omitempty"`
	DurationMS    int64     `json:"duration_ms,omitempty"`
	InputTokens   int       `json:"input_tokens,omitempty"`
	OutputTokens  int       `json:"output_tokens,omitempty"`
	Ts            time.Time `json:"ts"`
}

func (e *Workspace) event(sessionID string, ev TurnEvent) {
	ev.SessionID = sessionID
	_, _ = e.store.AppendEvent(ev)
}
