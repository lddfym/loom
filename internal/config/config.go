// Package config loads server defaults and initial participants.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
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
	SystemPrompt    string

	TurnTimeout time.Duration
	A2A         A2AConfig

	Agents []AgentSpec
}

// Paths are the fixed locations under a Loom home.
type Paths struct {
	ConfigFile string
	AgentsFile string
	Workflows  string
}

// PathsFor derives the layout from a home directory.
func PathsFor(home string) Paths {
	return Paths{
		ConfigFile: filepath.Join(home, "config.json"),
		AgentsFile: filepath.Join(home, "agents.json"),
		Workflows:  filepath.Join(home, "workflows"),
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

// LoadServer builds endpoints only from authorized Runtime names.
func LoadServer(home string, runtimes []string) (*Config, error) {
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
	if fc.SystemPrompt != "" {
		cfg.SystemPrompt = fc.SystemPrompt
	}
	if fc.TurnTimeoutSeconds > 0 {
		cfg.TurnTimeout = time.Duration(fc.TurnTimeoutSeconds) * time.Second
	}
	if fc.A2A != nil {
		cfg.A2A = *fc.A2A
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

	cfg.normalize(runtimes)
	cfg.resolveSystemPrompts(filepath.Dir(cfg.Paths.AgentsFile))
	cfg.normalizeAgents()
	return cfg, nil
}

type fileConfig struct {
	DefaultProvider    string     `json:"default_provider"`
	DefaultAgent       string     `json:"default_agent"`
	DefaultWorkflow    string     `json:"default_workflow"`
	DefaultModel       string     `json:"default_model"`
	SystemPrompt       string     `json:"system_prompt"`
	TurnTimeoutSeconds int        `json:"turn_timeout_seconds"`
	A2A                *A2AConfig `json:"a2a"`
}

type agentsFile struct {
	Default string      `json:"default"`
	Agents  []AgentSpec `json:"agents"`
}

func defaults(home string) *Config {
	return &Config{
		Home:  home,
		Paths: PathsFor(home),

		DefaultAgent:    "main",
		DefaultWorkflow: "default",
		DefaultModel:    "",
		SystemPrompt:    "",
		TurnTimeout:     30 * time.Minute,
		A2A:             A2AConfig{Enabled: true, MaxDepth: 3, MaxTurns: 8},
		Agents:          []AgentSpec{{Name: "main", Description: "generalist"}},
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
	if v := os.Getenv("LOOM_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.TurnTimeout = d
		}
	}
}

func (c *Config) normalize(runtimes []string) {
	if len(runtimes) == 0 {
		c.DefaultProvider = ""
	} else if !slices.Contains(runtimes, c.DefaultProvider) {
		c.DefaultProvider = slices.Min(runtimes)
	}
	if c.A2A.MaxDepth <= 0 {
		c.A2A.MaxDepth = 3
	}
	if c.A2A.MaxTurns <= 0 {
		c.A2A.MaxTurns = 8
	}
	if c.TurnTimeout <= 0 {
		c.TurnTimeout = 30 * time.Minute
	}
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

func (c *Config) normalizeAgents() {
	seen := map[string]bool{}
	out := make([]AgentSpec, 0, len(c.Agents))
	for _, a := range c.Agents {
		a.Name = strings.TrimSpace(a.Name)
		if a.Name == "" || seen[a.Name] {
			continue
		}
		seen[a.Name] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		out = []AgentSpec{{Name: "main"}}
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
func (c *Config) Agent(name string) (AgentSpec, bool) {
	if name == "" {
		name = c.DefaultAgent
	}
	for _, a := range c.Agents {
		if a.Name == name {
			return a, true
		}
	}
	return AgentSpec{}, false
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
