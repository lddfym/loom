package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
	"loom/internal/runtime/harness/claude"
)

// This fixture speaks the same control protocol as the Claude adapter.
// It records process starts and waits for a hook or interrupt when asked.
const persistentCLI = `#!/bin/sh
echo "$$ $*" >> launches
while IFS= read -r line; do
 case "$line" in
 *'"subtype":"initialize"'*) echo '{"type":"control_response","response":{"subtype":"success","request_id":"loom-init"}}' ;;
 *'"subtype":"set_model"'*) echo '{"type":"control_response","response":{"subtype":"success","request_id":"loom-set-model"}}' ;;
 *'"subtype":"interrupt"'*) echo '{"type":"result","session_id":"abc","result":"paused"}' ;;
 *'"type":"user"'*)
 echo '{"type":"system","subtype":"init","session_id":"abc"}'
 case "$line" in
 *publish*)
 echo '{"type":"assistant","message":{"id":"pub","role":"assistant","content":[{"type":"tool_use","id":"tool-1","name":"mcp__delivery__publish_file","input":{}}]}}'
 echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tool-1","content":[{"type":"text","text":"{\"artifact_id\":\"0123456789abcdef0123456789abcdef\"}"}]}]}}'
 echo '{"type":"result","session_id":"abc","result":"ok"}' ;;
 *pause*) echo '{"type":"assistant","message":{"id":"start","role":"assistant","content":[{"type":"text","text":"waiting"}]}}' ;;
 *supplement*) echo '{"type":"control_request","request_id":"hook-1","request":{"subtype":"hook_callback","callback_id":"loom-steer-Stop","input":{"hook_event_name":"Stop"}}}' ;;
 *) echo '{"type":"result","session_id":"abc","result":"ok"}' ;;
 esac ;;
 *'"decision":"block"'*) echo '{"type":"result","session_id":"abc","result":"steered"}' ;;
 *'"request_id":"hook-1"'*) sleep 0.02; echo '{"type":"control_request","request_id":"hook-1","request":{"subtype":"hook_callback","callback_id":"loom-steer-Stop","input":{"hook_event_name":"Stop"}}}' ;;
 esac
done
echo closed >> exits
`

func TestSocketProcessLifecycle(t *testing.T) {
	e, c, _ := pair(t)
	c.root = t.TempDir()
	path := filepath.Join(c.root, "cli")
	if err := os.WriteFile(path, []byte(persistentCLI), 0700); err != nil {
		t.Fatal(err)
	}
	adapter, err := claude.New(harness.Spec{Name: "local", Command: path})
	if err != nil {
		t.Fatal(err)
	}
	c.locals["local"] = harness.Local{Adapter: adapter, Profiles: map[string]resource.Model{"m": {Efforts: []string{"high"}}}}
	c.report = inventory(c.locals, "local")
	ctx := runClient(t, e, c)
	task := protocol.ExecutionRequest{Cwd: ".", ID: "invalid", Harness: "local", Model: "m", Effort: "bad", Prompt: "one"}
	if _, err := e.Execute(ctx, task, protocol.Stream{}); err == nil {
		t.Fatal("invalid effort")
	}
	task.ID = "first"
	task.Effort = "high"
	res, err := e.Execute(ctx, task, protocol.Stream{})
	if err != nil || res.NativeID != "abc" {
		t.Fatal(res, err)
	}
	task.ResumeID = res.NativeID
	task.ID = "publish"
	task.Prompt = "publish"
	published, err := e.Execute(ctx, task, protocol.Stream{})
	if err != nil || len(published.Artifacts) != 1 {
		t.Fatal(published, err)
	}
	task.ID = "supplement"
	task.Prompt = "supplement"
	steer := make(chan protocol.Supplement, 1)
	var delivered string
	res, err = e.Execute(ctx, task, protocol.Stream{Steer: steer, OnState: func(state string, ok bool) {
		if state == "running" && ok {
			steer <- protocol.Supplement{ID: "msg", Text: "update"}
		}
	}, OnDelivered: func(msg protocol.Supplement) {
		if msg.ID != "msg" {
			t.Fatal(msg)
		}
		delivered = msg.Text
	}})
	if err != nil || delivered != "update" || res.Text != "steered" || len(res.Artifacts) != 0 {
		t.Fatal(res, delivered, err)
	}
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	task.ID = "pause"
	task.Prompt = "pause"
	res, err = e.Execute(turn, task, protocol.Stream{OnText: func(string) { cancel() }})
	if !errors.Is(err, context.Canceled) || res == nil || res.NativeID != "abc" {
		t.Fatal(res, err)
	}
	task.ID = "next"
	task.Prompt = "next"
	if _, err = e.Execute(ctx, task, protocol.Stream{}); err != nil {
		t.Fatal(err)
	}
	read := func(file string) string { b, _ := os.ReadFile(filepath.Join(c.root, file)); return string(b) }
	if v := read("launches"); strings.Count(v, "\n") != 1 || !strings.Contains(v, "--effort high") {
		t.Fatal(v)
	}
	task.ID = "another"
	task.SystemPrompt = "new role"
	if _, err = e.Execute(ctx, task, protocol.Stream{}); err != nil {
		t.Fatal(err)
	}
	if v := read("launches"); strings.Count(v, "\n") != 2 || !strings.Contains(v, "--resume abc") {
		t.Fatal(v)
	}
	e.ConfigureMachine(resource.Settings{IdleTimeout: "30ms"})
	for strings.Count(read("exits"), "closed") != 2 {
		select {
		case <-ctx.Done():
			t.Fatal("idle timeout did not close processes")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
