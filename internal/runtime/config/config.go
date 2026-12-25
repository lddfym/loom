package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"loom/internal/runtime/harness"
)

// Harnesses is local to a worker. The server sees only its advertised inventory.
type Harnesses struct {
	IdleTimeout     string                  `json:"idle_timeout,omitempty"`
	DefaultProvider string                  `json:"default"`
	Providers       map[string]harness.Spec `json:"providers"`
}

func LoadHarnesses(home string) (*Harnesses, error) {
	path := filepath.Join(home, "providers.json")
	b, err := os.ReadFile(path)
	var cfg Harnesses
	switch {
	case errors.Is(err, os.ErrNotExist):
		cfg = Harnesses{DefaultProvider: "claude", Providers: map[string]harness.Spec{
			"claude": {
				Name:    "claude",
				Type:    "claude",
				Command: "claude",
			},
			"ducc": {
				Name:    "ducc",
				Type:    "claude",
				Command: "ducc",
			},
			"codex": {
				Name:           "codex",
				Type:           "codex",
				Command:        "codex",
				DefaultModel:   "",
				PermissionMode: "workspace-write",
			},
		}}
	case err != nil:
		return nil, err
	default:
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if dec.Decode(new(any)) != io.EOF {
			return nil, fmt.Errorf("%s: unexpected data", path)
		}
		if len(cfg.Providers) == 0 {
			return nil, errors.New("providers.json: empty Harness configuration")
		}
	}
	for name, spec := range cfg.Providers {
		if name == "" || name != strings.TrimSpace(name) || strings.ContainsAny(name, ",/\r\n") {
			return nil, fmt.Errorf("invalid Harness name %q", name)
		}
		if spec.IdleTimeout == "" {
			spec.IdleTimeout = cfg.IdleTimeout
		}
		spec.Name = name
		if spec.Type == "" {
			spec.Type = name
		}
		if name == spec.Type && (name == "claude" || name == "codex") {
			if v := os.Getenv("LOOM_" + strings.ToUpper(name) + "_BIN"); v != "" {
				spec.Command = v
			}
		}
		cfg.Providers[name] = spec
	}
	if v := os.Getenv("LOOM_PROVIDER"); v != "" {
		cfg.DefaultProvider = v
	}
	return &cfg, nil
}

func (c *Harnesses) ProviderNames() []string {
	out := make([]string, 0, len(c.Providers))
	for n := range c.Providers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
