package registry

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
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
	if err := socket.Send(protocol.Frame{Kind: "register", Machine: &resource.Machine{Harnesses: []resource.Harness{{Name: "local"}}}}); err != nil {
		t.Fatal(err)
	}
	if f, err := socket.Receive(); err != nil || f.Kind != "sync" {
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
	if err != nil || f.Request == nil || f.Request.Prompt != "lost" {
		t.Fatal(f, err)
	}
	job := f.Request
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
