package knowledge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseFrontmatter(t *testing.T) {
	body := "---\nname: deep-review\ndescription: careful\ntool_use: ignored\nwhen_to_use: now\nversion: 3\n---\n\nDo the thing.\n"
	w, err := ParseWorkflow("/x/deep-review.md", []byte(body), "project")
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "deep-review" || w.Description != "careful" || w.Version != "3" {
		t.Fatalf("workflow = %+v", w)
	}
	if w.Body != "Do the thing." {
		t.Fatalf("body = %q", w.Body)
	}
	if w.Hash == "" || w.Source != "project" {
		t.Fatalf("workflow = %+v", w)
	}
	if _, err := ParseWorkflow("/x/bad name.md", []byte("body"), "project"); err == nil {
		t.Fatal("invalid name accepted")
	}
	if _, err := ParseWorkflow("/x/empty.md", []byte("---\nname: empty\n---\n\n"), "project"); err == nil {
		t.Fatal("empty body accepted")
	}
}

func TestPrecedence(t *testing.T) {
	global := t.TempDir()
	project := t.TempDir()
	write(t, filepath.Join(global, "default.md"), "---\nname: default\ndescription: global\n---\nGLOBAL")
	write(t, filepath.Join(project, ".loom", "workflows", "default.md"), "---\nname: default\ndescription: project\n---\nPROJECT")

	r := NewWorkflows(global)
	w, ok := r.Get("default", project)
	if !ok || w.Description != "project" || w.Body != "PROJECT" {
		t.Fatalf("project did not win: %+v", w)
	}
	w, ok = r.Get("default", "")
	if !ok || w.Description != "global" {
		t.Fatalf("global did not shadow builtin: %+v", w)
	}
}

func TestBuiltinWorkflows(t *testing.T) {
	wfs, issues := NewWorkflows("").List("")
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	if len(wfs) != 2 || wfs[0].Name != "default" || wfs[1].Name != "review" {
		t.Fatalf("unexpected built-in workflows: %v", wfs)
	}
}

func TestInvalidOverrideKeepsBuiltin(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, ".loom", "workflows")
	write(t, filepath.Join(dir, "default.md"), "")
	write(t, filepath.Join(dir, "custom.md"), "CUSTOM")
	wfs, issues := NewWorkflows("").List(project)
	if len(issues) != 1 || !strings.Contains(issues[0].Error(), filepath.Join(dir, "default.md")) {
		t.Fatalf("unexpected issues: %v", issues)
	}
	if len(wfs) != 3 || wfs[0].Name != "custom" || wfs[0].Source != "project" ||
		wfs[1].Name != "default" || wfs[1].Source != "builtin" || wfs[2].Name != "review" {
		t.Fatalf("unexpected workflows: %+v", wfs)
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
