package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"loom/internal/collaboration"
	"loom/internal/config"
	"loom/internal/knowledge"
	"loom/internal/runtime"
	"loom/internal/store"
)

func TestLoopbackBoundary(t *testing.T) {
	s := &server{host: "127.0.0.1:7331"}
	handler := s.handler()
	for _, test := range []struct {
		host, origin, path, header string
		code                       int
	}{
		{s.host, "", "/", "", 200},
		{"other.example", "", "/", "", 403},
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

func (blockingProvider) ConfigureMachine(runtime.Settings) {}
func (blockingProvider) Machine() runtime.Machine {
	return runtime.Machine{Online: true, Harnesses: []runtime.Harness{{Name: "fake", Primary: true}}}
}
func (p blockingProvider) Execute(ctx context.Context, task runtime.Task, stream runtime.Stream) (*runtime.Result, error) {
	stream.OnText("partial")
	p.started <- task.Prompt
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestWebParallelRefreshCancel(t *testing.T) {
	home := t.TempDir()
	st, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DefaultAgent: "a", DefaultProvider: "fake", DefaultWorkflow: "default",
		Agents: []config.AgentSpec{{Name: "a", Provider: "fake"}, {Name: "b", Provider: "fake"}},
	}
	started := make(chan string, 2)
	eng := collaboration.New(cfg, st, map[string]runtime.Executor{"fake": blockingProvider{started: started}}, knowledge.NewWorkflows(""))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := server{scheduler: collaboration.NewScheduler(ctx, eng), host: "127.0.0.1:7331", ctx: ctx}
	defer s.scheduler.Close()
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
	if err := json.Unmarshal([]byte(post("new", "{}", 200)), &sess); err != nil {
		t.Fatal(err)
	}
	input := `{"id":"` + sess.ID + `","text":"@a task1\n@b task2"}`
	post("ask", input, 200)
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	post("ask", input, 400)
	post("delete", input, 400)
	state := post("state", input, 200)
	if strings.Count(state, `"State":"running"`) != 2 || !strings.Contains(state, "partial") {
		t.Fatal(state)
	}
	post("stop", input, 200)
	for s.scheduler.Active(sess.ID) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	state = post("state", input, 200)
	if strings.Count(state, `"State":"stopped"`) != 2 || !strings.Contains(state, `"Active":false`) {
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
	eng := collaboration.New(cfg, st, nil, knowledge.NewWorkflows(cfg.Paths.Workflows))

	srv := &server{scheduler: collaboration.NewScheduler(context.Background(), eng), ctx: context.Background()}
	defer srv.scheduler.Close()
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
	if _, err := srv.action("ask", request{ID: id, Text: "hello"}); err == nil || !strings.Contains(err.Error(), "Runtime") {
		t.Fatal(err)
	}
}
