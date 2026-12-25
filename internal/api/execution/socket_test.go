package protocol

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"loom/internal/api/resource"
)

// Freeze the writer to model a fully stalled network. Large frames may
// block their own producers but cannot consume the control reserve.
func TestStalledWriterControlReserve(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := newSocket(ctx, nil, cancel)
	payload := strings.Repeat("x", 1<<20)
	for i := 0; i < cap(s.bulk); i++ {
		if err := s.Send(Frame{Kind: "execute", Request: &ExecutionRequest{Prompt: payload}}); err != nil {
			t.Fatal(err)
		}
	}
	blocked := make(chan error, 1)
	go func() { blocked <- s.Send(Frame{Kind: "execute", Request: &ExecutionRequest{Prompt: "more"}}) }()
	start := time.Now()
	for _, k := range []string{"interrupt", "ack", "steer", "finished"} {
		if err := s.Send(Frame{Kind: k}); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.out) != cap(s.bulk)+4 {
		t.Fatal(len(s.out))
	}
	t.Logf("bulk=%d queued=%d control enqueue=%s", cap(s.bulk), len(s.out), time.Since(start))
	cancel()
	if err := <-blocked; err == nil {
		t.Fatal("accepted more data on a stalled connection")
	}
}

// Run separately from the fast suite. The remote reader deliberately stalls
// while one full default window of distinct 64 KiB prompts is submitted.
func BenchmarkSlowReader(b *testing.B) {
	for n := 0; n < b.N; n++ {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		release := make(chan struct{})
		done := make(chan error, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				done <- err
				return
			}
			defer conn.CloseNow()
			conn.SetReadLimit(1 << 20)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
			for i := 0; i <= resource.DefaultQueueLimit; i++ {
				var f Frame
				if err := wsjson.Read(ctx, conn, &f); err != nil {
					done <- err
					return
				}
				if (i < resource.DefaultQueueLimit && (f.Request == nil || len(f.Request.Prompt) != 65536)) || (i == resource.DefaultQueueLimit && f.Kind != "interrupt") {
					done <- errors.New("unexpected order or truncated prompt")
					return
				}
				time.Sleep(time.Millisecond)
			}
			done <- nil
		}))
		conn, _, err := websocket.Dial(ctx, server.URL, nil)
		if err != nil {
			cancel()
			server.Close()
			b.Fatal(err)
		}
		socket := Connect(ctx, conn)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < resource.DefaultQueueLimit; i++ {
			err = socket.Send(Frame{Kind: "execute", Request: &ExecutionRequest{Prompt: strings.Repeat("x", 65536)}})
			if err != nil {
				break
			}
		}
		runtime.ReadMemStats(&after)
		start := time.Now()
		if err == nil {
			err = socket.Send(Frame{Kind: "interrupt", ID: "test"})
		}
		b.ReportMetric(float64(time.Since(start).Nanoseconds()), "ns/enqueue")
		b.ReportMetric(float64(len(socket.out)), "queued-frames")
		b.ReportMetric((float64(after.HeapAlloc)-float64(before.HeapAlloc))/(1<<20), "MiB-heap-delta")
		close(release)
		if err == nil {
			select {
			case err = <-done:
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		b.ReportMetric(float64(time.Since(start).Milliseconds()), "ms/drain")
		socket.Shutdown()
		cancel()
		server.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}
