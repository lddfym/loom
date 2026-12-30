// Package storage serves immutable artifacts and append-only record batches.
package storage

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	api "loom/internal/api/storage"
)

type Service struct {
	key, origin string
	mux         *http.ServeMux
	mu          sync.Mutex
	records     records
	files       artifacts
}

func Open(dir, key, origin string, recordBytes, fileBytes int64) (*Service, error) {
	if key == "" || recordBytes <= 0 || fileBytes <= 0 || origin == "*" {
		return nil, errors.New("storage requires a secret, explicit origin and positive quotas")
	}
	s := &Service{key: key, origin: origin, mux: http.NewServeMux()}
	s.records = records{dir: filepath.Join(dir, "records"), quota: recordBytes}
	s.files = artifacts{key: key, dir: filepath.Join(dir, "artifacts"), quota: fileBytes}
	for _, path := range []string{s.records.dir, s.files.dir} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	}
	if err := s.records.load(); err != nil {
		return nil, err
	}
	if err := s.files.load(); err != nil {
		return nil, err
	}
	s.mux.HandleFunc("POST /v1/records/batches", s.write)
	s.mux.HandleFunc("GET /v1/records", s.read)
	s.mux.HandleFunc("GET /v1/records/{id}", s.read)
	s.mux.HandleFunc("POST /v1/artifacts/import", s.files.importURL)
	s.mux.HandleFunc("POST /v1/artifacts", s.files.upload)
	s.mux.HandleFunc("GET /v1/artifacts/{id}", s.files.get)
	s.mux.HandleFunc("GET /v1/artifacts/{id}/content", s.files.get)
	return s, nil
}
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if o := r.Header.Get("Origin"); o != "" {
		if o != s.origin {
			respond(w, 403, nil)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", o)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
		if r.Method == "OPTIONS" {
			w.WriteHeader(204)
			return
		}
	}
	token := r.Header.Get("Authorization")
	if subtle.ConstantTimeCompare([]byte(token), []byte("Bearer "+s.key)) != 1 {
		op := r.Method + " " + r.URL.Path
		if scope := r.URL.Query().Get("scope"); scope != "" && r.Method == "POST" && (r.URL.Path == "/v1/artifacts" || r.URL.Path == "/v1/artifacts/import") {
			op += "?scope=" + scope
		}
		if r.URL.Path == "/v1/records" {
			op += "?stream=" + r.URL.Query().Get("stream")
			if r.URL.Query().Get("stream") == "" {
				respond(w, 403, nil)
				return
			}
		}
		if len(token) <= 7 || token[:7] != "Bearer " {
			respond(w, 401, nil)
			return
		}
		writer := api.RuntimeKey(s.key)
		allowed := api.Allows(s.key, token[7:], op) ||
			op == "POST /v1/records/batches" && subtle.ConstantTimeCompare([]byte(token[7:]), []byte(writer)) == 1 ||
			op == "POST /v1/artifacts" && api.Allows(writer, token[7:], op)
		if !allowed {
			respond(w, 401, nil)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}
func respond(w http.ResponseWriter, status int, v any) {
	if v == nil {
		v = map[string]string{"error": http.StatusText(status)}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func (s *Service) write(w http.ResponseWriter, r *http.Request) {
	var b api.Batch
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	if d.Decode(&b) != nil || d.Decode(new(any)) != io.EOF {
		respond(w, 400, nil)
		return
	}
	s.mu.Lock()
	status, v := s.records.append(b)
	s.mu.Unlock()
	respond(w, status, v)
}
func (s *Service) read(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	status, v := s.records.query(r)
	s.mu.Unlock()
	respond(w, status, v)
}
func randomID() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func commit(dir, ext string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, ".writing-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	path := filepath.Join(dir, randomID()+ext)
	if err = os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	d, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	return path, d.Sync()
}
