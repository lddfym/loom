package execution

import (
	"time"

	"loom/internal/api/execution"
)

func (x *Execution) Recover(f protocol.Frame) (kind, text string) {
	t := time.Now().UTC()
	x.FinishedAt = &t
	if f.ResolvedCwd != "" {
		x.ResolvedCwd = f.ResolvedCwd
	}
	res, err := f.Outcome()
	x.Input = nil
	x.Partial = ""
	x.Error = ""
	if err != nil {
		x.Error = err.Error()
		if f.State == "cancelled" {
			x.State = "cancelled"
			return "interrupted", ""
		}
		x.State = "failed"
		return "error", ""
	}
	x.Outputs = res.Artifacts
	x.State = "completed"
	return "reply", res.Text
}
