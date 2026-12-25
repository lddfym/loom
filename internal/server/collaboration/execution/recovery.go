package execution

import (
	"time"

	"loom/internal/api/execution"
)

func (x *Execution) Recover(f protocol.Frame) (kind, text string) {
	t := time.Now().UTC()
	x.FinishedAt = &t
	if f.Result != nil {
		x.Outputs = f.Result.Artifacts
	}
	x.Error = f.Error
	kind = "reply"
	switch {
	case f.Cancelled:
		x.State = "cancelled"
		kind = "interrupted"
	case f.Error != "" || f.Result == nil || f.Result.IsError:
		x.State = "failed"
		kind = "error"
	default:
		x.State = "completed"
	}
	text = x.Partial
	if f.Result != nil && f.Result.Text != "" {
		text = f.Result.Text
	}
	x.Partial = ""
	return kind, text
}
