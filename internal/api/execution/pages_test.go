package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRecoveryPages(t *testing.T) {
	for _, count := range []int{0, 17} {
		reports := make([]Frame, count)
		body := strings.Repeat("a", 1<<20)
		for i := range reports {
			reports[i] = Message("x", "output", i, body, nil)
		}
		pages, items := 0, 0
		err := sendPages("r", "boot", reports, 16<<20, func(f Frame) error {
			b, err := json.Marshal(f)
			if err != nil {
				return err
			}
			if len(b)+1 >= 16<<20 || f.Page == nil || *f.Page != pages {
				t.Fatal("invalid size or order")
			}
			pages++
			for _, r := range f.Reports {
				if *r.Index != items {
					t.Fatal("out of order")
				}
				items++
			}
			if f.Last != (items == count) {
				t.Fatal("premature end")
			}
			return nil
		})
		if err != nil || items != count || pages != 1+count/16 {
			t.Fatalf("pages=%d items=%d err=%v", pages, items, err)
		}
	}
	if sendPages("r", "boot", []Frame{Message("x", "output", 0, strings.Repeat("z", 1024), nil)}, 256, func(Frame) error { return nil }) == nil {
		t.Fatal("oversized report accepted")
	}
}
