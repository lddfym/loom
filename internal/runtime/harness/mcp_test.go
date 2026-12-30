package harness

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"loom/internal/api/execution"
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

func TestPublisherRequiresGrantAndKnownCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "loom-storage"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	o := OpenOptions{Publisher: &protocol.Publisher{Name: "delivery", Command: "loom-storage", Argument: "--publish-mcp"}}
	if _, err := o.Services(Spec{}); err == nil {
		t.Fatal("ungranted")
	}
	o.Tools = []string{"delivery.publish_file"}
	v, err := o.Services(Spec{})
	if err != nil || len(v) != 1 {
		t.Fatal(v, err)
	}
	o.Publisher.Argument = "--other"
	if _, err := o.Services(Spec{}); err == nil {
		t.Fatal("unexpected flag")
	}
}

func TestMemberGrantScope(t *testing.T) {
	const grant = "only-for-one-turn"
	spec := Spec{Command: "cli", MCP: map[string]MCPService{"loom": {URL: "http://127.0.0.1:7331/mcp", Tools: []string{"send_message"}}}}
	opts := OpenOptions{Tools: []string{"loom.send_message"}}
	if _, err := opts.Services(spec); err == nil {
		t.Fatal("missing grant")
	}
	opts.MemberGrant = grant
	if _, err := opts.Services(spec); err != nil {
		t.Fatal(err)
	}
	cmd := Command(spec, opts, nil)
	if slices.Contains(cmd.Args, grant) || !slices.Contains(cmd.Env, "LOOM_MEMBER_GRANT="+grant) {
		t.Fatal("grant must be passed via environment")
	}
	task := protocol.ExecutionRequest{}
	task.MemberGrant = grant
	if (&Resource{binding: task}).Matches(task) || (&Resource{}).Matches(task) {
		t.Fatal("reuse of a credentialed process")
	}
	spec.MCP["loom"] = MCPService{Command: os.Args[0], Tools: []string{"send_message"}}
	if _, err := opts.Services(spec); err == nil {
		t.Fatal("accepted a local process instead of HTTP")
	}
	opts.Tools = nil
	if _, err := opts.Services(spec); err == nil {
		t.Fatal("unexpected grant")
	}
}
