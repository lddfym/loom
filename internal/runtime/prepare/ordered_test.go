package prepare

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"loom/internal/api/execution"
	"loom/internal/runtime/storageclient"
)

func TestOrderedFileInput(t *testing.T) {
	id := strings.Repeat("a", 32)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer allowed" {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte("content"))
	}))
	defer server.Close()
	client, err := storageclient.New(server.URL, "local")
	if err != nil {
		t.Fatal(err)
	}
	frame := protocol.Input(protocol.ExecutionRequest{ID: "turn", Harness: "demo", Cwd: t.TempDir(), ReadGrants: map[string]string{id: "allowed"}})
	frame.Content = []protocol.Block{{Type: "text", Text: "left"}, {Type: "artifact", Artifact: id}, {Type: "text", Text: "middle"}, {Type: "artifact", Artifact: id}, {Type: "text", Text: "right"}}
	task, err := frame.DecodeInput()
	if err != nil {
		t.Fatal(err)
	}
	cleanup, err := Files(t.Context(), &task, client)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if files, err := os.ReadDir(task.Cwd); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
	if !strings.HasPrefix(task.Prompt, "left") || !strings.HasSuffix(task.Prompt, "right") || strings.Count(task.Prompt, id) != 2 || strings.Index(task.Prompt, id) > strings.Index(task.Prompt, "middle") || strings.LastIndex(task.Prompt, id) < strings.Index(task.Prompt, "middle") || task.ReadGrants != nil {
		t.Fatal(task.Prompt)
	}
	frame.Content[3].Artifact = strings.Repeat("b", 32)
	task, err = frame.DecodeInput()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Files(t.Context(), &task, client); err == nil {
		t.Fatal("accepted a substituted file")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one authorized download per run, got %d", calls.Load())
	}
	if files, err := os.ReadDir(task.Cwd); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}
