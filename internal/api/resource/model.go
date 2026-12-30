package resource

import (
	"fmt"
	"slices"
	"strings"
)

type Model struct {
	// ResolvedModel is the native alias target at discovery, never a CLI override.
	ResolvedModel string   `json:"resolved_model,omitempty"`
	Name          string   `json:"name,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	ContextWindow int      `json:"context_window,omitempty"`
	Modalities    []string `json:"modalities,omitempty"`
}

type Models map[string][]string

func (models Models) Validate() error {
	for k := range models {
		if strings.TrimSpace(k) == "" || strings.HasPrefix(k, "-") {
			return fmt.Errorf("无效模型 %q", k)
		}
	}
	return nil
}
func (models Models) Merge(base []string, machine, harness string) []string {
	out := slices.Clone(base)
	var extra []string
	for model, targets := range models {
		if len(targets) == 0 || slices.Contains(targets, machine) || (harness != "" && slices.Contains(targets, machine+"/"+harness)) {
			if !slices.Contains(out, model) {
				extra = append(extra, model)
			}
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}
