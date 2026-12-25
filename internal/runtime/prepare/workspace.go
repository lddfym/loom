package prepare

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Only the client can authorize a workspace. Resolve symlinks before
// checking containment so even an existing link cannot escape the root.
func Workspace(root, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("missing agent workspace")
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
