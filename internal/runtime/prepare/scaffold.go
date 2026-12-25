package prepare

import (
	"fmt"
	"os"
	"path/filepath"
)

// Scaffold creates the workspace layout used by the built-in workflows. It
// never overwrites an existing file and is safe to run repeatedly.
func Scaffold(dir string) ([]string, error) {
	if dir == "" {
		return nil, fmt.Errorf("scaffold: empty directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var created []string
	for _, name := range []string{".loom", "notes", "tasks", "handoffs"} {
		if err := root.Mkdir(name, 0755); err != nil {
			if !os.IsExist(err) {
				return created, err
			}
			info, err := root.Lstat(name)
			if err != nil || !info.IsDir() {
				return created, fmt.Errorf("invalid workspace directory %s", name)
			}
			continue
		}
		created = append(created, filepath.Join(dir, name))
	}
	for name, body := range map[string]string{"WORKSPACE.md": workspaceTemplate(dir), "decisions.md": "# Decisions\n", ".loom/journal.jsonl": ""} {
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return created, err
		}
		_, err = f.WriteString(body)
		closeErr := f.Close()
		if err != nil {
			return created, err
		}
		if closeErr != nil {
			return created, closeErr
		}
		created = append(created, filepath.Join(dir, name))
	}
	return created, nil
}

func workspaceTemplate(dir string) string {
	return "# Workspace\n\n" +
		"Root: `" + dir + "`\n\n" +
		"## Layout\n\n" +
		"- `.loom/journal.jsonl` — append-only event log (one JSON object per line)\n" +
		"- `notes/` — long-form notes, one topic per file, never rewritten\n" +
		"- `tasks/` — one live plan per task\n" +
		"- `handoffs/` — resumable state snapshots for a fresh session/agent\n" +
		"- `decisions.md` — short append-only decision records\n\n" +
		"## Rules\n\n" +
		"1. Append; do not rewrite history.\n" +
		"2. Read the tail, not the whole log.\n" +
		"3. Before a context-heavy phase, write a handoff.\n" +
		"4. When a log grows, write a new summary and append a pointer.\n"
}
