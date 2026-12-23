package codex

import (
	"encoding/json"
	"slices"

	"loom/internal/harness"
)

// JSON strings and string arrays are also TOML values. Keep user-controlled
// arguments inside quoted values, never inside dotted config keys.
func mcpArgs(services map[string]harness.MCPService) []string {
	// Codex merges mcp_servers tables. An empty override alone still inherits
	// servers from the user's config.toml, even on a new thread.
	args := []string{"--ignore-user-config"}
	var names []string
	for k := range services {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		s := services[name]
		set := func(k string, v any) {
			raw, _ := json.Marshal(v)
			args = append(args, "-c", "mcp_servers."+name+"."+k+"="+string(raw))
		}
		if s.URL != "" {
			set("url", s.URL)
		} else {
			set("command", s.Command)
			if len(s.Args) > 0 {
				set("args", s.Args)
			}
		}
		set("enabled_tools", s.Tools)
		set("required", true)
		if s.AutoApprove {
			for _, tool := range s.Tools {
				set("tools."+tool+".approval_mode", "approve")
			}
		}
	}
	return args
}
