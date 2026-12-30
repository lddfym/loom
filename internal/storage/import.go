package storage

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// Only explicitly trusted HTTPS origins can supply remote files. Do not
// forward credentials or follow redirects outside the configured origin.
func (a *artifacts) importURL(w http.ResponseWriter, r *http.Request) {
	var in struct{ URL string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in) != nil {
		respond(w, 400, nil)
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || !slices.Contains(strings.Split(os.Getenv("LOOM_IMPORT_HOSTS"), ","), u.Host) {
		respond(w, 403, nil)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", in.URL, nil)
	if err != nil {
		respond(w, 400, nil)
		return
	}
	c := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		respond(w, 502, nil)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		respond(w, 502, nil)
		return
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		name = "file"
	}
	a.ingest(w, r.URL.Query().Get("scope"), resp.Body, name, resp.Header.Get("Content-Type"))
}
