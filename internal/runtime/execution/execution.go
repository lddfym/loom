// Package execution owns a single Runtime interaction, independent of its
// connection, scheduling priority and native session.
package execution

import (
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"strings"
	"sync"

	"loom/internal/api/execution"
)

type Execution struct {
	Request protocol.ExecutionRequest
	phase   string
	cwd     string
	output  int
	inputs  []input
	// Worker serializes lifecycle changes. Only Take races with incoming appends.
	mu      sync.Mutex
	batch   int
	steer   bool
	updates chan protocol.Supplement
	sent    int
	closed  bool
}

type input struct {
	digest [32]byte
	text   string
	status protocol.Frame
}

func digest(f protocol.Frame) [32]byte {
	data, _ := json.Marshal(f)
	return sha256.Sum256(data)
}

func New(f protocol.Frame, t protocol.ExecutionRequest) *Execution {
	return &Execution{Request: t, phase: "preparing", updates: make(chan protocol.Supplement, 1),
		inputs: []input{{digest: digest(f), status: protocol.Status(t.ID, 0, "preparing")}}}
}

func (x *Execution) Reports() []protocol.Frame {
	reports := make([]protocol.Frame, len(x.inputs))
	for i, v := range x.inputs {
		reports[i] = v.status
	}
	return reports
}

func reject(id string, i int, code string) protocol.Frame {
	f := protocol.Status(id, i, "rejected")
	f.ErrorCode = code
	return f
}

func (x *Execution) Append(f protocol.Frame, text string) protocol.Frame {
	i := *f.Index
	sum := digest(f)
	x.mu.Lock()
	defer x.mu.Unlock()
	if i < len(x.inputs) {
		if x.inputs[i].digest != sum {
			return reject(f.ID, i, "input_conflict")
		}
		return x.inputs[i].status
	}
	if i != len(x.inputs) {
		return reject(f.ID, i, "input_gap")
	}
	s := protocol.Status(f.ID, i, x.phase)
	if x.closed || x.batch > 0 && !x.steer {
		s = reject(f.ID, i, "steer_unavailable")
	}
	x.inputs = append(x.inputs, input{digest: sum, text: text, status: s})
	if s.State != "rejected" {
		x.offer()
	}
	return s
}

// Take is called exactly once after opening the native session, immediately
// before Turn. Appends on either side of this boundary have disjoint paths.
func (x *Execution) Take(canSteer bool) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.batch = len(x.inputs)
	x.steer = canSteer
	var b strings.Builder
	b.WriteString(x.Request.Prompt)
	for _, v := range x.inputs[1:] {
		b.WriteByte('\n')
		b.WriteString(v.text)
	}
	return b.String()
}
func (x *Execution) Updates() <-chan protocol.Supplement { return x.updates }

// At most one native write can be unconfirmed. Even a fast producer cannot
// overtake an input whose disposition is uncertain.
func (x *Execution) offer() {
	if x.batch == 0 || x.closed || !x.steer || x.sent != 0 {
		return
	}
	for i := x.batch; i < len(x.inputs); i++ {
		if x.inputs[i].status.State == "running" {
			x.sent = i
			x.updates <- protocol.Supplement{ID: strconv.Itoa(i), Text: x.inputs[i].text}
			return
		}
	}
}

func (x *Execution) Phase(state string, canSteer bool) []protocol.Frame {
	x.phase = state
	x.cwd = x.Request.Cwd
	var reports []protocol.Frame
	for i := range x.inputs {
		s := &x.inputs[i].status
		if s.State == "queued" || s.State == "preparing" || s.State == "running" {
			if s.State == state && (i != 0 || s.Steer == canSteer) {
				continue
			}
			s.State = state
			if i == 0 {
				s.ResolvedCwd = x.cwd
				s.Steer = canSteer
			}
			reports = append(reports, *s)
		}
	}
	return reports
}

// The adapter confirms either the entire initial batch or one native append.
func (x *Execution) Delivery(id, state, reason string) []protocol.Frame {
	if id == "" {
		var reports []protocol.Frame
		for i := 0; i < x.batch; i++ {
			s := &x.inputs[i].status
			if s.State == "running" {
				s.State = "delivered"
				reports = append(reports, *s)
			}
		}
		return reports
	}
	i, err := strconv.Atoi(id)
	if err != nil || i == 0 || x.sent != i {
		return nil
	}
	x.sent = 0
	s := &x.inputs[i].status
	s.State = state
	s.Error = reason
	reports := []protocol.Frame{*s}
	if state == "delivered" {
		x.offer()
		return reports
	}
	x.closed = true
	for n := i + 1; n < len(x.inputs); n++ {
		x.inputs[n].status = reject(x.Request.ID, n, "previous_input_rejected")
		reports = append(reports, x.inputs[n].status)
	}
	return reports
}

func (x *Execution) Delta(text string) protocol.Frame {
	f := protocol.Message(x.Request.ID, "delta", x.output, text, nil)
	x.output++
	return f
}

// Receipt retains no prompts, read grants or native process handles.
type Receipt struct {
	Inputs []protocol.Frame
	End    protocol.Frame
	sums   [][32]byte
}

func (r Receipt) Replay(f protocol.Frame) []protocol.Frame {
	i := *f.Index
	if i >= len(r.Inputs) {
		return []protocol.Frame{reject(f.ID, i, "input_closed")}
	}
	if r.sums[i] != digest(f) {
		return []protocol.Frame{reject(f.ID, i, "input_conflict")}
	}
	return []protocol.Frame{r.Inputs[i], r.End}
}

func (x *Execution) Finish(result *protocol.Result, reason string, cancelled bool) (Receipt, []protocol.Frame) {
	r := Receipt{End: protocol.End(x.Request.ID, x.output, result, reason, cancelled)}
	r.End.ResolvedCwd = x.cwd
	// An unread update definitely did not reach the adapter.
	select {
	case <-x.updates:
		x.sent = 0
	default:
	}
	var changes []protocol.Frame
	for i, v := range x.inputs {
		r.sums = append(r.sums, v.digest)
		s := v.status
		switch s.State {
		case "preparing", "queued", "running":
			s.State = "rejected"
			if i < x.batch || i == x.sent && i != 0 {
				s.State = "unknown"
			}
			changes = append(changes, s)
		}
		r.Inputs = append(r.Inputs, s)
	}
	return r, changes
}
