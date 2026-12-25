package codex

import "testing"

func TestCapabilities(t *testing.T) {
	c := (&Provider{}).Capabilities()
	if !c.Steer || !c.SoftInterrupt || !c.LiveModelSwitch || !c.NativeResume || !c.Persistent || !c.Streaming {
		t.Fatal(c)
	}
}
