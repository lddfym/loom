package claude

import (
	"encoding/json"
	"fmt"
	"slices"

	"loom/internal/runtime/harness"
)

// Strict mode selects servers. PreToolUse independently checks each tool,
// including calls made by Claude's own subagents.
// The returned map records membership separately from automatic approval.
func mcpConfig(services map[string]harness.MCPService) (string, map[string]bool) {
	servers := map[string]any{}
	allowed := map[string]bool{}
	for name, s := range services {
		if s.URL != "" {
			remote := map[string]any{"type": "http", "url": s.URL}
			if name == "loom" && slices.Contains(s.Tools, "send_message") {
				remote["headers"] = map[string]string{"Authorization": "Bearer ${LOOM_MEMBER_GRANT}"}
			}
			servers[name] = remote
		} else {
			servers[name] = map[string]any{"type": "stdio", "command": s.Command, "args": append([]string{}, s.Args...)}
		}
		for _, tool := range s.Tools {
			allowed["mcp__"+name+"__"+tool] = s.AutoApprove
		}
	}
	raw, _ := json.Marshal(map[string]any{"mcpServers": servers})
	return string(raw), allowed
}

func (c *Conversation) checkMCP(ev event) error {
	for name := range c.allowed {
		if !slices.Contains(ev.Tools, name) {
			return fmt.Errorf("%s: required MCP tool %s missing from Claude initialization", c.spec.Name, name)
		}
	}
	return nil
}
