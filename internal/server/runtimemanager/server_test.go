package runtimemanager

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"loom/internal/api/execution"
)

func TestOfflineAndLostClient(t *testing.T) {
	e := New("build", "secret")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "offline", Prompt: "offline"}, protocol.Stream{}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(e)
	defer srv.Close()
	connected := make(chan struct{})
	e.OnConnect(func() { close(connected) })
	c, _, err := websocket.Dial(ctx, srv.URL+"/v1/runtime", &websocket.DialOptions{HTTPClient: srv.Client(), HTTPHeader: map[string][]string{"Authorization": {"Bearer secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	socket := protocol.Connect(ctx, c)
	defer socket.Shutdown()
	if err := socket.Send(protocol.Frame{Kind: "register", Runtime: e.name, Instance: "one", Harnesses: []protocol.HarnessInfo{{Name: "local"}}}); err != nil {
		t.Fatal(err)
	}
	if err := socket.SendReports(e.name, "one", nil); err != nil {
		t.Fatal(err)
	}
	if f, err := socket.Receive(); err != nil || f.Kind != "sync" || !f.Ready {
		t.Fatal(f, err)
	}
	<-connected
	if _, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "stale", Generation: e.Machine().Generation + 1}, protocol.Stream{}); err == nil {
		t.Fatal("accepted stale generation")
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "lost", Harness: "local", Prompt: "lost"}, protocol.Stream{})
		done <- err
	}()
	f, err := socket.Receive()
	job, de := f.DecodeInput()
	if err != nil || de != nil || job.Prompt != "lost" {
		t.Fatal(f, err)
	}

	socket.Shutdown()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "disconnected") {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.active[job.ID]; ok {
		t.Fatal("lost task still active")
	}
}

func TestOwnershipAfterServerRestart(t *testing.T) {
	home := t.TempDir()
	e := New("dev", "token")
	if e.Bind(home) != nil || !e.claim("A") || !e.claim("B") {
		t.Fatal("failed to claim")
	}
	e = New("dev", "token")
	if e.Bind(home) != nil || e.claim("A") || !e.claim("B") {
		t.Fatal("old instance recovered")
	}
}

func TestExchangePreviewAndAppend(t *testing.T) {
	var text, delivered, unknown, rejected string
	x := newExchange(protocol.Stream{
		OnText:      func(s string) { text += s },
		OnDelivered: func(m protocol.Supplement) { delivered += m.ID },
		OnRejected:  func(id, _ string) { rejected += id },
		OnUnknown:   func(id string) { unknown += id },
	})
	for _, i := range []int{0, 0, 2, 1} {
		x.preview(protocol.Message("r", "delta", i, "x", nil))
	}
	if text != "x" {
		t.Fatal(text)
	}
	for _, id := range []string{"a", "a", "b", "c"} {
		if _, err := x.append("r", protocol.Supplement{ID: id, Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []protocol.Frame{protocol.Status("r", 1, "delivered"), protocol.Status("r", 1, "delivered"), protocol.Status("r", 2, "unknown")} {
		if err := x.status(f); err != nil {
			t.Fatal(err)
		}
	}
	x.closeInputs()
	if delivered != "a" || unknown != "bc" || rejected != "" {
		t.Fatal(delivered, unknown, rejected)
	}
}

func TestIncompleteRegistrationAndCrossingAppend(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	e := New("test", "secret")
	server := httptest.NewServer(e)
	defer server.Close()
	registered := make(chan int, 2)
	e.Reconcile = func(reports []protocol.Frame) ([]protocol.Frame, error) { registered <- len(reports); return nil, nil }
	connect := func() *protocol.Socket {
		c, _, err := websocket.Dial(ctx, server.URL+"/v1/runtime", &websocket.DialOptions{HTTPHeader: map[string][]string{"Authorization": {"Bearer secret"}}})
		if err != nil {
			t.Fatal(err)
		}
		s := protocol.Connect(ctx, c)
		if err := s.Send(protocol.Frame{Kind: "register", Runtime: "test", Instance: "boot", Harnesses: []protocol.HarnessInfo{{Name: "h"}}}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	bad := connect()
	defer bad.Shutdown()
	for _, n := range []int{0, 2} {
		if err := bad.Send(protocol.Frame{Kind: "register", Runtime: "test", Instance: "boot", Page: &n, Last: n == 2, Reports: []protocol.Frame{protocol.Status("x", 0, "queued")}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := bad.Receive(); err == nil || e.Machine().Online || len(registered) != 0 {
		t.Fatal("partial registration opened scheduling")
	}
	s := connect()
	defer s.Shutdown()
	if err := s.SendReports("test", "boot", nil); err != nil {
		t.Fatal(err)
	}
	receive := func() protocol.Frame {
		f, err := s.Receive()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if f := receive(); !f.Ready || <-registered != 0 {
		t.Fatal(f)
	}
	updates := make(chan protocol.Supplement, 1)
	rejected := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, protocol.ExecutionRequest{ID: "q", Harness: "h", Prompt: "original"}, protocol.Stream{Steer: updates, OnRejected: func(id, reason string) { rejected <- id + ":" + reason }})
		done <- err
	}()
	if f := receive(); f.ID != "q" || *f.Index != 0 {
		t.Fatal(f)
	}
	if err := s.Send(protocol.Status("q", 0, "delivered")); err != nil {
		t.Fatal(err)
	}
	updates <- protocol.Supplement{ID: "m", Text: "more", Index: 1}
	first := receive()
	if err := s.Send(protocol.End("q", 0, &protocol.Result{Text: "answer"}, "", false)); err != nil {
		t.Fatal(err)
	}
	query := receive()
	if *first.Index != 1 || *query.Index != 1 || query.ID != first.ID || query.Content[0].Text != "more" {
		t.Fatal(first, query)
	}
	f := protocol.Status("q", 1, "rejected")
	f.ErrorCode = "input_closed"
	if err := s.Send(f); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-rejected:
		if got != "m:input_closed" {
			t.Fatal(got)
		}
	default:
		t.Fatal("terminal bypassed append check")
	}
}
