package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loom/internal/domain"
)

func TestParseFrontmatter(t *testing.T) {
	body := "---\nname: deep-review\ndescription: careful\ntool_use: ignored\nwhen_to_use: now\nversion: 3\n---\n\nDo the thing.\n"
	w, err := Parse("/x/deep-review.md", []byte(body), "project")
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
	if _, err := Parse("/x/bad name.md", []byte("body"), "project"); err == nil {
		t.Fatal("invalid name accepted")
	}
	if _, err := Parse("/x/empty.md", []byte("---\nname: empty\n---\n\n"), "project"); err == nil {
		t.Fatal("empty body accepted")
	}
}

func TestPrecedence(t *testing.T) {
	global := t.TempDir()
	project := t.TempDir()
	write(t, filepath.Join(global, "default.md"), "---\nname: default\ndescription: global\n---\nGLOBAL")
	write(t, filepath.Join(project, ".loom", "workflows", "default.md"), "---\nname: default\ndescription: project\n---\nPROJECT")

	r := New(global)
	w, ok := r.Get("default", project)
	if !ok || w.Description != "project" || w.Body != "PROJECT" {
		t.Fatalf("project did not win: %+v", w)
	}
	w, ok = r.Get("default", "")
	if !ok || w.Description != "global" {
		t.Fatalf("global did not shadow builtin: %+v", w)
	}
	wfs, issues := r.List(t.TempDir())
	if len(issues) != 0 {
		t.Fatalf("unexpected issues: %v", issues)
	}
	names := map[string]bool{}
	for _, w := range wfs {
		names[w.Name] = true
	}
	for _, want := range []string{"default", "review", "task-rsi", "architecture-rsi"} {
		if !names[want] {
			t.Fatalf("missing builtin workflow %q", want)
		}
	}
}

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

func TestBuildSystemPrompt(t *testing.T) {
	w := domain.Workflow{Name: "default", Version: "1", Body: "STEP-ONE"}
	p := BuildSystemPrompt(PromptInput{
		Base: "BASE", SessionID: "s1", Cwd: "/tmp/w", Agent: "main",
		Description: "generalist", Agents: []string{"main", "reviewer"},
		Workflow: w, Delegation: true,
	})
	for _, want := range []string{"BASE", "STEP-ONE", "@@<agent-name>", "reviewer", "/tmp/w"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
	one := BuildSystemPrompt(PromptInput{SessionID: "s1", Agent: "solo", Workflow: w})
	if strings.Contains(one, "@@<agent-name>") {
		t.Fatal("delegation instructions leaked into a single-agent session")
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
