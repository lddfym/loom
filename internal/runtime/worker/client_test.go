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

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
	"loom/internal/runtime/prepare"
	"loom/internal/server/runtimemanager"
)

type fake struct {
	harness.Runner
	opened  chan harness.OpenOptions
	release chan struct{}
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
func (t *localTurn) Turn(ctx context.Context, r harness.TurnRequest) (*protocol.Result, error) {
	if r.OnReady != nil {
		r.OnReady()
	}
	if r.Prompt == "offline" {
		select {
		case <-ctx.Done():
			close(t.f.stopped)
			return nil, ctx.Err()
		case <-t.f.release:
		}
	}
	if r.Prompt == "wait" {
		<-ctx.Done()
		close(t.f.stopped)
		return nil, ctx.Err()
	}
	if r.Prompt == "fail" {
		return nil, errors.New("local CLI failed")
	}
	if r.OnTool != nil {
		r.OnTool(protocol.ToolEvent{Name: "read"})
	}
	r.OnText(r.Prompt)
	return &protocol.Result{Text: r.Prompt, Usage: protocol.Usage{InputTokens: 9}}, nil
}

func pair(t *testing.T) (*runtimemanager.Endpoint, *Client, *fake) {
	t.Helper()
	e := runtimemanager.New("build", "secret")
	srv := httptest.NewTLSServer(e)
	t.Cleanup(srv.Close)
	f := &fake{opened: make(chan harness.OpenOptions, 8), stopped: make(chan struct{})}
	c, err := New(srv.URL, e.Name(), "secret", t.TempDir(), "local", map[string]harness.Local{"local": {Adapter: f, Permission: "read-only", Tools: []string{"docs.read"}}})
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport

	return e, c, f
}

func runClient(t *testing.T, e *runtimemanager.Endpoint, c *Client) context.Context {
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
	task := protocol.ExecutionRequest{Cwd: ".", Harness: "local", Tools: []string{"docs.read"}, Model: "model", SystemPrompt: "role"}
	for i, msg := range []string{"hello", "again", "fail"} {
		var text, tool string
		task.ID = msg
		task.Prompt = msg
		res, err := e.Execute(ctx, task, protocol.Stream{OnText: func(s string) { text += s }, OnTool: func(e protocol.ToolEvent) { tool = e.Name }})
		if msg == "fail" {
			if err == nil || !strings.Contains(err.Error(), "local CLI failed") {
				t.Fatal(err)
			}
			return
		}
		if err != nil || res.Text != msg || res.Usage.InputTokens != 9 || res.NativeID != "native" || text != msg || tool != "" {
			t.Fatalf("%+v %v %s %s", res, err, text, tool)
		}
		task.ResumeID = res.NativeID
		o := <-f.opened
		if strings.Join(o.Tools, ",") != "docs.read" || o.Cwd != c.root || o.PermissionMode != "read-only" || o.Model != "model" || o.SystemPrompt != "role" || len(o.Env) > 0 || (i == 1 && o.ResumeID != "native") {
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
		_, err := e.Execute(turn, protocol.ExecutionRequest{Cwd: ".", ID: "wait", Harness: "local", Prompt: "wait"}, protocol.Stream{})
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
	if res, err := e.Execute(ctx, protocol.ExecutionRequest{Cwd: ".", ID: "next", Harness: "local", Prompt: "next"}, protocol.Stream{}); err != nil || res.Text != "next" {
		t.Fatal(res, err)
	}
}

func TestAuthenticationAndStaleTasks(t *testing.T) {
	_, c, f := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.token = "wrong"
	if err := c.Run(ctx); !errors.Is(err, errAuth) {
		t.Fatal(err)
	}
	if _, err := New("http://example.org", "box", "secret", t.TempDir(), "local", map[string]harness.Local{"local": {Adapter: f}}); err == nil {
		t.Fatal("insecure URL accepted")
	}
}

func (f *fake) Capabilities() resource.Capabilities { return resource.Capabilities{NativeResume: true} }
func (f *fake) Models() []string                    { return []string{"test-model"} }

func TestMachineAndWorkspace(t *testing.T) {
	e, c, f := pair(t)
	root := t.TempDir()
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	c.root = root

	ctx := runClient(t, e, c)
	if err := os.Symlink(child, filepath.Join(root, "alias")); err != nil {
		t.Skip(err)
	}
	var resolved string
	stream := protocol.Stream{OnWorkspace: func(dir string) { resolved = dir }, OnStarted: func() error {
		if resolved != child {
			return errors.New("missing resolved path before running")
		}
		return nil
	}}
	if _, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "test", Prompt: "test", Harness: "local", Cwd: "alias"}, stream); err != nil {
		t.Fatal(err)
	}
	if o := <-f.opened; o.Cwd != child || o.PermissionMode != "read-only" {
		t.Fatal(o)
	}
	if m := e.Machine(); m.WorkspaceRoot != root || !m.Online || len(m.Harnesses) != 1 || m.Harnesses[0].QueueLimit != resource.DefaultQueueLimit || m.Harnesses[0].Name != "local" || strings.Join(m.Harnesses[0].Tools, ",") != "docs.read" {
		t.Fatal(m)
	}
	resolved = ""
	if _, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "outside", Harness: "local", Cwd: t.TempDir()}, stream); err == nil || resolved != "" {
		t.Fatal("out-of-root path accepted or reported", resolved, err)
	}
	if _, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "absolute", Harness: "local", Cwd: child}, stream); err != nil || resolved != child {
		t.Fatal("absolute path not resolved", resolved, err)
	}
	if _, err := prepare.Workspace(root, ".."); err == nil {
		t.Fatal("escaped runtime root")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err == nil {
		if _, err := prepare.Workspace(root, "link"); err == nil {
			t.Fatal("symlink escaped runtime root")
		}
	}
}

