package execution

import (
	"loom/internal/api/execution"
	"testing"
)

func TestPreviewNeverBecomesReply(t *testing.T) {
	for _, f := range []protocol.Frame{
		protocol.End("r", 1, &protocol.Result{}, "", false),
		protocol.End("r", 1, nil, "failed", false),
		protocol.End("r", 1, nil, "", true),
	} {
		x := Execution{Partial: "draft"}
		if _, text := x.Recover(f); text != "" || x.Partial != "" {
			t.Fatal(x, text)
		}
	}
}
