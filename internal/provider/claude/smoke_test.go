package claude

import (
	"context"
	"os"
	"testing"
	"time"

	"loom/internal/domain"
	"loom/internal/provider"
)

// TestRealCLI is an opt-in end-to-end check against an installed CLI:
//
//	LOOM_REAL_CLI=ducc go test ./internal/provider/claude -run TestRealCLI -v
//
// It is skipped by default so the unit suite never needs credentials or a
// network.
func TestRealCLI(t *testing.T) {
	command := os.Getenv("LOOM_REAL_CLI")
	if command == "" {
		t.Skip("set LOOM_REAL_CLI to run against a real CLI")
	}
	model := os.Getenv("LOOM_REAL_MODEL")
	spec := domain.ProviderSpec{Name: "real", Command: command, DefaultModel: model}
	p, err := New(spec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	conv, err := p.Open(ctx, provider.OpenOptions{
		Cwd: t.TempDir(), PermissionMode: "bypassPermissions",
		SystemPrompt: "You are a smoke test. Answer literally.",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()

	var streamed string
	res, err := conv.Turn(ctx, provider.TurnRequest{
		Prompt: "Reply with exactly LOOM_SMOKE_OK and nothing else.",
		OnText: func(s string) { streamed += s },
		OnEvent: func(e provider.Event) {
			t.Logf("event kind=%s sub=%s", e.Kind, e.Text)
		},
	})
	if err != nil {
		t.Fatalf("turn: %v (streamed=%q)", err, streamed)
	}
	t.Logf("result text=%q native=%s usage=%+v", res.Text, res.NativeID, res.Usage)
	if res.Text == "" {
		t.Fatal("empty result")
	}
}
