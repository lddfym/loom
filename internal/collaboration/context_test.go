package collaboration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loom/internal/knowledge"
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

func TestBuildSystemPrompt(t *testing.T) {
	w := knowledge.Workflow{Name: "default", Version: "1", Body: "STEP-ONE"}
	p := BuildSystemPrompt(PromptInput{
		Base: "BASE", SessionID: "s1", Cwd: "/tmp/w", Agent: "main",
		Description: "generalist", Agents: []string{"main", "reviewer"},
		Workflow: w, Delegation: true,
	})
	for _, want := range []string{"BASE", "STEP-ONE", "@<agent-name>", "reviewer", "/tmp/w"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
	one := BuildSystemPrompt(PromptInput{SessionID: "s1", Agent: "solo", Workflow: w})
	if strings.Contains(one, "@<agent-name>") {
		t.Fatal("delegation instructions leaked into a single-agent session")
	}
}
