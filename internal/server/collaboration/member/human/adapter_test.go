package human

import (
	"loom/internal/server/collaboration/member"
	"testing"
)

func TestPickedNameCannotBeReassigned(t *testing.T) {
	d := Draft{Text: "@review check", Mentions: map[string]string{"review": "first"}}
	parsed := d.Parse()
	if _, err := d.Compose(parsed, "", member.Directory{"review": "second"}, nil); err == nil {
		t.Fatal("delivered to the replacement")
	}
	out, err := d.Compose(parsed, "", member.Directory{"review": "first"}, nil)
	if err != nil || len(out.Recipients) != 1 || out.Recipients[0] != "first" {
		t.Fatal(out, err)
	}
}
