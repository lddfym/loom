package storageclient

import (
	"io"
	api "loom/internal/api/storage"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestRetryPreservesBatchAndDrainsOnStop(t *testing.T) {
	var mu sync.Mutex
	var attempts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		attempts = append(attempts, string(b))
		if len(attempts) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "writer")
	if err != nil {
		t.Fatal(err)
	}
	b := api.Batch{Group: "s", Created: time.Now(), Records: []api.Record{{ID: api.RecordID{StreamID: "exec-1", Seq: 1}}}}
	if !c.TryAppend(b) {
		t.Fatal("append rejected")
	}
	drain := c.Start()
	drain(4 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 || attempts[0] != attempts[1] || c.TryAppend(b) {
		t.Fatal("retry or shutdown failure")
	}
}
