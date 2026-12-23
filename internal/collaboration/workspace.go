package collaboration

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
	var created []string
	dirs := []string{
		filepath.Join(dir, ".loom", "workflows"),
		filepath.Join(dir, "notes"),
		filepath.Join(dir, "tasks"),
		filepath.Join(dir, "handoffs"),
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); os.IsNotExist(err) {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return created, err
			}
			created = append(created, d)
		}
	}
	files := map[string]string{
		filepath.Join(dir, "WORKSPACE.md"):           workspaceTemplate(dir),
		filepath.Join(dir, "decisions.md"):           "# Decisions\n\nAppend-only. One entry: date, decision, why, alternatives rejected.\n",
		filepath.Join(dir, ".loom", "journal.jsonl"): "",
	}
	for path, body := range files {
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return created, err
		}
		created = append(created, path)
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
