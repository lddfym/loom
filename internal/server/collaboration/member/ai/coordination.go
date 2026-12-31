package ai

import (
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai/execution"
)

// Coordination may propose local recipients only for an unaddressed
// public answer. It has no access to the transaction or the delivery queue.
type Coordination interface {
	ID() string
	Description() string
	Recipients(Statement) []string
}

type Statement struct{ Author, Owner, Text string }

func (f *Final) Coordinate(policy Coordination, x *execution.Execution) {
	if policy == nil || f.Invalid != nil || x.Origin != "" || f.Group != "" || f.Recipients != nil || f.Selection != nil || len(f.Invitations) > 0 {
		return
	}
	text := f.Text()
	if text == "" {
		return
	}
	for _, id := range policy.Recipients(Statement{Author: x.MemberID, Owner: x.Config.OwnerID, Text: text}) {
		f.Recipients = append(f.Recipients, member.Address{ID: id})
	}
}
