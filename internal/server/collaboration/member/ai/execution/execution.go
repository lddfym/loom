package execution

import (
	"context"
	"errors"
	"slices"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/knowledge"
)

// Input links one submitted frame to the messages that formed it.
type Input struct {
	BackgroundIDs []string `json:",omitempty"`
	MessageIDs    []string
	State         string
}

// Execution begins at formal submission. A retry gets a fresh ID.
type Execution struct {
	Resumed  bool
	Evidence []knowledge.Evidence
	MemberID string
	Epoch    int
	Inputs   []Input
	ReplyID  string
	Instance string

	ResolvedCwd              string   `json:",omitempty"`
	Outputs                  []string `json:",omitempty"`
	StopRequested            bool     `json:",omitempty"`
	ID, MessageID, RequestID string
	Assignment
	Original                                      string `json:",omitempty"`
	State, Error                                  string
	CreatedAt, SubmittedAt, StartedAt, FinishedAt *time.Time
	Config                                        *Snapshot `json:",omitempty"`
	AppendIndex                                   int       `json:",omitempty"`
	Pending, PendingID, Partial                   string    `json:",omitempty"`
	Confirmed                                     bool      `json:",omitempty"`
}

type Snapshot struct {
	Coordination, OwnerID                           string            `json:",omitempty"`
	ContextSelection                                string            `json:",omitempty"`
	Interaction                                     string            `json:",omitempty"`
	Members                                         map[string]string `json:",omitempty"`
	Groups                                          []string          `json:",omitempty"`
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
	Lookup            string   `json:"-"` // Raw retrieval query, never persisted or passed to the harness.
	Origin            string   `json:",omitempty"`
	Links             []Link   `json:",omitempty"`
	Artifacts         []string `json:",omitempty"`
	Agent, Kind, From string
	Input             []protocol.Block `json:"-"`
	Depth             int
	Primary           bool
	Selection         *Selection `json:",omitempty"`
}

type Selection struct {
	Skills []string `json:"skills"`
	Tools  []string `json:"tools"`
	Model  string   `json:"model"`
	Task   string   `json:"task"`
}

// Finish preserves unconfirmed work for receipt reconciliation.
func (x *Execution) Finish(err error, partial string) error {
	t := time.Now().UTC()
	x.FinishedAt = &t
	switch {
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
	if x.FinishedAt != nil {
		x.Input = nil
	}
	return err
}

// The displayed name may change. An explicit ID survives renaming, but
// reassigning the old name must never redirect a pending answer.
func (s *Snapshot) AllowsMember(name, id string, byID bool) bool {
	if id == "" {
		return false
	}
	if !byID {
		return s.Members[name] == id
	}
	for _, member := range s.Members {
		if member == id {
			return true
		}
	}
	return false
}

func (s *Snapshot) AllowsGroup(id string) bool { return slices.Contains(s.Groups, id) }
