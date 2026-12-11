package rsi

import (
	"strings"
	"testing"
)

func TestEvolutionStatsIgnoresHTMLComments(t *testing.T) {
	body := `# Evolution log

<!--
## YYYY-MM-DD HH:MM — rsi/example
template only
-->

## 2026-12-04 19:00 — rsi/20261204-190000

- status: awaiting human review (not committed, not merged)
`
	n, last := evolutionStats(body)
	if n != 1 {
		t.Fatalf("entries = %d, want 1", n)
	}
	if !strings.HasPrefix(last, "2026-12-04 19:00") {
		t.Fatalf("last = %q", last)
	}
}

func TestNormalizeWorkflowUsesFrontmatterName(t *testing.T) {
	text := "---\nname: Fix Flaky Tests\ndescription: d\nversion: 1\n---\n\n## Steps\n\n1. reproduce\n"
	body, name := normalizeWorkflow(text, "", "abcdef123456")
	if name != "fix-flaky-tests" {
		t.Fatalf("name = %q", name)
	}
	if !strings.HasPrefix(body, "---\n") || !strings.Contains(body, "name: fix-flaky-tests") {
		t.Fatalf("frontmatter not preserved/renamed:\n%s", body)
	}
	if !strings.HasSuffix(body, "\n") {
		t.Fatal("body should end with a newline")
	}
}

func TestNormalizeWorkflowAddsFrontmatter(t *testing.T) {
	body, name := normalizeWorkflow("Do the thing in order.", "", "abcdef123456")
	if name != "distilled-abcdef12" {
		t.Fatalf("name = %q", name)
	}
	if !strings.Contains(body, "name: "+name) || !strings.Contains(body, "Do the thing in order.") {
		t.Fatalf("unexpected body:\n%s", body)
	}
}

func TestNormalizeWorkflowExplicitNameWins(t *testing.T) {
	text := "---\nname: from-model\n---\n\nBody."
	_, name := normalizeWorkflow(text, "Human Choice", "abcdef123456")
	if name != "human-choice" {
		t.Fatalf("name = %q", name)
	}
}
