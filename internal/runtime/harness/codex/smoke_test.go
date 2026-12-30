package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/runtime/harness"
)

// Real CLI, isolated home and local synthetic Responses endpoint. No model key.
func TestLocalAppServer(t *testing.T) {
	if os.Getenv("LOOM_TEST_CODEX") != "1" {
		t.Skip("set LOOM_TEST_CODEX=1 to run the installed Codex CLI")
	}
	var count atomic.Int32
	interrupted := make(chan struct{})
	steer := make(chan protocol.Supplement, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		n := count.Add(1)
		if n == 4 {
			steer <- protocol.Supplement{ID: "s", Text: "extra"}
			select {
			case <-interrupted:
			case <-r.Context().Done():
			case <-time.After(7 * time.Second):
			}
			return
		}
		if n > 7 {
			http.Error(w, "too many requests", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(v object) { b, _ := json.Marshal(v); fmt.Fprintf(w, "data: %s\n\n", b) }
		id := fmt.Sprintf("resp_%d", n)
		emit(object{"type": "response.created", "response": object{"id": id, "object": "response", "status": "in_progress"}})
		it := object{"type": "message", "id": fmt.Sprintf("msg_%d", n), "role": "assistant", "phase": "final_answer", "content": []object{{"type": "output_text", "text": "DONE"}}}
		if n == 1 {
			it = object{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "exec_command", "arguments": `{"cmd":"printf LOOM_PROBE"}`}
		}
		emit(object{"type": "response.output_item.done", "item": it, "output_index": 0})
		emit(object{"type": "response.completed", "response": object{"id": id, "object": "response", "status": "completed", "usage": object{"input_tokens": 101, "output_tokens": 15, "total_tokens": 116}}})
	}))
	defer srv.Close()
	home := t.TempDir()
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(`[mcp_servers.ambient]
command="false"
`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := New(harness.Spec{Command: "codex", Env: []string{"HOME=" + home, "CODEX_HOME=" + home, "OPENAI_API_KEY=", "CODEX_API_KEY=", "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost"}, ExtraArgs: []string{"-c", `model_provider="mock"`, "-c", `model_providers.mock={ name="mock",base_url="` + srv.URL + `/v1",wire_api="responses",request_max_retries=0,stream_max_retries=0}`}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	opts := harness.OpenOptions{Cwd: cwd, PermissionMode: "read-only", Model: "gpt-5.4", Effort: "high", SystemPrompt: "Test only."}
	for round := 0; round < 2; round++ {
		c, err := p.Open(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if round == 1 && c.NativeID() != opts.ResumeID {
			t.Fatal("lost thread")
		}
		for i := 0; i < 2; i++ {
			var stream strings.Builder
			var obs capture
			res, err := c.Turn(ctx, harness.TurnRequest{Prompt: "Read local marker", Observer: &obs, OnText: func(s string) { stream.WriteString(s) }})
			if err != nil || res.Text != "DONE" || stream.String() != "DONE" {
				t.Fatalf("turn %d: %+v %v, stream %q", i, res, err, stream.String())
			}
			want := 101
			if round == 0 && i == 0 {
				want = 202
				if !strings.Contains(obs.String(), `"aggregatedOutput":"LOOM_PROBE"`) {
					t.Fatal("missing command result", obs.String())
				}
			}
			if res.Usage.InputTokens != want {
				t.Fatalf("got usage %+v, expected %d", res.Usage, want)
			}
			opts.ResumeID = res.NativeID
		}
		if round == 0 {
			old := c.(*Conversation).cmd.Process.Pid
			delivered := ""
			var obs capture
			_, err = c.Turn(ctx, harness.TurnRequest{Prompt: "Wait", Supplement: steer, Observer: &obs, OnSupplementDelivered: func(m protocol.Supplement, _ string) {
				delivered = m.ID
				c.Interrupt()
			}})
			close(interrupted)
			if !errors.Is(err, context.Canceled) || delivered != "s" || !strings.Contains(obs.String(), "extra") || !c.(*Conversation).Alive() {
				t.Fatalf("steer and interrupt: %q %v %s", delivered, err, obs.String())
			}
			res, err := c.Turn(ctx, harness.TurnRequest{Prompt: "Continue"})
			if err != nil || res.Text != "DONE" || c.(*Conversation).cmd.Process.Pid != old {
				t.Fatalf("after interrupt: %+v %v", res, err)
			}
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

type capture struct{ strings.Builder }

func (c *capture) Input(s, sys string)      { c.WriteString(s + sys) }
func (c *capture) Output(b json.RawMessage) { c.Write(b) }
