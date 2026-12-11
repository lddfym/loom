// Package config loads Loom's three small configuration files:
//
//	<home>/config.json      defaults: provider, agent, workflow, timeout, A2A
//	<home>/providers.json   CLI adapter instances and their models
//	<home>/agents.json      named participants and their personas
//
// Everything has a working default, and environment variables can override
// the most important knobs, so a fresh checkout runs with just `loom chat`.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"loom/internal/domain"
)

// A2AConfig bounds agent-to-agent delegation.
type A2AConfig struct {
	Enabled  bool `json:"enabled"`
	MaxDepth int  `json:"max_depth"`
	MaxTurns int  `json:"max_turns"`
}

// Config is the resolved runtime configuration.
type Config struct {
	Home  string
	Paths Paths

	DefaultProvider string
	DefaultAgent    string
	DefaultWorkflow string
	DefaultModel    string
	PermissionMode  string
	SystemPrompt    string

	TurnTimeout  time.Duration
	MaxFollowups int
	A2A          A2AConfig

	Agents    []domain.AgentSpec
	Providers map[string]domain.ProviderSpec
}

// Paths are the fixed locations under a Loom home.
type Paths struct {
	ConfigFile    string
	ProvidersFile string
	AgentsFile    string
	Sessions      string
	Workspaces    string
	Workflows     string
}

// PathsFor derives the layout from a home directory.
func PathsFor(home string) Paths {
	return Paths{
		ConfigFile:    filepath.Join(home, "config.json"),
		ProvidersFile: filepath.Join(home, "providers.json"),
		AgentsFile:    filepath.Join(home, "agents.json"),
		Sessions:      filepath.Join(home, "sessions"),
		Workspaces:    filepath.Join(home, "workspaces"),
		Workflows:     filepath.Join(home, "workflows"),
	}
}

