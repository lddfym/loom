package codex

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"loom/internal/harness"
)

func TestMCPArgsOnResume(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(harness.Spec{Command: exe, MCP: map[string]harness.MCPService{
		"docs": {AutoApprove: true, Command: exe, Args: []string{"quoted \"arg\""}, Tools: []string{"read", "write"}},
		"lab":  {URL: "https://example.org/mcp", Tools: []string{"build"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tools := range [][]string{nil, {"docs.read"}, {"lab.build"}} {
		conv, err := p.Open(context.Background(), harness.OpenOptions{Tools: tools})
		if err != nil {
			t.Fatal(err)
		}
		args := conv.(*Conversation).buildArgs("", "thread", "prompt")
		conv.Close()
		if !slices.Contains(args, "--ignore-user-config") || !slices.Equal(args[len(args)-3:], []string{"resume", "thread", "prompt"}) {
			t.Fatal(args)
		}
		all := strings.Join(args, " ")
		if strings.Contains(all, "write") || strings.Contains(all, "mcp_servers.docs.") != slices.Contains(tools, "docs.read") || strings.Contains(all, "mcp_servers.lab.") != slices.Contains(tools, "lab.build") {
			t.Fatal(args)
		}
		if slices.Contains(tools, "docs.read") && (!slices.Contains(args, `mcp_servers.docs.enabled_tools=["read"]`) || !slices.Contains(args, `mcp_servers.docs.args=["quoted \"arg\""]`) || !slices.Contains(args, "mcp_servers.docs.required=true") || !slices.Contains(args, `mcp_servers.docs.tools.read.approval_mode="approve"`)) {
			t.Fatal(args)
		}
	}
}
