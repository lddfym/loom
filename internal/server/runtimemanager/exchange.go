package runtimemanager

import (
	"cmp"
	"fmt"

	"loom/internal/api/execution"
)

// An exchange lives on one connection. It maps local append identities to
// wire positions and keeps the optional preview independent of the answer.
type exchange struct {
	stream    protocol.Stream
	inputs    []protocol.Supplement
	positions map[string]int
	settled   map[int]bool
	nextDelta int
	frozen    bool
}

func newExchange(stream protocol.Stream) *exchange {
	return &exchange{stream: stream, inputs: []protocol.Supplement{{}}, positions: map[string]int{}, settled: map[int]bool{}}
}

func (x *exchange) append(id string, m protocol.Supplement) (protocol.Frame, error) {
	i, exists := x.positions[m.ID]
	if !exists {
		i = len(x.inputs)
		if m.Index != 0 && m.Index != i {
			return protocol.Frame{}, fmt.Errorf("%w: unexpected append index", protocol.ErrUnknown)
		}
		x.positions[m.ID] = i
		x.inputs = append(x.inputs, m)
	} else if x.inputs[i] != m {
		return protocol.Frame{}, fmt.Errorf("%w: conflicting append", protocol.ErrUnknown)
	}
	return protocol.Message(id, "input", i, m.Text, nil), nil
}

func (x *exchange) preview(f protocol.Frame) {
	if x.frozen || f.Index == nil || *f.Index < x.nextDelta {
		return
	}
	text, files, err := f.Body()
	if *f.Index != x.nextDelta || err != nil || len(files) > 0 {
		x.frozen = true
		return
	}
	x.nextDelta++
	if x.stream.OnText != nil {
		x.stream.OnText(text)
	}
}

func (x *exchange) status(f protocol.Frame) error {
	i := *f.Index
	if i < 0 || i >= len(x.inputs) || x.settled[i] {
		return nil
	}
	stream := x.stream
	switch f.State {
	case "preparing", "queued", "running":
		if i == 0 && stream.OnState != nil {
			stream.OnState(f.State, f.Steer)
		}
		return nil
	case "delivered", "rejected", "unknown":
		x.settled[i] = true
	default:
		return nil
	}
	if i == 0 {
		if f.State == "rejected" && (f.ErrorCode != "" || f.Error != "") {
			return fmt.Errorf("runtime rejected input: %s", cmp.Or(f.Error, f.ErrorCode))
		}
		if f.State == "delivered" && stream.OnStarted != nil {
			if err := stream.OnStarted(); err != nil {
				return fmt.Errorf("%w: %w", protocol.ErrUnknown, err)
			}
		}
		return nil
	}
	m := x.inputs[i]
	switch f.State {
	case "delivered":
		if stream.OnDelivered != nil {
			stream.OnDelivered(m)
		}
	case "rejected":
		if f.ErrorCode == "input_conflict" || f.ErrorCode == "input_gap" {
			if stream.OnUnknown != nil {
				stream.OnUnknown(m.ID)
			}
			return nil
		}
		if stream.OnRejected != nil {
			stream.OnRejected(m.ID, cmp.Or(f.Error, f.ErrorCode, "input_closed"))
		}
	case "unknown":
		if stream.OnUnknown != nil {
			stream.OnUnknown(m.ID)
		}
	}
	return nil
}

// Accepted input dispositions precede the terminal frame on the same socket.
// A later append may have crossed the reply without reaching this execution.
func (x *exchange) closeInputs() {
	for i := 1; i < len(x.inputs); i++ {
		if !x.settled[i] && x.stream.OnUnknown != nil {
			x.stream.OnUnknown(x.inputs[i].ID)
		}
	}
}
