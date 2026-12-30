package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"loom/internal/api/execution"
	api "loom/internal/api/storage"
	"loom/internal/runtime/recorder"
	"loom/internal/runtime/storageclient"
)

func openTest(t *testing.T, dir string) *Service {
	t.Helper()
	s, err := Open(dir, "secret", "http://localhost:7331", 1<<20, 7)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func row(id string, n uint64) api.Record {
	return api.Record{ID: api.RecordID{StreamID: id, Seq: n}, ObservedAt: time.Unix(500, 0).UTC(), Meta: json.RawMessage("{}"), Direction: "output", Data: json.RawMessage(`{"text":"x"}`)}
}
func TestAppendRecoverAndExpire(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir)
	b := api.Batch{Group: "old", Created: time.Unix(1, 0).UTC(), Records: []api.Record{row("exec-A", 10), row("exec-A", 2), row("exec-A-2", 1)}, Last: []api.RecordID{{StreamID: "exec-A", Seq: 10}}}
	for i := 0; i < 2; i++ {
		if code, _ := s.records.append(b); code != 200 {
			t.Fatal(code)
		}
	}
	s = openTest(t, dir)
	if len(s.records.groups["old"].files) != 1 || s.records.streams["exec-A"].complete() != false || s.records.streams["exec-A-2"].complete() != nil {
		t.Fatal("idempotency or gaps")
	}
	code, page := s.records.query(httptest.NewRequest("GET", "/v1/records?stream=exec-A", nil))
	rows := page.(map[string]any)["records"].([]api.Record)
	if code != 200 || len(rows) != 2 || rows[0].ID.Seq != 2 || rows[1].ID.Seq != 10 {
		t.Fatal(page)
	}
	b.Records = []api.Record{row("exec-A", 11)}
	if code, _ := s.records.append(b); code != 409 {
		t.Fatal(code)
	}
	b.Records = []api.Record{row("exec-A", 1), row("exec-A", 2)}
	b.Records[1].Direction = "input"
	if code, _ := s.records.append(b); code != 409 || len(s.records.streams["exec-A"].rows) != 2 {
		t.Fatal("partial conflict")
	}
	b.Records = nil
	for i := uint64(1); i <= 10; i++ {
		b.Records = append(b.Records, row("exec-A", i))
	}
	if code, _ := s.records.append(b); code != 200 || s.records.streams["exec-A"].complete() != true {
		t.Fatal(code)
	}
	s.records.quota = s.records.used
	if s.records.makeSpace(1, "new") == nil {
		t.Fatal("active sibling evicted")
	}
	b.Last = []api.RecordID{{StreamID: "exec-A-2", Seq: 1}}
	s.records.quota = 1 << 20
	if code, _ := s.records.append(b); code != 200 {
		t.Fatal(code)
	}
	s.records.quota = s.records.used
	if err := s.records.makeSpace(1, "new"); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir)
	if code, _ := s.records.append(b); code != 410 {
		t.Fatal(code)
	}
}
func TestDirectUploadDownloadAndLRU(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir)
	srv := httptest.NewServer(s)
	defer srv.Close()
	c, err := storageclient.New(srv.URL, api.RuntimeKey("secret"))
	if err != nil {
		t.Fatal(err)
	}
	upload := func(text string) string {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, _ := form.CreateFormFile("file", "a.txt")
		io.WriteString(part, text)
		form.Close()
		r := httptest.NewRequest("POST", "/v1/artifacts", &body)
		r.Header.Set("Authorization", "Bearer "+api.Grant("secret", "POST /v1/artifacts", time.Now().Add(time.Minute)))
		r.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var a api.Artifact
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return a.ID
	}
	a, b := upload("ab"), upload("cd")
	if _, err := c.Download(t.Context(), a, t.TempDir(), api.RuntimeKey("secret")); err == nil {
		t.Fatal("record writer could read files")
	}
	path, err := c.Download(t.Context(), a, t.TempDir(), api.Grant("secret", "GET /v1/artifacts/"+a+"/content", time.Now().Add(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "ab" {
		t.Fatal(path)
	}
	upload("xyzz")
	s = openTest(t, dir)
	if s.files.items[b].State != "expired" {
		t.Fatal("LRU failed")
	}
	if _, err = c.Download(t.Context(), b, t.TempDir(), api.Grant("secret", "GET /v1/artifacts/"+b+"/content", time.Now().Add(time.Minute))); err == nil {
		t.Fatal("read expired file")
	}
}
func TestRecorderToHTTPReplay(t *testing.T) {
	s := openTest(t, t.TempDir())
	srv := httptest.NewServer(s)
	defer srv.Close()
	c, err := storageclient.New(srv.URL, api.RuntimeKey("secret"))
	if err != nil {
		t.Fatal(err)
	}
	m := &protocol.RecordMeta{Group: "session", Created: time.Now().Format(time.RFC3339Nano), First: json.RawMessage(`{"first":true}`), Next: json.RawMessage("{}")}
	for _, id := range []string{"E1", "E2"} {
		r := recorder.New(c, id, m)
		r.Input("ask", "")
		r.Output(json.RawMessage(`{"type":"tool_use","input":{"token":"PRIVATE","file":"example"}}`))
		r.Input("steer", "")
		r.Finish(&protocol.Result{Text: "reply"}, protocol.ExecutionRequest{Harness: "test", Model: "m", Effort: "high", Cwd: "/work/api"}, nil)
		r.Input("late", "")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for _, id := range []string{"E1", "E2"} {
		path := "/v1/records?stream=" + id
		token := api.Grant("secret", "GET "+path, time.Now().Add(time.Minute))
		for deadline := time.Now().Add(3 * time.Second); ; {
			req, _ := http.NewRequest("GET", srv.URL+path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var page struct {
				Complete bool
				Records  []api.Record
			}
			err = json.NewDecoder(resp.Body).Decode(&page)
			resp.Body.Close()
			if time.Now().After(deadline) || err != nil {
				t.Fatal(resp.Status, err)
			}
			if !page.Complete {
				time.Sleep(time.Millisecond)
				continue
			}
			if len(page.Records) != 4 || !bytes.Contains(page.Records[3].Data, []byte(`"cwd":"/work/api"`)) || string(page.Records[0].Meta) != string(m.First) || string(page.Records[2].Meta) != "{}" || page.Records[2].Direction != "input" || bytes.Contains(page.Records[1].Data, []byte("PRIVATE")) || !bytes.Contains(page.Records[1].Data, []byte("example")) {
				t.Fatal(page)
			}
			break
		}
	}
}
func TestPublishMCP(t *testing.T) {
	s := openTest(t, t.TempDir())
	srv := httptest.NewServer(s)
	defer srv.Close()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("report", []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	var req, out bytes.Buffer
	for i, path := range []string{"../report", "report"} {
		json.NewEncoder(&req).Encode(map[string]any{"id": i, "method": "tools/call", "params": map[string]any{"name": "publish_file", "arguments": map[string]string{"path": path}}})
	}
	if err := ServePublisher(&req, &out, srv.URL, api.Grant("secret", "POST /v1/artifacts", time.Now().Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	for i := 0; i < 2; i++ {
		var res struct {
			Result struct {
				IsError           bool
				StructuredContent struct {
					ID string `json:"artifact_id"`
				}
			}
		}
		if err := dec.Decode(&res); err != nil || res.Result.IsError != (i == 0) || i == 1 && res.Result.StructuredContent.ID == "" {
			t.Fatal(i, res, err)
		}
	}
}
