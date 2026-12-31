package mcptransport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"loom/internal/runtime/harness"
	"loom/internal/runtime/harness/claude"
	"loom/internal/runtime/harness/codex"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/policies/interaction/hybrid"
	"loom/internal/server/transport/mcp"
)

type probe struct{ authenticated atomic.Int32 }

func (p *probe) BindSender(grant string) ai.SendingTool {
	if grant != "fixture-grant" {
		return ai.SendingTool{}
	}
	p.authenticated.Add(1)
	return ai.SendingTool{Interaction: "fixture", Send: func(context.Context, ai.Send) (ai.Receipt, error) { return ai.Receipt{}, nil }}
}

// Opt-in check of native HTTP MCP discovery. Both model endpoints are local.
func TestCLIDiscovery(t *testing.T) {
	if os.Getenv("LOOM_TEST_MCP_CLI") != "1" {
		t.Skip("set LOOM_TEST_MCP_CLI=1 to probe installed CLIs")
	}
	for _, name := range []string{"codex", "claude"} {
		t.Run(name, func(t *testing.T) {
			binding := &probe{}
			var listed atomic.Bool
			h := mcptransport.New(binding, map[string]ai.SendTool{"fixture": *hybrid.Policy{}.SendTool()})
			tools := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				r.Body.Close()
				r.Body = io.NopCloser(bytes.NewReader(data))
				var req struct{ Method string }
				if json.Unmarshal(data, &req) == nil && req.Method == "tools/list" && r.Header.Get("Authorization") == "Bearer fixture-grant" {
					listed.Store(true)
				}
				h.ServeHTTP(w, r)
			}))
			defer tools.Close()
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "synthetic endpoint", 400) }))
			defer model.Close()
			home := t.TempDir()
			spec := harness.Spec{Name: name, Command: name, MCP: map[string]harness.MCPService{"loom": {URL: tools.URL + "/mcp", Tools: []string{"send_message"}}},
				Env: []string{"HOME=" + home, "CODEX_HOME=" + home, "CLAUDE_CONFIG_DIR=" + home, "OPENAI_API_KEY=", "CODEX_API_KEY=", "ANTHROPIC_API_KEY=test-only", "ANTHROPIC_AUTH_TOKEN=", "ANTHROPIC_BASE_URL=" + model.URL, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost"}}
			create := claude.New
			if cmd := os.Getenv("LOOM_TEST_CLAUDE_BIN"); name == "claude" && cmd != "" {
				spec.Command = cmd
			}
			if name == "codex" {
				create = codex.New
				spec.ExtraArgs = []string{"-c", `model_provider="mock"`, "-c", `model_providers.mock={name="mock",base_url="` + model.URL + `/v1",wire_api="responses",request_max_retries=0,stream_max_retries=0}`}
			}
			p, err := create(spec)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			conv, err := p.Open(ctx, harness.OpenOptions{Cwd: t.TempDir(), MemberGrant: "fixture-grant", Tools: []string{"loom.send_message"}})
			if err != nil {
				t.Fatal(err)
			}
			defer conv.Close()
			if name == "claude" {
				_, err = conv.Turn(ctx, harness.TurnRequest{Prompt: "Local transport test."})
			}
			if !listed.Load() {
				t.Fatalf("MCP not initialized: requests=%d err=%v", binding.authenticated.Load(), err)
			}
		})
	}
}
