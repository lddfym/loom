package claude

import (
	"context"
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

// The fake CLI implements just enough of the stream-json protocol to prove the
// adapter's framing: initialize handshake, user frame, assistant + result,
// set_model control response, and a Stop hook that carries injected text.
const fakeCLI = `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"loom-init","response":{}}}'
      ;;
    *'"subtype":"set_model"'*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"loom-set-model","response":{}}}'
      ;;
    *'"type":"user"'*)
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"fake-session-1"}'
      printf '%s\n' '{"type":"control_request","request_id":"hook-1","request":{"subtype":"hook_callback","callback_id":"loom-steer-Stop","input":{"hook_event_name":"Stop"}}}'
      ;;
    *'"decision":"block"'*)
      printf '%s\n' '{"type":"assistant","message":{"id":"msg-2","role":"assistant","content":[{"type":"text","text":"steered-ok"}]}}'
      printf '%s\n' '{"type":"result","subtype":"success","session_id":"fake-session-1","result":"steered-ok","num_turns":1}'
      ;;
    *'"request_id":"hook-1"'*)
      printf '%s\n' '{"type":"assistant","message":{"id":"msg-1","role":"assistant","content":[{"type":"text","text":"hello from fake"}]}}'
      printf '%s\n' '{"type":"result","subtype":"success","session_id":"fake-session-1","result":"hello from fake","num_turns":1,"usage":{"input_tokens":3,"output_tokens":4}}'
      ;;
  esac
done
`

func newFakeProvider(t *testing.T) harness.Runner {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake CLI is unix-only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(path, []byte(fakeCLI), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := New(harness.Spec{Name: "fake", Command: path, DefaultModel: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConversationHandshakeAndTurn(t *testing.T) {
	p := newFakeProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conv, err := p.Open(ctx, harness.OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()

	var streamed strings.Builder
	res, err := conv.Turn(ctx, harness.TurnRequest{
		Prompt: "hi",
		OnText: func(s string) { streamed.WriteString(s) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "hello from fake" {
		t.Fatalf("result = %+v", res)
	}
	if streamed.String() != "hello from fake" {
		t.Fatalf("streamed = %q", streamed.String())
	}
	if res.NativeID != "fake-session-1" || conv.NativeID() != "fake-session-1" {
		t.Fatalf("native id = %q / %q", res.NativeID, conv.NativeID())
	}
	if res.Usage.InputTokens != 3 || res.Usage.OutputTokens != 4 {
		t.Fatalf("usage = %+v", res.Usage)
	}

	if err := conv.SetModel(ctx, "m2"); err != nil {
		t.Fatal(err)
	}
	if conv.Model() != "m2" {
		t.Fatalf("model = %q", conv.Model())
	}
}

func TestStopHookDeliversSteer(t *testing.T) {
	p := newFakeProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conv, err := p.Open(ctx, harness.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()

	sup := make(chan protocol.Supplement, 1)
	sup <- protocol.Supplement{ID: "msg", Text: "inject me"}
	var delivered []string
	res, err := conv.Turn(ctx, harness.TurnRequest{
		Prompt:                "first",
		Supplement:            sup,
		OnSupplementDelivered: func(msg protocol.Supplement, hook string) { delivered = append(delivered, hook+":"+msg.Text) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "steered-ok" {
		t.Fatalf("result = %+v", res)
	}
	if len(delivered) != 1 || delivered[0] != "Stop:inject me" {
		t.Fatalf("delivered = %v", delivered)
	}
}

type captureWriter struct{ frames []api.Record }

func (w *captureWriter) TryAppend(b api.Batch) bool {
	w.frames = append(w.frames, b.Records...)
	return true
}

func TestNativeCapture(t *testing.T) {
	p := newFakeProvider(t)
	script := strings.Replace(fakeCLI, `"type":"system","subtype":"init","session_id":"fake-session-1"}'`, `"type":"system","subtype":"init","session_id":"fake-session-1"}'
      echo '{"type":"assistant","message":{"id":"msg-0","content":[{"type":"tool_use","id":"call-a","name":"Read","input":{"file_path":"sample.txt","api_key":"PRIVATE"}}]}}'
      echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call-a","content":"example output"}]}}'`, 1)
	if err := os.WriteFile(p.(*Provider).spec.Command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	w := new(captureWriter)
	l := harness.Local{Adapter: p, Writer: w}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := l.Execute(ctx, protocol.ExecutionRequest{ID: "a", Prompt: "read it", SystemPrompt: "instructions", Record: &protocol.RecordMeta{Created: time.Now().Format(time.RFC3339Nano)}}, nil, protocol.Stream{OnState: func(string, bool) {}})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	defer result.Resource.Close()
	if len(w.frames) != 6 {
		t.Fatalf("unexpected frames %d", len(w.frames))
	}
	for i, key := range []string{"instructions", "sample.txt", "example output", "hello from fake", "input_tokens", "fake-session-1"} {
		raw := string(w.frames[i].Data)
		if !strings.Contains(raw, key) || strings.Contains(raw, "PRIVATE") || strings.Contains(raw, "control_request") {
			t.Fatalf("frame %d: %s", i, raw)
		}
	}
}
