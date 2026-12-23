package harness

// Spec is a configured CLI adapter instance.
type Spec struct {
	Cwd            string                `json:"cwd,omitempty"`
	MCP            map[string]MCPService `json:"mcp,omitempty"`
	Name           string                `json:"-"`
	Type           string                `json:"type"`
	Command        string                `json:"command"`
	Args           []string              `json:"args,omitempty"`
	ExtraArgs      []string              `json:"extra_args,omitempty"`
	DefaultModel   string                `json:"default_model,omitempty"`
	Models         []string              `json:"models,omitempty"`
	PermissionMode string                `json:"permission_mode,omitempty"`
	Env            []string              `json:"env,omitempty"`
}

// MCPService is private to an execution machine. Tools is its export limit.
type MCPService struct {
	AutoApprove bool     `json:"auto_approve,omitempty"`
	URL         string   `json:"url,omitempty"`
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	Tools       []string `json:"tools"`
}
