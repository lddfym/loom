package ai

import (
	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai/execution"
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
	Input                   []protocol.Block
}

type Prompt struct {
	System       string
	Input        []protocol.Block
	HistoryCount int
}

type Invitation struct{ Name, Profile string }

// The zero value requests no final publication. The member resolves the
// draft against the current roster and the frozen execution scope.
type Final struct {
	member.Draft
	Invitations []Invitation
	Selection   *execution.Selection
}

// The policy defines the argument type. Only the authenticated adapter can
// turn the resulting command into a publication.
type SendTool struct {
	Description  string
	NewArguments func() SendArguments
}

type SendArguments interface {
	Command() (Send, error)
}

// The same policy prepares first inputs, supplements and recovery and
// interprets the result. A different ID invalidates a native binding.
type Interaction interface {
	ID() string
	Render(PromptData) []protocol.Block
	Build(PromptInput) (Prompt, error)
	Decode(text string, tool bool) Final
	SendTool() *SendTool
}

// Options are candidates for a temporary selection, never active grants.
type Options struct {
	Skills []string `json:"skills,omitempty"`
	Tools  []string `json:"tools,omitempty"`
	Models []string `json:"models,omitempty"`
}
