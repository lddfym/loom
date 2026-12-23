package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"loom/internal/harness"
	"loom/internal/runtime"
)

// A client advertises configured local adapters whose commands resolve.
type Local struct {
	Cwd          string
	Tools        []string
	Adapter      harness.Runner
	Permission   string
	DefaultModel string
}

func inventory(locals map[string]Local, primary string) []runtime.Harness {
	var report []runtime.Harness
	for name, l := range locals {
		report = append(report, runtime.Harness{Capabilities: l.Adapter.Capabilities(), Cwd: l.Cwd, Tools: l.Tools, Name: name, Primary: name == primary, Models: l.Adapter.Models(), DefaultModel: l.DefaultModel})
	}
	slices.SortFunc(report, func(a, b runtime.Harness) int { return strings.Compare(a.Name, b.Name) })
	return report
}

// Only the client can authorize a workspace. Resolve symlinks before
// checking containment so even an existing link cannot escape the root.
func workspace(root, dir string) (string, error) {
	if dir == "" || dir == "." {
		return root, nil
	}
	if root == "" {
		return "", fmt.Errorf("runtime has no workspace")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	target, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("workspace outside runtime root: %s", dir)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return "", fmt.Errorf("invalid directory %s", dir)
	}
	return target, nil
}
