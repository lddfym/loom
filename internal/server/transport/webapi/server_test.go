package webapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration"
	"loom/internal/server/config"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/interaction/standard"
	"loom/internal/server/store"
	"loom/internal/server/transport/http"
)

func (s *server) handler() http.Handler {
	return httptransport.Routes(s.host, func() string { return s.access.origin }, http.HandlerFunc(s.serveAPI), nil)
}

func TestLoopbackBoundary(t *testing.T) {
	s := &server{host: "127.0.0.1:7331"}
	handler := s.handler()
	for _, test := range []struct {
		host, origin, path, header string
		code                       int
	}{
		{s.host, "", "/", "", 404},
		{s.host, "", "/api/auth", "1", 204},
		{"other.example", "", "/api/auth", "1", 403},
		{s.host, "https://other.example", "/api/state", "1", 403},
		{s.host, "", "/api/ask", "", 403},
	} {
		r := httptest.NewRequest("POST", "http://"+test.host+test.path, strings.NewReader("{}"))
		r.Header.Set("Origin", test.origin)
		r.Header.Set("X-Loom", test.header)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != test.code {
			t.Errorf("%+v: %d", test, w.Code)
		}
	}
}

type blockingProvider struct{ started chan string }

func (blockingProvider) ConfigureMachine(resource.Settings) {}
func (blockingProvider) Machine() resource.Machine {
	return resource.Machine{Online: true, Harnesses: []resource.Harness{{Name: "fake", QueueLimit: 256, Primary: true}}}
}
func (p blockingProvider) Execute(ctx context.Context, task protocol.ExecutionRequest, stream protocol.Stream) (*protocol.Result, error) {
	if err := stream.OnStarted(); err != nil {
		return nil, err
	}
	stream.OnState("running", true)
	stream.OnText("partial")
	p.started <- task.Prompt
	select {
	case <-ctx.Done():
	case text := <-stream.Steer:
		stream.OnDelivered(text)
		<-ctx.Done()
	}
	return nil, ctx.Err()
}

func TestWebParallelRefreshCancel(t *testing.T) {
	home := t.TempDir()
	st, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DefaultAgent: "a", DefaultProvider: "fake", DefaultWorkflow: "default",
		Agents: []config.AgentSpec{{Name: "a", Model: "demo"}, {Name: "b", Provider: "fake"}},
	}
	started := make(chan string, 2)
	eng := collaboration.New(context.Background(), cfg, st, map[string]protocol.Executor{"fake": blockingProvider{started: started}}, knowledge.NewWorkflows(""), recent.Policy{}, standard.Policy{})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := server{engine: eng, host: "127.0.0.1:7331", ctx: ctx}
	defer s.engine.Close()
	handler := s.handler()
	post := func(action, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "http://"+s.host+"/api/"+action, strings.NewReader(body))
		r.Header.Set("X-Loom", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", action, w.Code, w.Body)
		}
		return w.Body.String()
	}
	var sess collaboration.Session
	if err := json.Unmarshal([]byte(post("new", `{"cwd":".","provider":"fake","harness":"fake","effort":"high"}`, 200)), &sess); err != nil {
		t.Fatal(err)
	}
	if a := sess.Agents["a"]; a.Harness != "fake" || a.Model != "demo" || a.Effort != "high" {
		t.Fatalf("new session lost initial selections: %+v", a)
	}
	post("member", `{"id":"`+sess.ID+`","agent":"b","member":{"cwd":".","provider":"fake"}}`, 200)
	input := `{"id":"` + sess.ID + `","text":"@a task1\n@b task2"}`
	post("ask", input, 200)
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	post("delete", input, 400)
	state := post("state", input, 200)
	var view workspace
	if err := json.Unmarshal([]byte(state), &view); err != nil || len(view.Session.Executions) != 2 || view.Run.Agents["a"].Text != "partial" || view.Run.Agents["b"].State != "running" {
		t.Fatal(state)
	}
	ctrl := `{"id":"` + sess.ID + `","executionID":"` + s.engine.Snapshot(sess.ID).Agents["a"].ID + `","text":"check the diff"}`
	post("ask", ctrl, 200)
	for !strings.Contains(post("state", input, 200), `"index":1`) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	post("interrupt", ctrl, 200)
	for s.engine.Snapshot(sess.ID).Agents["a"].State != "cancelled" {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	if s.engine.Snapshot(sess.ID).Agents["b"].State != "running" {
		t.Fatal("peer stopped")
	}
	post("stop", input, 200)
	for s.engine.Active(sess.ID) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	state = post("state", input, 200)
	if err := json.Unmarshal([]byte(state), &view); err != nil || view.Run.Active || view.Session.Executions[0].State != "cancelled" || view.Session.Executions[1].State != "cancelled" {
		t.Fatal(state)
	}
}

func TestServerWithoutRuntime(t *testing.T) {
	home := t.TempDir()
	cfg, err := config.LoadServer(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	eng := collaboration.New(context.Background(), cfg, st, nil, knowledge.NewWorkflows(cfg.Paths.Workflows), recent.Policy{}, standard.Policy{})

	srv := &server{engine: eng, ctx: context.Background()}
	defer srv.engine.Close()
	machines, err := srv.action("machines", request{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(machines)
	if err != nil || string(b) != "[]" {
		t.Fatalf("expected empty list, got %s: %v", b, err)
	}
	created, err := srv.action("new", request{})
	if err != nil {
		t.Fatal(err)
	}
	id := created.(*collaboration.Session).ID
	if _, err := srv.action("ask", request{ID: id, Text: "hello"}); err != nil || !srv.engine.Active(id) {
		t.Fatal(err)
	}
}

func TestStorageSameOrigin(t *testing.T) {
	const base = "http://127.0.0.1:7332"
	t.Setenv("LOOM_STORAGE_URL", base)
	t.Setenv("LOOM_STORAGE_TOKEN", "test")
	for mode, want := range map[string]string{"": base, "1": ""} {
		t.Setenv("LOOM_STORAGE_SAME_ORIGIN", mode)
		s, err := readStorage()
		if err != nil || s.base != base || s.webBase() != want {
			t.Fatal(mode, err)
		}
	}
}
