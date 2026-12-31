package sender

import (
	"loom/internal/server/collaboration/member/ai"
	"slices"
	"testing"
)

func TestSelectRecentBySender(t *testing.T) {
	history := []ai.Candidate{{ID: "1", Author: "a"}, {ID: "2", Author: "b"}, {ID: "3", Author: "a"}, {ID: "4", Author: "c"}}
	out := Policy{}.Select([]ai.Candidate{{Author: "a"}, {Author: "b"}}, history, 2)
	if !slices.Equal(out, []string{"3", "2"}) {
		t.Fatal(out)
	}
}
