package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"loom/internal/api/resource"
)

func TestInputWireAndSnapshot(t *testing.T) {
	task := ExecutionRequest{ID: "r", Harness: "codex", Cwd: ".", Model: "m", Effort: "high", Prompt: "hello", Artifacts: []string{"f"}, ResumeID: "n",
		Record: &RecordMeta{Group: "s", Created: "2026-12-28T00:00:00Z", First: json.RawMessage(`{"source":"loom","version":2}`), Next: json.RawMessage(`{}`)}}
	raw, err := json.Marshal(Input(task))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"execution_id"`, `"prompt"`, `"input_id"`, `"artifacts"`, `"input_indices"`} {
		if strings.Contains(string(raw), k) {
			t.Fatalf("unexpected %s in %s", k, raw)
		}
	}
	var f Frame
	if err = json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	got, err := f.DecodeInput()
	task.Content = []Block{{Type: "text", Text: "hello"}, {Type: "artifact", Artifact: "f"}}
	if err != nil || !reflect.DeepEqual(got, task) {
		t.Fatalf("%s: %+v %v", raw, got, err)
	}
	one := 1
	f.Index = &one
	if _, err := f.DecodeInput(); err == nil {
		t.Fatal("accepted second snapshot")
	}
	f = Message("r", "input", 1, "", []string{"f"})
	if _, err := f.DecodeInput(); err == nil {
		t.Fatal("accepted appended files")
	}
	f.Index = nil
	if _, err := f.DecodeInput(); err == nil {
		t.Fatal("missing index treated as zero")
	}
}

func TestTerminalWire(t *testing.T) {
	zero := Status("r", 0, "running")
	raw, _ := json.Marshal(zero)
	if !strings.Contains(string(raw), `"index":0`) || zero.Terminal() {
		t.Fatal(string(raw))
	}
	f := End("r", 2, &Result{}, "", false)
	raw, _ = json.Marshal(f)
	if !strings.Contains(string(raw), `"content":[]`) || !f.Terminal() || *f.Index != 2 {
		t.Fatal(string(raw))
	}
	for _, stop := range []bool{true, false} {
		f = End("r", 3, &Result{NativeID: "n", Text: "draft"}, "error", stop)
		raw, _ = json.Marshal(f)
		res, err := f.Outcome()
		if !f.Terminal() || f.Index != nil || strings.Contains(string(raw), "draft") || err == nil || res.NativeID != "n" {
			t.Fatal(string(raw))
		}
	}
}

func TestHarnessRegistration(t *testing.T) {
	h := resource.Harness{Name: "build", Primary: true, DefaultLimit: 2, IdleTimeout: time.Minute,
		QueueLimit: 8, Models: []string{"m"}, Profiles: map[string]resource.Model{"m": {Name: "model", Efforts: []string{"high"}}},
		Capabilities: resource.Capabilities{Steer: true, NativeResume: true}}
	raw, _ := json.Marshal(Frame{Kind: "register", Runtime: "dev", Instance: "a", Harnesses: []HarnessInfo{Describe(h)}})
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	got := f.Harnesses[0].Resource()
	if got.Limit != 2 || got.IdleTimeout != time.Minute || got.QueueLimit != 8 || !reflect.DeepEqual(h.Profiles, got.Profiles) || h.Capabilities != got.Capabilities {
		t.Fatal(string(raw), got)
	}
}
