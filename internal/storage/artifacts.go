package storage

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	api "loom/internal/api/storage"
)

type entry struct {
	api.Artifact
	metadata string
	used     time.Time
	readers  int
}
type artifacts struct {
	key         string
	mu          sync.Mutex
	dir         string
	quota, used int64
	items       map[string]*entry
}

func (a *artifacts) load() error {
	a.items = map[string]*entry{}
	files, err := filepath.Glob(filepath.Join(a.dir, "*.json"))
	if err != nil {
		return err
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		e := &entry{metadata: path}
		if err = json.Unmarshal(data, &e.Artifact); err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		e.used = info.ModTime()
		a.items[e.ID] = e
		if e.State == "ready" {
			a.used += e.Size
		}
	}
	return nil
}
func (a *artifacts) fit(n int64) error {
	if n+a.used <= a.quota {
		return nil
	}
	for n+a.used > a.quota*8/10 {
		var oldest *entry
		for _, e := range a.items {
			if e.State == "ready" && e.readers == 0 && (oldest == nil || e.used.Before(oldest.used)) {
				oldest = e
			}
		}
		if oldest == nil {
			break
		}
		tomb := oldest.Artifact
		tomb.State = "expired"
		data, _ := json.Marshal(tomb)
		path, err := commit(a.dir, ".tmp", data)
		if err != nil {
			return err
		}
		if err = os.Rename(path, oldest.metadata); err != nil {
			return err
		}
		oldest.State = tomb.State
		if err = os.Remove(filepath.Join(a.dir, oldest.ID)); err != nil {
			return err
		}
		a.used -= oldest.Size
	}
	if n+a.used > a.quota {
		return errors.New("busy")
	}
	return nil
}
func (a *artifacts) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.quota+(1<<20))
	m, err := r.MultipartReader()
	if err != nil {
		respond(w, 400, nil)
		return
	}
	p, err := m.NextPart()
	if err != nil || p.FormName() != "file" || p.FileName() == "" {
		respond(w, 400, nil)
		return
	}
	a.ingest(w, r.URL.Query().Get("scope"), p, p.FileName(), p.Header.Get("Content-Type"))
}
func (a *artifacts) ingest(w http.ResponseWriter, scope string, p io.Reader, name, media string) {
	f, err := os.CreateTemp(a.dir, ".upload-")
	if err != nil {
		respond(w, 500, nil)
		return
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(p, a.quota+1))
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if n > a.quota {
		respond(w, 413, nil)
		return
	}
	if err != nil {
		respond(w, 400, nil)
		return
	}
	obj := api.Artifact{ID: randomID(), Storage: "default", Name: name, Size: n, Type: media, State: "ready"}
	a.mu.Lock()
	status := a.save(f.Name(), obj)
	a.mu.Unlock()
	if status != 201 {
		respond(w, status, nil)
		return
	}
	if scope != "" {
		proof := api.Grant(a.key, api.UploadReceipt(scope, obj.ID), time.Now().Add(15*time.Minute))
		respond(w, status, struct {
			api.Artifact
			Receipt string `json:"receipt"`
		}{obj, proof})
		return
	}
	respond(w, status, obj)
}
func (a *artifacts) save(src string, obj api.Artifact) int {
	if a.fit(obj.Size) != nil {
		return 507
	}
	dest := filepath.Join(a.dir, obj.ID)
	if os.Rename(src, dest) != nil {
		return 500
	}
	data, _ := json.Marshal(obj)
	path, err := commit(a.dir, ".json", data)
	if err != nil {
		os.Remove(dest)
		return 500
	}
	a.items[obj.ID] = &entry{Artifact: obj, used: time.Now(), metadata: path}
	a.used += obj.Size
	return 201
}
func (a *artifacts) get(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	e := a.items[r.PathValue("id")]
	if e == nil {
		a.mu.Unlock()
		respond(w, 404, nil)
		return
	}
	obj := e.Artifact
	if obj.State != "ready" {
		a.mu.Unlock()
		respond(w, 410, nil)
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/content") {
		a.mu.Unlock()
		respond(w, 200, obj)
		return
	}
	e.readers++
	e.used = time.Now()
	os.Chtimes(e.metadata, e.used, e.used)
	a.mu.Unlock()
	defer func() { a.mu.Lock(); e.readers--; a.mu.Unlock() }()
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": obj.Name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, filepath.Join(a.dir, obj.ID))
}
