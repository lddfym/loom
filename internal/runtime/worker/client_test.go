package worker

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loom/internal/harness"
	"loom/internal/runtime"
	"loom/internal/runtime/registry"
)

type fake struct {
	harness.Runner
	opened  chan harness.OpenOptions
	stopped chan struct{}
}
type localTurn struct {
	harness.Conversation
	f *fake
}

func (f *fake) Open(_ context.Context, o harness.OpenOptions) (harness.Conversation, error) {
	f.opened <- o
	return &localTurn{f: f}, nil
}
func (t *localTurn) Close() error     { return nil }
func (t *localTurn) NativeID() string { return "native" }
func (t *localTurn) Turn(ctx context.Context, r harness.TurnRequest) (*runtime.Result, error) {
	if r.Prompt == "wait" {
		<-ctx.Done()
		close(t.f.stopped)
		return nil, ctx.Err()
	}
	if r.Prompt == "fail" {
		return nil, errors.New("local CLI failed")
	}
	r.OnTool(runtime.ToolEvent{Name: "read"})
	r.OnText(r.Prompt)
	return &runtime.Result{Text: r.Prompt, Usage: runtime.Usage{InputTokens: 9}}, nil
}

func pair(t *testing.T) (*registry.Endpoint, *Client, *fake) {
	t.Helper()
	e := registry.New("build", "secret")
	srv := httptest.NewTLSServer(e)
	t.Cleanup(srv.Close)
	f := &fake{opened: make(chan harness.OpenOptions, 8), stopped: make(chan struct{})}
	c, err := New(srv.URL, e.Name(), "secret", "/project", "local", map[string]Local{"local": {Adapter: f, Permission: "read-only", Tools: []string{"docs.read"}}})
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	c.heartbeat = 20 * time.Millisecond
	return e, c, f
}

func runClient(t *testing.T, e *registry.Endpoint, c *Client) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	connected := make(chan struct{})
	e.OnConnect(func() { close(connected) })
	go func() { done <- c.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal("runtime failed to connect")
	}
	return ctx
}

func TestOutboundTurnAndResume(t *testing.T) {
	e, c, f := pair(t)
	ctx := runClient(t, e, c)
	task := runtime.Task{Harness: "local", Tools: []string{"docs.read"}, Model: "model", SystemPrompt: "role"}
	for i, msg := range []string{"hello", "again", "fail"} {
		var text, tool string
		task.Prompt = msg
		res, err := e.Execute(ctx, task, runtime.Stream{OnText: func(s string) { text += s }, OnTool: func(e runtime.ToolEvent) { tool = e.Name }})
		if msg == "fail" {
			if err == nil || !strings.Contains(err.Error(), "local CLI failed") {
				t.Fatal(err)
			}
			return
		}
		if err != nil || res.Text != msg || res.Usage.InputTokens != 9 || res.NativeID != "native" || text != msg || tool != "read" {
			t.Fatalf("%+v %v %s %s", res, err, text, tool)
		}
		task.ResumeID = res.NativeID
		o := <-f.opened
		if strings.Join(o.Tools, ",") != "docs.read" || o.Cwd != "/project" || o.PermissionMode != "read-only" || o.Model != "model" || o.SystemPrompt != "role" || len(o.Env) > 0 || (i == 1 && o.ResumeID != "native") {
			t.Fatal(o)
		}
	}
}

func TestCancelReachesClientAndNextTurnWorks(t *testing.T) {
	e, c, f := pair(t)
	ctx := runClient(t, e, c)
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(turn, runtime.Task{Harness: "local", Prompt: "wait"}, runtime.Stream{})
		done <- err
	}()
	select {
	case <-f.opened:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-f.stopped:
	case <-ctx.Done():
		t.Fatal("CLI not stopped")
	}
	if res, err := e.Execute(ctx, runtime.Task{Harness: "local", Prompt: "next"}, runtime.Stream{}); err != nil || res.Text != "next" {
		t.Fatal(res, err)
	}
}

func TestAuthenticationAndStaleTasks(t *testing.T) {
	_, c, f := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.execute(ctx, runtime.Task{ID: "expired"}); !errors.Is(err, errEnded) || len(f.opened) != 0 {
		t.Fatal(err)
	}
	c.token = "wrong"
	if err := c.Run(ctx); !errors.Is(err, errAuth) {
		t.Fatal(err)
	}
	if _, err := New("http://example.org", "box", "secret", "/project", "local", map[string]Local{"local": {Adapter: f}}); err == nil {
		t.Fatal("insecure URL accepted")
	}
}

func (f *fake) Capabilities() runtime.Capabilities { return runtime.Capabilities{NativeResume: true} }
func (f *fake) Models() []string                   { return []string{"test-model"} }

func TestMachineAndWorkspace(t *testing.T) {
	e, c, f := pair(t)
	root := t.TempDir()
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	c.root = root

	ctx := runClient(t, e, c)
	if _, err := e.Execute(ctx, runtime.Task{Prompt: "test", Harness: "local", Cwd: "child"}, runtime.Stream{}); err != nil {
		t.Fatal(err)
	}
	if o := <-f.opened; o.Cwd != child || o.PermissionMode != "read-only" {
		t.Fatal(o)
	}
	if m := e.Machine(); !m.Online || len(m.Harnesses) != 1 || m.Harnesses[0].Name != "local" || strings.Join(m.Harnesses[0].Tools, ",") != "docs.read" {
		t.Fatal(m)
	}
	if _, err := workspace(root, ".."); err == nil {
		t.Fatal("escaped runtime root")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err == nil {
		if _, err := workspace(root, "link"); err == nil {
			t.Fatal("symlink escaped runtime root")
		}
	}
}
