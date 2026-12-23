package codex

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"loom/internal/harness"
)

func TestExecAndResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	d := t.TempDir()
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("remote", `echo "$@" >> args
echo '{"type":"thread.started","thread_id":"abc"}'
echo '{"type":"item.completed","item":{"id":"a","type":"agent_message","text":"ok"}}'
echo '{"type":"turn.completed"}'`)
	p, err := New(harness.Spec{Name: "box", Command: filepath.Join(d, "remote")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := p.Open(ctx, harness.OpenOptions{Cwd: d, SystemPrompt: "persona"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, msg := range []string{"hello", "again"} {
		r, err := c.Turn(ctx, harness.TurnRequest{Prompt: msg})
		if err != nil || r.Text != "ok" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	args, _ := os.ReadFile(filepath.Join(d, "args"))
	if strings.Count(string(args), "persona") != 1 || !strings.Contains(string(args), "resume abc again") {
		t.Fatal(string(args))
	}
	write("remote", "echo offline >&2; exit 255")
	if _, err = c.Turn(ctx, harness.TurnRequest{Prompt: "test"}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("lost CLI error: %v", err)
	}
}
