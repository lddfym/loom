package ai

import (
	"time"

	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
)

type Action uint8

const (
	Wait Action = iota
	Prepare
	Append
)

// Next is the per-member scheduling decision. Capacity and the final
// recheck of the same delivery remain with the admission transaction.
func (a Binding) Next(at time.Time, paused bool, current *execution.Execution, canSteer bool, head *messaging.Delivery, msg *messaging.Message, hint InputHint) Action {
	if paused || a.IsOffline(at) || head == nil || head.MemberID != a.ID || head.State != "pending" {
		return Wait
	}
	if current == nil {
		return Prepare
	}
	if canSteer && CanAppend(*current, a.Epoch, head, msg, hint) {
		return Append
	}
	return Wait
}

// FirstInput takes a prefix of one member's pending deliveries. An independent
// delivery starts a turn and can still receive subsequent continuations.
func FirstInput(queue []*messaging.Delivery, history *messaging.Ledger, hints map[string]InputHint, synchronous func(string) bool) []string {
	var ids []string
	for i, d := range queue {
		if i > 0 && (d.Origin != queue[0].Origin || d.NewTurn || d.MemberID != queue[0].MemberID) {
			break
		}
		m := history.Message(d.MessageID)
		if m == nil {
			break
		}
		separate := hints[m.ID].Selection != nil || synchronous(m.RequestID)
		if i > 0 && (separate || len(m.Artifacts()) > 0) {
			break
		}
		ids = append(ids, m.ID)
		if separate {
			break
		}
	}
	return ids
}

// CanAppend checks local ordering and binding. The caller also checks the
// live runtime's steering support and the current permissions.
func CanAppend(x execution.Execution, epoch int, d *messaging.Delivery, m *messaging.Message, h InputHint) bool {
	if m == nil || d.Origin != "" || x.Origin != "" || x.MemberID != d.MemberID || d.NewTurn || x.StopRequested || x.Epoch != epoch || len(m.Artifacts()) > 0 || x.Selection != nil || h.Selection != nil || len(x.Inputs) == 0 {
		return false
	}
	return x.AppendIndex == 0 || x.Inputs[len(x.Inputs)-1].State == "delivered"
}
