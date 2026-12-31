package standard

import (
	"strings"
	"testing"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/knowledge"
)

func TestBuildSystemPrompt(t *testing.T) {
	w := knowledge.Workflow{Name: "default", Version: "1", Body: "STEP-ONE"}
	p := system(ai.PromptInput{
		Base: "BASE", Identity: ai.Identity{Session: "s1"}, Cwd: "/tmp/w", Agent: "main",
		Description: "generalist", Agents: []string{"main", "reviewer"},
		Workflow: w, Delegation: true,
	})
	for _, want := range []string{"BASE", "STEP-ONE", "@[memberID]", "reviewer", "/tmp/w"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
	one := system(ai.PromptInput{Identity: ai.Identity{Session: "s1"}, Agent: "solo", Workflow: w})
	if strings.Contains(one, "@[memberID]") {
		t.Fatal("delegation instructions leaked into a single-agent session")
	}
}

func TestSelectedSkillsAndRecovery(t *testing.T) {
	p, err := (Policy{}).Build(ai.PromptInput{Skills: []ai.Resource{{Name: "refund", Body: "check receipt"}}, Input: []protocol.Block{{Type: "text", Text: "run"}}})
	if err != nil || !strings.Contains(p.System, "check receipt") || len(p.Input) != 1 || p.Input[0].Text != "run" {
		t.Fatal(p, err)
	}
}
