// Package ai defines the server-side operations available to a bound AI member.
package ai

import (
	"context"
	"errors"
	"slices"
	"strings"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
)

// The transport binds the sender and session. Neither is a tool argument.
type Send struct {
	Operation  string
	Recipients []string
	Text       string
}

type Decision struct {
	MemberID string `json:"member_id"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
}
type Receipt struct {
	Deliveries []Decision `json:"deliveries,omitempty"`
	MessageID  string     `json:"message_id"`
	Status     string     `json:"status"`
	Recipients []string   `json:"recipients"`
}

type Sender func(context.Context, Send) (Receipt, error)

// Compose resolves only structured recipients. The model cannot submit the
// sender identity or a raw instruction to bypass the current membership.
func (cmd Send) Compose(x *execution.Execution, d member.Directory) (member.Outgoing, error) {
	if cmd.Recipients == nil {
		return member.Outgoing{}, errors.New("to is required; use [] to publish only")
	}
	if strings.TrimSpace(cmd.Operation) == "" || len(cmd.Operation) > 128 || strings.TrimSpace(cmd.Text) == "" {
		return member.Outgoing{}, errors.New("operation_id and text are required")
	}
	ids := []string{}
	var group string
	var blocks []messaging.Block
	for _, id := range cmd.Recipients {
		if slices.Contains(ids, id) {
			continue
		}
		if x.Config != nil && x.Config.AllowsGroup(id) {
			if len(cmd.Recipients) != 1 {
				return member.Outgoing{}, errors.New("跨群消息只支持一个目标")
			}
			group = id
			blocks = append(blocks, messaging.Block{Type: "group", Group: id})
			continue
		}
		name := d.Name(id)
		if name == "" || id == x.MemberID || x.Config == nil || !x.Config.AllowsMember(name, id, true) {
			return member.Outgoing{}, errors.New("unknown or unavailable recipient")
		}
		ids = append(ids, id)
		blocks = append(blocks, messaging.Block{Type: "mention", MemberID: id})
	}
	blocks = append(blocks, messaging.Block{Type: "text", Text: cmd.Text})

	return member.Outgoing{
		Recipients: ids, NewTurn: true, Group: group,
		Message: messaging.Message{
			Sender: x.MemberID, Role: "assistant", Kind: "send", Agent: x.Agent,
			ExecutionID: x.ID, SourceID: cmd.Operation, Text: cmd.Text, Content: blocks, Depth: x.Depth,
		},
	}, nil
}
