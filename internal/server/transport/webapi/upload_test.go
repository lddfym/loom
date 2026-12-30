package webapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	api "loom/internal/api/storage"
	"loom/internal/server/collaboration"
	"loom/internal/server/config"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/interaction/standard"
	"loom/internal/server/store"
	"loom/internal/storage"
)

func TestUploadScope(t *testing.T) {
	const key = "test-key"
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DefaultAgent: "a", DefaultProvider: "fake", DefaultWorkflow: "default", Agents: []config.AgentSpec{{Name: "a", Model: "demo"}}}
	eng := collaboration.New(t.Context(), cfg, st, map[string]protocol.Executor{"fake": blockingProvider{}}, knowledge.NewWorkflows(""), recent.Policy{}, standard.Policy{})
	defer eng.Close()
	s := server{ctx: t.Context(), engine: eng, store: storageAccess{key: key, base: "https://storage.invalid", sameOrigin: true}}
	files, err := storage.Open(t.TempDir(), key, "", 4096, 4096)
	if err != nil {
		t.Fatal(err)
	}
	newGroup := func() *collaboration.Session {
		p, err := eng.NewSession(t.Context(), collaboration.NewSessionOptions{Cwd: ".", Agent: "a", Provider: "fake"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, b := newGroup(), newGroup()
	ticket, err := s.storageGrant(request{ID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	grant := ticket.(map[string]string)
	send := func(url string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", "demo.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("demo")); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", url, &body)
		req.Header.Set("Authorization", "Bearer "+grant["token"])
		req.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		files.ServeHTTP(w, req)
		return w
	}
	if w := send(strings.Replace(grant["url"], a.ID, b.ID, 1)); w.Code != 401 {
		t.Fatalf("changed upload scope: %d", w.Code)
	}
	w := send(grant["url"])
	var file upload
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &file) != nil || file.Receipt == "" {
		t.Fatal(w.Code, w.Body)
	}
	valid := request{ID: a.ID, Artifacts: []upload{file}}
	if ids, err := s.verifyUploads(valid); err != nil || len(ids) != 1 || ids[0] != file.ID {
		t.Fatal(ids, err)
	}
	expired := api.Grant(key, api.UploadReceipt(a.ID+"."+a.HumanID, file.ID), time.Now().Add(-time.Minute))
	for _, bad := range []request{
		{ID: b.ID, Artifacts: []upload{file}},
		{ID: a.ID, Artifacts: []upload{{ID: file.ID}}},
		{ID: a.ID, Artifacts: []upload{{ID: file.ID, Receipt: expired}}},
		{ID: a.ID, Artifacts: []upload{{ID: strings.Repeat("0", 32), Receipt: file.Receipt}}},
		{ID: a.ID, Artifacts: []upload{file, file}},
	} {
		bad.Text = "bad"
		if _, err := s.action("ask", bad); err == nil {
			t.Fatal("accepted invalid attachment")
		}
	}
	for _, g := range []*collaboration.Session{a, b} {
		p, err := eng.GetSession(g.ID)
		if err != nil || len(p.History) != 0 {
			t.Fatal("invalid upload reached Messaging", err)
		}
	}
}
