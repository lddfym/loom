package runtimemanager

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientListenerIsolation(t *testing.T) {
	if ln, err := runtimeListener("0.0.0.0:0", "", ""); err == nil {
		ln.Close()
		t.Fatal("plaintext listener allowed off loopback")
	}
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, tokens := range []map[string]string{{}, {"a": "short"}, {"a": a, "b": a}, {"": b}, {"bad/name": a}} {
		raw, _ := json.Marshal(tokens)
		if _, err := Configure(string(raw)); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	raw, _ := json.Marshal(map[string]string{"a": a, "b": b})
	api, err := Configure(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token, path string
		want              int
	}{
		{"a", b, "/v1/update", 401},
		{"a", "", "/v1/update", 401},
		{"unknown", a, "/v1/update", 401},
		{"a", a, "/api/state", 404},
		{"b", b, "/v1/update", 404},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{}"))
		req.Header.Set("X-Loom-Runtime", tc.name)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s: status %d, want %d", tc.name, tc.path, rec.Code, tc.want)
		}
	}
}
