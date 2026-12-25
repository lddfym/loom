package claude

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"loom/internal/runtime/harness"
)

// Mirror the stream protocol, including a subagent trying to use another
// operation of the same server. Explicit bypass mode must not bypass MCP grants.
func TestMCPPreToolUse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
set -eu
case "$*" in *--strict-mcp-config*--mcp-config*docs*) ;; *) exit 1;; esac
read -r frame
echo '{"type":"control_response","response":{"subtype":"success","request_id":"loom-init"}}'
read -r frame
echo '{"type":"system","subtype":"init","tools":["mcp__docs__read","mcp__docs__write"]}'
echo '{"type":"control_request","request_id":"call","parent_tool_use_id":"child","request":{"subtype":"hook_callback","callback_id":"loom-steer-PreToolUse","input":{"hook_event_name":"PreToolUse","tool_name":"mcp__docs__write","agent_id":"child"}}}'
read -r decision
case "$decision" in *'"permissionDecision":"deny"'*) answer=denied;; *) answer=allowed;; esac
printf '{"type":"result","result":"%s"}\n' "$answer"
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := New(harness.Spec{Name: "lab", Command: bin, PermissionMode: "bypassPermissions", MCP: map[string]harness.MCPService{"docs": {URL: "https://example.org/mcp", Tools: []string{"read", "write", "missing"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for tool, want := range map[string]string{"read": "denied", "write": "allowed", "missing": "missing"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := p.Open(ctx, harness.OpenOptions{Tools: []string{"docs." + tool}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			res, err := c.Turn(ctx, harness.TurnRequest{Prompt: "go"})
			if want == "missing" {
				if err == nil || !strings.Contains(err.Error(), "mcp__docs__missing") {
					t.Fatal(err)
				}
			} else if err != nil || res.Text != want {
				t.Fatal(res, err)
			}
		})
	}
}

func TestNoMCPConfig(t *testing.T) {
	raw, allowed := mcpConfig(nil)
	if raw != `{"mcpServers":{}}` || len(allowed) != 0 {
		t.Fatal(raw, allowed)
	}
}