func TestReconnectReportsUnacknowledgedOutcome(t *testing.T) {
	e, c, adapter := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	c.start(ctx)
	defer func() { cancel(); c.wg.Wait() }()
	connected := make(chan struct{}, 1)
	e.OnConnect(func() { connected <- struct{}{} })
	connect := func() func() {
		child, stop := context.WithCancel(ctx)
		exited := make(chan struct{})
		go func() { defer close(exited); _ = c.connect(child) }()
		select {
		case <-connected:
		case <-ctx.Done():
			t.Fatal("no registration")
		}
		return func() {
			stop()
			<-exited
			for e.Machine().Online && ctx.Err() == nil {
				time.Sleep(time.Millisecond)
			}
		}
	}
	first := connect()
	task := protocol.ExecutionRequest{Cwd: ".", ID: "lost-ack", Harness: "local", Prompt: "answer"}
	if _, err := e.Execute(ctx, task, protocol.Stream{}); err != nil {
		first()
		t.Fatal(err)
	}
	first()
	second := connect()
	f, ok := e.Receipt(task.ID)
	if !ok || f.ResolvedCwd != c.root || len(f.Content) != 1 || f.Content[0].Text != "answer" {
		second()
		t.Fatal(f)
	}
	if _, err := e.Execute(ctx, task, protocol.Stream{}); err != nil {
		second()
		t.Fatal(err)
	}
	e.Acknowledge(task.ID)
	for ctx.Err() == nil {
		c.mu.Lock()
		count := len(c.receipts)
		c.mu.Unlock()
		if count == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := e.Execute(ctx, task, protocol.Stream{}); err == nil || !strings.Contains(err.Error(), "already acknowledged") {
		second()
		t.Fatalf("acknowledged work submitted again: %v", err)
	}
	second()
	if ctx.Err() != nil || len(adapter.opened) != 1 {
		t.Fatal("replayed or unacknowledged execution", ctx.Err(), len(adapter.opened))
	}
}

func TestOfflineTurnSurvivesAndReplaysReceipt(t *testing.T) {
	e, c, f := pair(t)
	f.release = make(chan struct{})
	e.Reconcile = func(reports []protocol.Frame) ([]protocol.Frame, error) {
		for _, r := range reports {
			if r.Kind == "status" && r.ID == "two" {
				return []protocol.Frame{{Kind: "interrupt", ID: r.ID}}, nil
			}
		}
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	c.start(ctx)
	defer c.wg.Wait()
	defer cancel()
	connected := make(chan struct{}, 3)
	e.OnConnect(func() { connected <- struct{}{} })
	socket, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- c.connect(socket) }()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	failed := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "one", Harness: "local", Cwd: ".", Prompt: "offline"}, protocol.Stream{})
		failed <- err
	}()
	select {
	case <-f.opened:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	queued := make(chan struct{}, 1)
	second := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "two", Harness: "local", Cwd: ".", Prompt: "do not run"}, protocol.Stream{OnState: func(v string, _ bool) {
			if v == "queued" {
				queued <- struct{}{}
			}
		}})
		second <- err
	}()
	select {
	case <-queued:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	<-done
	if err := <-second; !errors.Is(err, protocol.ErrUnknown) {
		t.Fatal(err)
	}
	if err := <-failed; err == nil {
		t.Fatal("missing disconnect")
	}
	close(f.release)
	for {
		c.mu.Lock()
		_, ok := c.receipts["one"]
		c.mu.Unlock()
		if ok {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-f.stopped:
			t.Fatal("disconnected turn was cancelled")
		case <-time.After(time.Millisecond):
		}
	}
	go func() { done <- c.connect(ctx) }()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r, ok := e.Receipt("one")
	if !ok || len(r.Content) != 1 || r.Content[0].Text != "offline" || len(f.opened) > 0 {
		t.Fatalf("missing or replayed: %+v", r)
	}
	for {
		if two, ok := e.Receipt("two"); ok {
			if two.State != "cancelled" || len(f.opened) != 0 {
				t.Fatal("pending stop lost", two)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
}

// A single busy adapter keeps the second execution queued. It has no native
// steer capability, so the only correct delivery path is initial batching.
func TestQueuedAppendAcrossSocket(t *testing.T) {
	e, c, f := pair(t)
	f.release = make(chan struct{})
	ctx := runClient(t, e, c)
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "busy", Harness: "local", Cwd: ".", Prompt: "offline"}, protocol.Stream{})
		done <- err
	}()
	select {
	case <-f.opened:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	updates := make(chan protocol.Supplement, 2)
	var delivered []string
	result := make(chan error, 1)
	go func() {
		stream := protocol.Stream{Steer: updates, OnState: func(state string, _ bool) {
			if state == "queued" {
				msg := protocol.Supplement{ID: "m", Text: "more", Index: 1}
				updates <- msg
				updates <- msg
			}
		}, OnDelivered: func(m protocol.Supplement) { delivered = append(delivered, m.ID) }}
		res, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "queued", Harness: "local", Cwd: ".", Prompt: "first"}, stream)
		if err == nil && res.Text != "first\nmore" {
			err = errors.New("incorrect input: " + res.Text)
		}
		result <- err
	}()
	for {
		c.mu.Lock()
		x := c.routes["queued"]
		ready := x != nil && len(x.Reports()) == 2 && x.Reports()[1].State == "queued"
		c.mu.Unlock()
		if ready {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	close(f.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil || len(delivered) != 1 || delivered[0] != "m" {
		t.Fatal(err, delivered)
	}
	r, ok := e.Receipt("queued")
	if !ok || len(r.Reports) != 2 || r.Type != "output" || *r.Index != 1 {
		t.Fatal(r)
	}
	for _, s := range r.Reports {
		if s.State != "delivered" {
			t.Fatal(s)
		}
	}
}
