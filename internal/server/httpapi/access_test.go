package httpapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemoteAccess(t *testing.T) {
	home := t.TempDir()
	local, err := newAccess(home, net.IPv4(127, 0, 0, 1), "")
	if err != nil || local.password != "" {
		t.Fatal("local access", err)
	}
	auth, err := newAccess(home, net.IPv4zero, "http://7331_dev.example/")
	if err != nil || len(auth.password) < 16 {
		t.Fatal("remote password", err)
	}
	next, err := newAccess(home, net.IPv4zero, "")
	if err != nil || next.password != auth.password {
		t.Fatal("password not persisted", err)
	}
	s := &server{host: "0.0.0.0:7331", access: auth}
	handler := s.handler()
	request := func(method, host, origin, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 7331}))
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Forwarded-Host", "7331_dev.example")
		if body != "" {
			r.Header.Set("X-Loom", "1")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("%s %s %s: got %d, want %d without a browser challenge", method, host, path, w.Code, want)
		}
		return w
	}
	const host = "7331_dev.example"
	const origin = "http://" + host
	good := `{"password":" ` + auth.password + ` "}`
	for _, tc := range []struct{ host, origin string }{
		{host, "https://" + host}, {"bad.example", "http://bad.example"}, {"192.0.2.1:7331", "http://bad.example"},
	} {
		request("POST", tc.host, tc.origin, "/api/login", good, nil, 403)
	}
	for _, path := range []string{"/", "/login.html", "/login.js", "/style.css"} {
		request("GET", host, "", path, "", nil, 404)
	}
	request("POST", host, origin, "/api/auth", "{}", nil, 401)
	request("POST", host, origin, "/api/state", "{}", nil, 401)
	request("POST", host, origin, "/api/login", "", nil, 403)
	request("POST", host, origin, "/api/login", `{"password":"wrong"}`, nil, 401)
	login := func() *http.Cookie {
		w := request("POST", host, origin, "/api/login", good, nil, 204)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].MaxAge != 43200 || cookies[0].SameSite != http.SameSiteLaxMode || strings.Contains(cookies[0].Value, auth.password) {
			t.Fatal("invalid login cookie")
		}
		return cookies[0]
	}
	a, b := login(), login()
	request("POST", host, origin, "/api/auth", "{}", a, 204)
	request("GET", host, "", "/app.js", "", a, 404)
	request("POST", host, origin, "/api/logout", "{}", a, 204)
	request("POST", host, origin, "/api/state", "{}", a, 401)
	request("POST", host, origin, "/api/auth", "{}", b, 204)
	s.logins.Store(b.Value, time.Now().Add(-time.Second))
	request("POST", host, origin, "/api/state", "{}", b, 401)
	s.access.origin = "https://" + host
	if !request("POST", host, "https://"+host, "/api/login", good, nil, 204).Result().Cookies()[0].Secure {
		t.Error("HTTPS cookie missing Secure")
	}
	request("POST", "192.0.2.1:7331", "http://192.0.2.1:7331", "/api/login", good, nil, 204)
}

func TestAccessConfigErrors(t *testing.T) {
	home := t.TempDir()
	for _, origin := range []string{"*", "https://example.com/path", "http://user@example.com", "file:///etc"} {
		if _, err := newAccess(home, net.IPv4zero, origin); err == nil {
			t.Errorf("accepted %s", origin)
		}
	}
	path := filepath.Join(home, "web.password")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := newAccess(home, net.IPv4zero, ""); err == nil {
		t.Fatal("accepted empty password")
	}
}

func TestReviewLogin(t *testing.T) {
	home := t.TempDir()
	const origin = "https://review.example"
	start := func(mode string) http.Handler {
		t.Helper()
		t.Setenv("LOOM_REVIEW", mode)
		a, err := newAccess(home, net.IPv4zero, origin)
		if err != nil {
			t.Fatal(err)
		}
		return (&server{host: "127.0.0.1:7331", access: a}).handler()
	}
	handler := start("")
	call := func(path, source, body string, cookie *http.Cookie, want int) *http.Response {
		t.Helper()
		r := httptest.NewRequest("POST", origin+"/api/"+path, strings.NewReader(body))
		r.Header.Set("Origin", source)
		r.Header.Set("X-Loom", "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", path, w.Code, want)
		}
		return w.Result()
	}
	dir := reviewDir(filepath.Join(home, "review"))
	if err := os.Mkdir(string(dir), 0700); err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("a", 64)
	invite := dir.path(token, "invite")
	issue := func() {
		if err := os.WriteFile(invite, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	expire := func(path string, age time.Duration) {
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	body := `{"review":"` + token + `"}`
	issue()
	call("login", origin, body, nil, 401)
	handler = start("1")
	call("login", "https://other.example", body, nil, 403)
	call("auth", origin, "", nil, 401)
	cookie := call("login", origin, body, nil, 204).Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.Value == token || cookie.MaxAge < 6*86400 || cookie.MaxAge > 7*86400 {
		t.Fatal("invalid review cookie")
	}
	call("login", origin, body, nil, 401)
	handler = start("")
	call("auth", origin, "", cookie, 401)
	handler = start("1")
	call("auth", origin, "", cookie, 204)
	call("logout", origin, "", cookie, 204)
	call("auth", origin, "", cookie, 401)
	issue()
	expire(invite, 25*time.Hour)
	call("login", origin, body, nil, 401)
	issue()
	cookie = call("login", origin, body, nil, 204).Cookies()[0]
	expire(dir.path(cookie.Value, "session"), reviewLifetime)
	call("auth", origin, "", cookie, 401)
}
