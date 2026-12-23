package harness

import (
	"os"
	"slices"
	"testing"
)

func TestResolveMCP(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{Name: "lab", MCP: map[string]MCPService{
		"docs":   {URL: "https://example.org/mcp", Tools: []string{"read", "write"}},
		"local":  {Command: exe, Args: []string{"test"}, Tools: []string{"query"}},
		"bad":    {URL: "http://example.org/mcp", Tools: []string{"read"}},
		"broken": {Command: "missing-binary-loom-test", Tools: []string{"read"}},
	}}
	for _, key := range []string{"bad.read", "broken.read", "docs.delete", "docs.read.extra", "docs.", "other.read", "docs.read\x00write"} {
		if _, err := ResolveMCP(spec, []string{"docs.read", key}); err == nil {
			t.Fatal(key)
		}
	}
	for _, grants := range [][]string{nil, {"docs.read"}, {"docs.write", "docs.read", "local.query"}} {
		t.Run("isolated", func(t *testing.T) {
			t.Parallel()
			selected, err := ResolveMCP(spec, grants)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for name, service := range selected {
				for _, tool := range service.Tools {
					got = append(got, name+"."+tool)
				}
			}
			slices.Sort(got)
			slices.Sort(grants)
			if !slices.Equal(got, grants) {
				t.Fatal(got)
			}
		})
	}
}
