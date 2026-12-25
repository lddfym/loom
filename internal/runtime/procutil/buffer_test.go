package procutil

import (
	"strings"
	"testing"
)

func TestBoundedStderr(t *testing.T) {
	var b LockedBuffer
	for _, s := range []string{strings.Repeat("a", 32000), strings.Repeat("b", 9000), "final"} {
		if n, err := b.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatal(err, n)
		}
	}
	if len(b.String()) > 16<<10 || !strings.HasSuffix(b.Tail(10), "final") {
		t.Fatal("stderr tail")
	}
}
