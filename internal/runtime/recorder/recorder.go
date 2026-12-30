// Package recorder numbers observations for exactly one Harness turn.
package recorder

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"loom/internal/api/execution"
	api "loom/internal/api/storage"
)

type Writer interface{ TryAppend(api.Batch) bool }
type Recorder struct {
	mu          sync.Mutex
	stream      string
	first, next json.RawMessage
	seq         uint64
	writer      Writer
	batch       api.Batch
	closed      bool
}

func New(w Writer, id string, m *protocol.RecordMeta) *Recorder {
	if w == nil || m == nil || id == "" {
		return nil
	}
	created, err := time.Parse(time.RFC3339Nano, m.Created)
	if err != nil {
		return nil
	}
	return &Recorder{stream: id, writer: w, first: m.First, next: m.Next, batch: api.Batch{Group: m.Group, Created: created}}
}
func (r *Recorder) Input(text, system string) {
	if r == nil {
		return
	}
	data := map[string]string{"format": "adapter", "text": text}
	if system != "" {
		data["system"] = system
	}
	r.observe("input", data, false)
}

func (r *Recorder) Output(raw json.RawMessage) {
	if r == nil {
		return
	}
	r.observe("output", map[string]any{"format": "native", "event": raw}, false)
}
func (r *Recorder) Finish(result *protocol.Result, task protocol.ExecutionRequest, err error) {
	if r == nil {
		return
	}
	model, effort := task.Model, task.Effort
	data := map[string]any{"format": "adapter", "harness": task.Harness, "outcome": "completed", "cwd": task.Cwd}
	if result != nil {
		data["text"] = result.Text
		if result.NativeID != "" {
			data["native_id"] = result.NativeID
		}
		if result.UsageReported {
			data["usage"] = result.Usage
		}
		if len(result.Artifacts) > 0 {
			data["artifacts"] = result.Artifacts
		}
		if result.Model != "" {
			model = result.Model
		}
		if result.IsError {
			data["outcome"] = "failed"
		}
	}
	if model != "" {
		data["model"] = model
	}
	if effort != "" {
		data["effort"] = effort
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		data["outcome"] = "cancelled"
	} else if err != nil {
		data["outcome"] = "failed"
	}
	r.observe("output", data, true)
}
func (r *Recorder) observe(direction string, value any, end bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.seq == ^uint64(0) {
		return
	}
	data := filtered(value)
	r.seq++
	meta := r.next
	if r.seq == 1 {
		meta = r.first
	}
	id := api.RecordID{StreamID: r.stream, Seq: r.seq}
	b := r.batch
	b.Records = []api.Record{{ID: id, ObservedAt: time.Now().UTC(), Direction: direction, Meta: meta, Data: data}}
	if end {
		b.Last = []api.RecordID{id}
	}
	r.closed = !r.writer.TryAppend(b) || end
}
