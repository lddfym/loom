package harness

import (
	"fmt"
	"maps"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

var serviceName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Claude separates the server and tool with "__". Keep the mapping unique.
func ValidService(name string) bool {
	return serviceName.MatchString(name) && !strings.Contains(name, "__") && !strings.HasSuffix(name, "_")
}

func ValidTool(name string) bool { return toolName.MatchString(name) }

// All remote requests go through the same grant resolver. Never accept
// arbitrary commands or arguments from a remote execution request.
func (o OpenOptions) Services(spec Spec) (map[string]MCPService, error) {
	if p := o.Publisher; p != nil {
		if p.Name != "delivery" || p.Command != "loom-storage" || p.Argument != "--publish-mcp" || !slices.Contains(o.Tools, p.Name+".publish_file") {
			return nil, fmt.Errorf("unapproved publishing service")
		}
		path, err := exec.LookPath(p.Command)
		if err != nil {
			return nil, err
		}
		spec.MCP = maps.Clone(spec.MCP)
		if spec.MCP == nil {
			spec.MCP = map[string]MCPService{}
		}
		spec.MCP[p.Name] = MCPService{Command: path, Args: []string{p.Argument}, Tools: []string{"publish_file"}}
	}
	services, err := ResolveMCP(spec, o.Tools)
	if err != nil {
		return nil, err
	}
	svc := services["loom"]
	if slices.Contains(o.Tools, "loom.send_message") {
		if o.MemberGrant == "" || svc.URL == "" || len(svc.Tools) != 1 {
			return nil, fmt.Errorf("loom.send_message requires a dedicated HTTP service and an active grant")
		}
	} else if o.MemberGrant != "" {
		return nil, fmt.Errorf("unexpected member grant")
	}
	return services, nil
}

// ResolveMCP builds a fresh tool list even when sharing a service.
func ResolveMCP(spec Spec, grants []string) (map[string]MCPService, error) {
	selected := map[string]MCPService{}
	for _, key := range grants {
		name, tool, _ := strings.Cut(key, ".")
		local, ok := spec.MCP[name]
		if !ok || !ValidService(name) || !ValidTool(tool) || !slices.Contains(local.Tools, tool) {
			return nil, fmt.Errorf("%s: MCP tool %q unavailable in local providers.json", spec.Name, key)
		}
		current, found := selected[name]
		if !found {
			if err := validateService(local); err != nil {
				return nil, fmt.Errorf("%s: MCP %s: %w", spec.Name, name, err)
			}
			current = local
			current.Tools = nil
		}
		if !slices.Contains(current.Tools, tool) {
			current.Tools = append(current.Tools, tool)
		}
		selected[name] = current
	}
	return selected, nil
}

func validateService(s MCPService) error {
	if s.Command != "" && s.URL == "" {
		_, err := exec.LookPath(s.Command)
		return err
	}
	u, err := url.Parse(s.URL)
	if s.Command != "" || len(s.Args) != 0 || err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!(u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return fmt.Errorf("expected a local command or HTTPS URL (HTTP only on loopback)")
	}
	return nil
}

// ToolNames reports the configured inventory without disclosing endpoints,
// arguments or credentials. Actual availability is checked at execution.
func ToolNames(spec Spec) []string {
	var out []string
	for service, s := range spec.MCP {
		for _, tool := range s.Tools {
			if ValidService(service) && ValidTool(tool) {
				out = append(out, service+"."+tool)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
