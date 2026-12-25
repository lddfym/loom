package execution

import (
	"context"
	"errors"
	"time"

	"loom/internal/api/execution"
)

// Execution is the durable unit of work. The session owns its ordered records.
// Input becomes transcript history only after the start decision.
type Execution struct {
	Outputs                  []string `json:",omitempty"`
	StopRequested            bool     `json:",omitempty"`
	ID, MessageID, RequestID string
	Assignment
	Original                                      string `json:",omitempty"`
	State, Error                                  string
	CreatedAt, SubmittedAt, StartedAt, FinishedAt *time.Time
	Config                                        *Snapshot `json:",omitempty"`
	Pending, PendingID, Partial                   string    `json:",omitempty"`
	Confirmed                                     bool      `json:",omitempty"`
}

type Snapshot struct {
	InitWorkspace                                   bool
	Provider, Harness, Model, Effort, Cwd, Workflow string
	Tools                                           []string
}

type Link struct {
	ExecutionID string `json:"execution_id"`
	SessionID   string `json:"session_id"`
	Relation    string `json:"relation"`
}
type Assignment struct {
	Links                    []Link   `json:",omitempty"`
	Artifacts                []string `json:",omitempty"`
	Agent, Kind, From, Input string
	Depth                    int
	Primary                  bool
	Selection                *Selection `json:",omitempty"`
}

type Selection struct {
	Skills []string `json:"skills"`
	Tools  []string `json:"tools"`
	Model  string   `json:"model"`
	Task   string   `json:"task"`
}

// Finish preserves unconfirmed work for receipt reconciliation. Only the
// committed transcript may replace a submitted input.
func (x *Execution) Finish(err error, partial string, recorded bool) error {
	t := time.Now().UTC()
	x.FinishedAt = &t
	switch {
	case x.State == "withdrawn":
		err = nil
	case errors.Is(err, protocol.ErrUnknown):
		x.State = "unknown"
		x.Partial = partial
		x.FinishedAt = nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		x.State = "cancelled"
	case err != nil:
		x.State = "failed"
	default:
		x.State = "completed"
	}
	if err != nil {
		x.Error = err.Error()
	}
	// The transcript now owns the accepted input. Keep pending text only
	// when no corresponding transcript message exists.
	if x.StartedAt != nil && recorded {
		x.Input = ""
	}

	return err
}
