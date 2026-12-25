package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	api "loom/internal/api/storage"
	"loom/internal/runtime/harness"
)

const fake = `#!/bin/sh
echo $$ >> launches
while IFS= read -r line; do
 echo "$line" >> requests
 id=$(echo "$line" | sed -n 's/^{"id":\([0-9]*\),.*/\1/p')
 case "$line" in
 *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
 *'"method":"config/read"'*) echo '{"id":2,"result":{"config":{"mcp_servers":{"local":{}}}}}';;
 *'"method":"thread/start"'*|*'"method":"thread/resume"'*) echo '{"id":3,"result":{"thread":{"id":"th"},"model":"m"}}';;
 *'"method":"mcpServerStatus/list"'*) echo '{"id":4,"result":{"data":[{"name":"local","runtimeStatus":"disabled"}]}}';;
 *'"method":"turn/start"'*)
 echo '{"method":"turn/started","params":{"threadId":"th","turn":{"id":"t"}}}'
 echo '{"id":'$id',"result":{"turn":{"id":"t"}}}'
 echo '{"method":"item/completed","params":{"threadId":"th","turnId":"previous","item":{"type":"agentMessage","text":"stale"}}}'
 echo '{"method":"item/agentMessage/delta","params":{"threadId":"th","turnId":"t","itemId":"a","delta":"he"}}'
 case "$line" in
 *wait*) continue;;
 *die*) echo offline >&2; exit 1;;
 esac
 echo '{"method":"item/completed","params":{"threadId":"th","turnId":"t","item":{"type":"commandExecution","id":"call","command":"echo test","aggregatedOutput":"sample","exitCode":0,"durationMs":25}}}'
 echo '{"method":"item/completed","params":{"threadId":"th","turnId":"t","item":{"type":"mcpToolCall","server":"delivery","tool":"publish_file","status":"completed","result":{"structuredContent":{"artifact_id":"0123456789abcdef0123456789abcdef"}}}}}'
 echo '{"method":"item/completed","params":{"threadId":"th","turnId":"t","item":{"type":"agentMessage","text":"hello","id":"a"}}}'
 echo '{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t","status":"completed"}}}';;
 *'"method":"turn/steer"'*) echo '{"id":'$id',"result":{"turnId":"t"}}';;
 *'"method":"turn/interrupt"'*) echo '{"id":'$id',"result":{}}'
 echo '{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t","status":"interrupted"}}}';;
 esac
done
`

func fixture(t *testing.T, script string) (harness.Runner, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	d := t.TempDir()
	exe := filepath.Join(d, "codex")
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := New(harness.Spec{Name: "codex", Command: exe})
	if err != nil {
		t.Fatal(err)
	}
	return p, d
}

type records []api.Record

func (r *records) TryAppend(b api.Batch) bool { *r = append(*r, b.Records...); return true }

func TestConversation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	p, d := fixture(t, fake)
	var frames records
	local := harness.Local{Adapter: p, Writer: &frames}
	task := protocol.ExecutionRequest{Cwd: d, ID: "one", Prompt: "wait", Model: "m", SystemPrompt: "persona", Effort: "high", Record: &protocol.RecordMeta{Created: time.Now().Format(time.RFC3339Nano)}}
	steer := make(chan protocol.Supplement, 1)
	steer <- protocol.Supplement{ID: "s", Text: "extra"}
	turn, stop := context.WithCancel(ctx)
	defer stop()
	var delivered string
	stream := protocol.Stream{OnState: func(string, bool) {}, Steer: steer, OnDelivered: func(s protocol.Supplement) { delivered = s.ID; stop() }}
	a := local.Execute(turn, task, nil, stream)
	if !errors.Is(a.Err, context.Canceled) || delivered != "s" || a.Resource == nil {
		t.Fatalf("missing soft interrupt: %+v %q", a, delivered)
	}
	defer a.Resource.Close()
	if len(frames) != 5 || frames[2].Direction != "input" || !strings.Contains(string(frames[2].Data), "extra") {
		t.Fatalf("frames: %+v", frames)
	}
	frames = nil
	task.ID = "two"
	task.ResumeID = "th"
	task.Prompt = "normal"
	task.Model = "next"
	var text strings.Builder
	stream.OnText = func(s string) { text.WriteString(s) }
	b := local.Execute(ctx, task, a.Resource, stream)
	if b.Err != nil || b.Resource != a.Resource || text.String() != "hello" || b.Result.Text != "hello" || len(b.Result.Artifacts) != 1 {
		t.Fatalf("reuse %+v %s", b, text.String())
	}
	raw, _ := json.Marshal(frames)
	if strings.Contains(string(raw), "stale") || !strings.Contains(string(raw), "sample") || frames[0].ID.StreamID != "two" || frames[0].ID.Seq != 1 {
		t.Fatal(string(raw))
	}
	if err := b.Resource.Close(); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(d, "requests"))
	for _, want := range []string{`"expectedTurnId":"t"`, `"developerInstructions":"persona"`, `"effort":"high"`, `"model":"next"`, `"mcp_servers.local.enabled":false`} {
		if !strings.Contains(string(log), want) {
			t.Fatal(string(log))
		}
	}
	if strings.Count(string(log), `"method":"initialize"`) != 1 {
		t.Fatal(string(log))
	}
}
func TestExitDuringTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, d := fixture(t, fake)
	c, err := p.Open(ctx, harness.OpenOptions{Cwd: d})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Turn(ctx, harness.TurnRequest{Prompt: "die"})
	if err == nil || !strings.Contains(err.Error(), "offline") || c.(*Conversation).Alive() {
		t.Fatal(err)
	}
}

func TestRejectedSteerNotRecorded(t *testing.T) {
	p, d := fixture(t, strings.Replace(fake, `"result":{"turnId":"t"}`, `"error":{"code":-32600,"message":"closed"}`, 1))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := p.Open(ctx, harness.OpenOptions{Cwd: d})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	steer := make(chan protocol.Supplement, 1)
	steer <- protocol.Supplement{ID: "s", Text: "undelivered"}
	var obs capture
	var rejected string
	_, err = c.Turn(ctx, harness.TurnRequest{Prompt: "wait", Observer: &obs, Supplement: steer, OnRejected: func(id, reason string) { rejected = id; c.Interrupt() }, OnSupplementDelivered: func(protocol.Supplement, string) { t.Fatal("false delivery") }})
	if !errors.Is(err, context.Canceled) || rejected != "s" || strings.Contains(obs.String(), "undelivered") {
		t.Fatal(err, rejected, obs.String())
	}
}
