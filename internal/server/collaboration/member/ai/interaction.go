package ai

import (
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/knowledge"
)

const SendPermission = "loom.send_message"

type Peer struct{ ID, Name string }
type Identity struct {
	Session, Self string
	Peers         []Peer
	Parent        string
	Children      []Peer
}

type HistoryEntry struct {
	Origin     string
	Reference  bool
	Message    messaging.Message
	Deliveries []messaging.Delivery
	Approval   *messaging.Approval
}

type Resource struct{ Name, Body string }

type PromptInput struct {
	Identity
	Agent, Description, Cwd string
	Base, Profile, Local    string
	Agents                  []string
	Workflow                knowledge.Workflow
	Settings                session.Settings
	Child, Delegation, Tool bool
	Skills, Invitations     []Resource
	MaxAgents, Remaining    int
	Options                 Options
	Experience              *knowledge.Experience
	Evidence                []knowledge.Evidence
	History                 []HistoryEntry
	Input                   string
}

type Prompt struct {
	System, Input string
	HistoryCount  int
}

type Invitation struct{ Name, Profile string }

// A nil Syntax makes the final answer literal. Only the server resolves
// addresses, checks grants and commits the resulting actions.
type Final struct {
	Invalid     error
	Invitations []Invitation
	Selection   string
	Text        string
	Syntax      *member.Parsed
}

// The same policy prepares first inputs, supplements and recovery and
// interprets the result. A different ID invalidates a native binding.
type Interaction interface {
	ID() string
	Render(PromptData) string
	Build(PromptInput) (Prompt, error)
	Decode(text string, tool bool) Final
	SendDescription() string
}

// Options are candidates for a temporary selection, never active grants.
type Options struct {
	Skills []string `json:"skills,omitempty"`
	Tools  []string `json:"tools,omitempty"`
	Models []string `json:"models,omitempty"`
}