// HomeFromEnv resolves the Loom home, defaulting to ./.loom.
func HomeFromEnv() string {
	home := os.Getenv("LOOM_HOME")
	if home == "" {
		home = ".loom"
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	return home
}

// Load reads config from home, filling defaults and applying env overrides.
// Missing files are not an error: the built-in defaults are complete.
func Load(home string) (*Config, error) {
	if home == "" {
		home = HomeFromEnv()
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	cfg := defaults(home)

	var fc fileConfig
	if err := readOptional(cfg.Paths.ConfigFile, &fc); err != nil {
		return nil, err
	}
	if fc.DefaultProvider != "" {
		cfg.DefaultProvider = fc.DefaultProvider
	}
	if fc.DefaultAgent != "" {
		cfg.DefaultAgent = fc.DefaultAgent
	}
	if fc.DefaultWorkflow != "" {
		cfg.DefaultWorkflow = fc.DefaultWorkflow
	}
	if fc.DefaultModel != "" {
		cfg.DefaultModel = fc.DefaultModel
	}
	if fc.PermissionMode != "" {
		cfg.PermissionMode = fc.PermissionMode
	}
	if fc.SystemPrompt != "" {
		cfg.SystemPrompt = fc.SystemPrompt
	}
	if fc.TurnTimeoutSeconds > 0 {
		cfg.TurnTimeout = time.Duration(fc.TurnTimeoutSeconds) * time.Second
	}
	if fc.MaxFollowups > 0 {
		cfg.MaxFollowups = fc.MaxFollowups
	}
	if fc.A2A != nil {
		cfg.A2A = *fc.A2A
	}

	var pf providersFile
	if err := readOptional(cfg.Paths.ProvidersFile, &pf); err != nil {
		return nil, err
	}
	if len(pf.Providers) > 0 {
		cfg.Providers = map[string]domain.ProviderSpec{}
		for name, spec := range pf.Providers {
			spec.Name = name
			if spec.Type == "" {
				spec.Type = name
			}
			cfg.Providers[name] = spec
		}
		if pf.Default != "" {
			cfg.DefaultProvider = pf.Default
		}
	}

	var af agentsFile
	if err := readOptional(cfg.Paths.AgentsFile, &af); err != nil {
		return nil, err
	}
	if len(af.Agents) > 0 {
		cfg.Agents = af.Agents
		if af.Default != "" {
			cfg.DefaultAgent = af.Default
		}
	}

	applyEnv(cfg)

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	cfg.resolveSystemPrompts(filepath.Dir(cfg.Paths.AgentsFile))
	cfg.fillAgentDefaults()
	return cfg, nil
}

type fileConfig struct {
	DefaultProvider    string     `json:"default_provider"`
	DefaultAgent       string     `json:"default_agent"`
	DefaultWorkflow    string     `json:"default_workflow"`
	DefaultModel       string     `json:"default_model"`
	PermissionMode     string     `json:"permission_mode"`
	SystemPrompt       string     `json:"system_prompt"`
	TurnTimeoutSeconds int        `json:"turn_timeout_seconds"`
	MaxFollowups       int        `json:"max_followups"`
	A2A                *A2AConfig `json:"a2a"`
}

type providersFile struct {
	Default   string                         `json:"default"`
	Providers map[string]domain.ProviderSpec `json:"providers"`
}

type agentsFile struct {
	Default string             `json:"default"`
	Agents  []domain.AgentSpec `json:"agents"`
}

func defaults(home string) *Config {
	return &Config{
		Home:            home,
		Paths:           PathsFor(home),
		DefaultProvider: "claude",
		DefaultAgent:    "main",
		DefaultWorkflow: "default",
		DefaultModel:    "",
		PermissionMode:  "bypassPermissions",
		SystemPrompt:    "",
		TurnTimeout:     30 * time.Minute,
		MaxFollowups:    5,
		A2A:             A2AConfig{Enabled: true, MaxDepth: 3, MaxTurns: 8},
		Agents:          []domain.AgentSpec{{Name: "main", Description: "generalist"}},
		Providers: map[string]domain.ProviderSpec{
			"claude": {
				Name:           "claude",
				Type:           "claude",
				Command:        "claude",
				DefaultModel:   "sonnet",
				Models:         []string{"sonnet", "opus", "haiku"},
				PermissionMode: "bypassPermissions",
			},
			"ducc": {
				Name:           "ducc",
				Type:           "claude",
				Command:        "ducc",
				DefaultModel:   "DeepSeek-V4.1-Flash",
				Models:         []string{"DeepSeek-V4.1-Flash"},
				PermissionMode: "bypassPermissions",
			},
			"codex": {
				Name:           "codex",
				Type:           "codex",
				Command:        "codex",
				DefaultModel:   "",
				PermissionMode: "workspace-write",
			},
		},
	}
}

func applyEnv(c *Config) {
	if v := os.Getenv("LOOM_PROVIDER"); v != "" {
		c.DefaultProvider = v
	}
	if v := os.Getenv("LOOM_AGENT"); v != "" {
		c.DefaultAgent = v
	}
	if v := os.Getenv("LOOM_MODEL"); v != "" {
		c.DefaultModel = v
	}
	if v := os.Getenv("LOOM_WORKFLOW"); v != "" {
		c.DefaultWorkflow = v
	}
	if v := os.Getenv("LOOM_CLAUDE_BIN"); v != "" {
		if p, ok := c.Providers["claude"]; ok {
			p.Command = v
			c.Providers["claude"] = p
		}
	}
	if v := os.Getenv("LOOM_CODEX_BIN"); v != "" {
		if p, ok := c.Providers["codex"]; ok {
			p.Command = v
			c.Providers["codex"] = p
		}
	}
	if v := os.Getenv("LOOM_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.TurnTimeout = d
		}
	}
}

func (c *Config) validate() error {
	if len(c.Providers) == 0 {
		return errors.New("no providers configured")
	}
	if c.DefaultProvider == "" {
		c.DefaultProvider = "claude"
	}
	if _, ok := c.Providers[c.DefaultProvider]; !ok {
		names := c.ProviderNames()
		if len(names) == 0 {
			return errors.New("no providers configured")
		}
		c.DefaultProvider = names[0]
	}
	if c.A2A.MaxDepth <= 0 {
		c.A2A.MaxDepth = 3
	}
	if c.A2A.MaxTurns <= 0 {
		c.A2A.MaxTurns = 8
	}
	if c.MaxFollowups <= 0 {
		c.MaxFollowups = 5
	}
	if c.TurnTimeout <= 0 {
		c.TurnTimeout = 30 * time.Minute
	}
	return nil
}

func (c *Config) resolveSystemPrompts(base string) {
	for i := range c.Agents {
		a := &c.Agents[i]
		if a.SystemPrompt == "" && a.SystemPromptFile != "" {
			p := a.SystemPromptFile
			if !filepath.IsAbs(p) {
				p = filepath.Join(base, p)
			}
			if b, err := os.ReadFile(p); err == nil {
				a.SystemPrompt = string(b)
			}
		}
		a.SystemPromptFile = ""
	}
}

func (c *Config) fillAgentDefaults() {
	seen := map[string]bool{}
	out := make([]domain.AgentSpec, 0, len(c.Agents))
	for _, a := range c.Agents {
		a.Name = strings.TrimSpace(a.Name)
		if a.Name == "" || seen[a.Name] {
			continue
		}
		seen[a.Name] = true
		if a.Provider == "" {
			a.Provider = c.DefaultProvider
		}
		if a.Model == "" {
			if p, ok := c.Providers[a.Provider]; ok && p.DefaultModel != "" {
				a.Model = p.DefaultModel
			}
		}
		if a.Model == "" {
			a.Model = c.DefaultModel
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		out = []domain.AgentSpec{{Name: "main", Provider: c.DefaultProvider, Model: c.DefaultModel}}
	}
	c.Agents = out
	if !c.HasAgent(c.DefaultAgent) {
		c.DefaultAgent = out[0].Name
	}
}

// HasAgent reports whether name is configured.
func (c *Config) HasAgent(name string) bool {
	_, ok := c.Agent(name)
	return ok
}

// Agent resolves an agent by name; "" means the default.
func (c *Config) Agent(name string) (domain.AgentSpec, bool) {
	if name == "" {
		name = c.DefaultAgent
	}
	for _, a := range c.Agents {
		if a.Name == name {
			return a, true
		}
	}
	return domain.AgentSpec{}, false
}

// AgentNames returns configured names in declaration order.
func (c *Config) AgentNames() []string {
	out := make([]string, 0, len(c.Agents))
	for _, a := range c.Agents {
		out = append(out, a.Name)
	}
	return out
}

// ProviderNames returns configured provider names sorted for stable output.
func (c *Config) ProviderNames() []string {
	out := make([]string, 0, len(c.Providers))
	for n := range c.Providers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Provider resolves a provider by name.
func (c *Config) Provider(name string) (domain.ProviderSpec, bool) {
	p, ok := c.Providers[name]
	return p, ok
}

// Binding resolves an agent ("" = default) to provider and effective model.
// Non-empty provider/model arguments override the agent's configured values.
func (c *Config) Binding(agentName, providerName, model string) (domain.AgentBinding, error) {
	agent, ok := c.Agent(agentName)
	if !ok {
		return domain.AgentBinding{}, fmt.Errorf("unknown agent %q (configured: %s)", agentName, strings.Join(c.AgentNames(), ", "))
	}
	pname := providerName
	if pname == "" {
		pname = agent.Provider
	}
	spec, ok := c.Providers[pname]
	if !ok {
		return domain.AgentBinding{}, fmt.Errorf("unknown provider %q (configured: %s)", pname, strings.Join(c.ProviderNames(), ", "))
	}
	m := model
	if m == "" && providerName != "" && providerName != agent.Provider {
		// Switching provider invalidates the agent's model: "sonnet" means
		// nothing to Codex, and vice versa.
		m = spec.DefaultModel
	}
	if m == "" {
		m = agent.Model
	}
	if m == "" {
		m = spec.DefaultModel
	}
	return domain.AgentBinding{Agent: agent, Provider: spec, Model: m}, nil
}

// EnsureDefaults writes the three config files if they do not exist, so users
// have something concrete to edit. It never overwrites.
func EnsureDefaults(home string) error {
	if home == "" {
		home = HomeFromEnv()
	}
	paths := PathsFor(home)
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	files := []struct {
		path string
		body any
	}{
		{paths.ConfigFile, fileConfig{
			DefaultProvider:    "claude",
			DefaultAgent:       "main",
			DefaultWorkflow:    "default",
			PermissionMode:     "bypassPermissions",
			TurnTimeoutSeconds: 1800,
			MaxFollowups:       5,
			A2A:                &A2AConfig{Enabled: true, MaxDepth: 3, MaxTurns: 8},
		}},
		{paths.ProvidersFile, providersFile{Default: "claude", Providers: defaults(home).Providers}},
		{paths.AgentsFile, agentsFile{
			Default: "main",
			Agents: []domain.AgentSpec{
				{Name: "main", Description: "generalist; chairs the session"},
				{Name: "reviewer", Description: "strict reviewer; reads before agreeing",
					SystemPrompt: "You are a strict, concrete reviewer. Find the weakest assumption first. Cite files and evidence; never approve without verification."},
			},
		}},
	}
	for _, f := range files {
		if _, err := os.Stat(f.path); err == nil {
			continue
		}
		b, err := json.MarshalIndent(f.body, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(f.path, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func readOptional(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
