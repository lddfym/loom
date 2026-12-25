package collaboration

import (
	"strings"
	"testing"

	"loom/internal/server/knowledge"
)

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
