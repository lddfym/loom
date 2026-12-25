package worker

import (
	"os/exec"
	"slices"
	"strings"

	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
)

func inventory(locals map[string]harness.Local, primary string) []resource.Harness {
	var report []resource.Harness
	_, pubErr := exec.LookPath("loom-storage")
	for name, l := range locals {
		report = append(report, resource.Harness{
			Publisher: pubErr == nil, Name: name, Primary: name == primary, QueueLimit: l.Limit(), Tools: l.Tools,
			Stats:       resource.Stats{Harness: name, Limit: max(1, l.MaxConcurrency)},
			IdleTimeout: l.IdleTimeout, Capabilities: l.Adapter.Capabilities(),
			Models: l.Adapter.Models(), DefaultModel: l.DefaultModel, Profiles: l.Profiles,
		})
	}
	slices.SortFunc(report, func(a, b resource.Harness) int { return strings.Compare(a.Name, b.Name) })
	return report
}
