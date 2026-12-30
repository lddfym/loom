package prepare

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScaffoldIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	created, err := Scaffold(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) == 0 {
		t.Fatal("nothing created")
	}
	for _, p := range []string{"WORKSPACE.md", "decisions.md", ".loom/journal.jsonl", "notes", "tasks", "handoffs"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}
	again, err := Scaffold(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("second scaffold created %v", again)
	}
}

func TestInvalidWorkspaceAndScaffoldEscape(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	for _, candidate := range []string{"", "missing", "..", out} {
		if _, err := Workspace(dir, candidate); err == nil {
			t.Fatal(candidate)
		}
	}
	if err := os.Symlink(out, filepath.Join(dir, ".loom")); err != nil {
		t.Skip(err)
	}
	if _, err := Scaffold(dir); err == nil {
		t.Fatal("accepted external journal")
	}
	if files, err := os.ReadDir(out); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}
