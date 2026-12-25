package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loom/internal/runtime/harness"
)

func TestMCPOnResume(t *testing.T) {
	p, d := fixture(t, strings.Replace(fake, `"data":[`, `"data":[{"name":"docs","runtimeStatus":"connected","tools":{"read":{}}},`, 1))
	p.(*Provider).spec.MCP = map[string]harness.MCPService{"docs": {Command: filepath.Join(d, "codex"), Args: []string{`quoted "arg"`}, Tools: []string{"read", "write"}, AutoApprove: true}}
	c, err := p.Open(t.Context(), harness.OpenOptions{Cwd: d, ResumeID: "th", Tools: []string{"docs.read"}})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	log, _ := os.ReadFile(filepath.Join(d, "requests"))
	for _, want := range []string{`"method":"thread/resume"`, `"threadId":"th"`, `"mcp_servers.local.enabled":false`, `"enabled_tools":["read"]`, `"approval_mode":"approve"`, `quoted \"arg\"`} {
		if !strings.Contains(string(log), want) || strings.Contains(string(log), "write") {
			t.Fatal(string(log))
		}
	}
}
func TestRefuseAmbientMCP(t *testing.T) {
	p, d := fixture(t, strings.Replace(fake, "disabled", "connected", 1))
	c, err := p.Open(t.Context(), harness.OpenOptions{Cwd: d})
	if err == nil {
		c.Close()
		t.Fatal("inherited a local MCP server")
	}
}
