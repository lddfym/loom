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

// The transport must advertise the tool contract of the authorized attempt.
type SendingTool struct {
	Interaction string
	Send        Sender
}

type Sender func(context.Context, Send) (Receipt, error)

// Compose resolves only structured recipients. The model cannot submit the
// sender identity or a raw instruction to bypass the current membership.
func (cmd Send) Compose(x *execution.Execution, d member.Directory) (member.Outgoing, error) {
	if cmd.Recipients == nil {
		return member.Outgoing{}, errors.New("recipients required; use [] to publish only")
	}
	if strings.TrimSpace(cmd.Operation) == "" || len(cmd.Operation) > 128 || strings.TrimSpace(cmd.Text) == "" {
		return member.Outgoing{}, errors.New("operation identifier and text are required")
	}
	if x.Config == nil {
		return member.Outgoing{}, errors.New("missing execution scope")
	}
	var draft member.Draft
	for _, id := range cmd.Recipients {
		if x.Config.AllowsGroup(id) {
			if id == draft.Group {
				continue
			}
			if draft.Group != "" {
				return member.Outgoing{}, errors.New("跨群消息只支持一个目标")
			}
			draft.Group = id
			draft.Parts = append(draft.Parts, member.Part{Group: id})
			continue
		}
		if id == x.MemberID {
			return member.Outgoing{}, errors.New("cannot send to self")
		}
		addr := member.Address{ID: id}
		if !slices.Contains(draft.Recipients, addr) {
			draft.Recipients = append(draft.Recipients, addr)
			draft.Parts = append(draft.Parts, member.Part{Mention: addr})
		}
	}
	draft.Parts = append(draft.Parts, member.Part{Text: cmd.Text})
	blocks, names, err := draft.Resolve(d, nil, x.Config, nil)
	if err != nil {
		return member.Outgoing{}, err
	}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		ids = append(ids, d[name])
	}
	return member.Outgoing{
		Recipients: ids, NewTurn: true, Group: draft.Group,
		Message: messaging.Message{
			Sender: x.MemberID, Role: "assistant", Kind: "send", Agent: x.Agent,
			ExecutionID: x.ID, SourceID: cmd.Operation, Text: draft.Text(), Content: blocks, Depth: x.Depth,
		},
	}, nil
}
