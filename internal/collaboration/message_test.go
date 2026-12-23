package collaboration

import (
	"reflect"
	"testing"
)

func TestParseDelegations(t *testing.T) {
	text := `plan:
@reviewer: check the lock ordering
@tester run the race tests
@nobody: ignored
@main: self target ignored
` + "```\n@reviewer: inside a fence\n```\n"
	got := parseDelegations(text, []string{"main", "reviewer", "tester"}, "main")
	want := []Delegation{
		{To: "reviewer", Text: "check the lock ordering"},
		{To: "tester", Text: "run the race tests"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseDelegationsDedupes(t *testing.T) {
	text := "@reviewer: one\n@reviewer: one\n@reviewer: two"
	got := parseDelegations(text, []string{"main", "reviewer"}, "main")
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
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
