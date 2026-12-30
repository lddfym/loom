package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"loom/internal/runtime/harness"
)

// App Server merges project and user settings. Disable ambient services at
// thread creation and never merge a local definition with a Loom grant.
func (p *rpc) threadConfig(ctx context.Context, cwd string, services map[string]harness.MCPService) (object, error) {
	var current struct {
		Config *struct {
			Servers map[string]json.RawMessage `json:"mcp_servers"`
		}
	}
	if err := p.call(ctx, "config/read", object{"cwd": cwd}, &current, nil); err != nil {
		return nil, err
	}
	if current.Config == nil {
		return nil, fmt.Errorf("codex returned no effective config")
	}
	cfg := object{}
	for name := range current.Config.Servers {
		if _, ok := services[name]; ok || !harness.ValidService(name) {
			return nil, fmt.Errorf("cannot isolate Codex MCP server %q, use a separate CODEX_HOME", name)
		}
		cfg["mcp_servers."+name+".enabled"] = false
	}
	for name, s := range services {
		service := object{"enabled_tools": s.Tools, "required": true}
		if s.URL != "" {
			service["url"] = s.URL
			if name == "loom" && slices.Contains(s.Tools, "send_message") {
				service["bearer_token_env_var"] = "LOOM_MEMBER_GRANT"
			}
		} else {
			service["command"] = s.Command
			if len(s.Args) > 0 {
				service["args"] = s.Args
			}
			if slices.Contains(s.Tools, "publish_file") {
				service["env_vars"] = []string{"LOOM_STORAGE_URL", "LOOM_UPLOAD_GRANT"}
			}
		}
		if s.AutoApprove {
			approved := object{}
			for _, tool := range s.Tools {
				approved[tool] = object{"approval_mode": "approve"}
			}
			service["tools"] = approved
		}
		cfg["mcp_servers."+name] = service
	}
	return cfg, nil
}

func (p *rpc) verifyMCP(ctx context.Context, thread string, services map[string]harness.MCPService) error {
	params := object{"threadId": thread}
	seen := map[string]bool{}
	for {
		var page struct {
			Data []struct {
				Name, RuntimeStatus string
				Tools               map[string]json.RawMessage
			}
			NextCursor string
		}
		if err := p.call(ctx, "mcpServerStatus/list", params, &page, nil); err != nil {
			return err
		}
		for _, s := range page.Data {
			if s.RuntimeStatus == "disabled" {
				continue
			}
			grant, ok := services[s.Name]
			if !ok {
				return fmt.Errorf("unexpected Codex MCP server %q", s.Name)
			}
			for _, name := range grant.Tools {
				if _, ok := s.Tools[name]; !ok {
					return fmt.Errorf("Codex MCP tool unavailable: %s.%s", s.Name, name)
				}
			}
			seen[s.Name] = true
			for tool := range s.Tools {
				if !slices.Contains(grant.Tools, tool) {
					return fmt.Errorf("unexpected Codex MCP tool %s.%s", s.Name, tool)
				}
			}
		}
		if page.NextCursor == "" {
			for name := range services {
				if !seen[name] {
					return fmt.Errorf("Codex MCP service unavailable: %s", name)
				}
			}
			return nil
		}
		params["cursor"] = page.NextCursor
	}
}
