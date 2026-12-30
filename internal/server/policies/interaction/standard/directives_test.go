package standard

import "testing"

func TestAdministrativeTokens(t *testing.T) {
	out := decode("@invite reviewer review\n@spawn reviewer second check\n```\n@invite ignored task\n```")
	if len(out.Invitations) != 2 || out.Invitations[1].Name != "second" {
		t.Fatal(out)
	}
}
func TestCutAddress(t *testing.T) {
	cases := []struct {
		in   string
		name string
		msg  string
		ok   bool
	}{
		{"reviewer: look", "reviewer", "look", true},
		{"reviewer look here", "reviewer", "look here", true},
		{"reviewer:", "reviewer", "", false},
		{"reviewer", "", "", false},
		{"bad!: hi", "bad!", "hi", false}, {"main inspect: module", "main", "inspect: module", true},
	}
	for _, c := range cases {
		name, msg, ok := cutAddress(c.in)
		if name != c.name || msg != c.msg || ok != c.ok {
			t.Errorf("cutAddress(%q) = (%q,%q,%v), want (%q,%q,%v)",
				c.in, name, msg, ok, c.name, c.msg, c.ok)
		}
	}
}
