package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Remote listeners require authentication even for requests forwarded from localhost.
type access struct {
	origin   string
	password string
	review   reviewDir
}

func newAccess(home string, ip net.IP, origin string) (access, error) {
	if ip.IsLoopback() && origin == "" {
		return access{}, nil
	}
	if origin != "" {
		origin = strings.TrimSuffix(origin, "/")
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || origin != u.Scheme+"://"+u.Host {
			return access{}, fmt.Errorf("--origin must be an HTTP(S) origin without a path")
		}
	}
	path := filepath.Join(home, "web.password")
	password, err := webPassword(path)
	if err != nil {
		return access{}, err
	}
	fmt.Printf("Loom · password file %s\n", path)
	a := access{origin: origin, password: password}
	if origin != "" && os.Getenv("LOOM_REVIEW") == "1" {
		a.review = reviewDir(filepath.Join(home, "review"))
	}
	return a, nil
}

func webPassword(path string) (string, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		var buf [24]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		password := hex.EncodeToString(buf[:])
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		_, err = fmt.Fprintln(f, password)
		closeErr := f.Close()
		if err != nil {
			return "", err
		}
		return password, closeErr
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("%s must be a private file (chmod 600)", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	password := strings.TrimSpace(string(data))
	if len(password) < 16 || strings.ContainsAny(password, "\r\n") {
		return "", fmt.Errorf("expected a single password of at least 16 bytes in %s", path)
	}
	return password, nil
}

func (s *server) authorize(w http.ResponseWriter, r *http.Request) bool {
	// Use the actual local socket address for wildcard listeners. Never trust
	// forwarding headers to identify allowed hosts or skip authentication.
	host := s.host
	if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		host = local.String()
	}
	origin := r.Header.Get("Origin")
	direct := r.Host == host && (origin == "" || origin == "http://"+host)
	external := s.access.origin
	proxy := external != "" && (external == "http://"+r.Host || external == "https://"+r.Host) &&
		(origin == "" || origin == external)
	if !direct && !proxy {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return false
	}
	if r.Method != http.MethodPost || r.Header.Get("X-Loom") != "1" {
		http.Error(w, "invalid request", http.StatusForbidden)
		return false
	}
	if s.access.password == "" {
		return true
	}

	// Keep logins for different Loom ports on the same host independent.
	_, port, _ := net.SplitHostPort(s.host)
	cookie := &http.Cookie{Name: "loom_" + port, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || (proxy && strings.HasPrefix(external, "https://"))}
	prior, _ := r.Cookie(cookie.Name)
	switch r.URL.Path {
	case "/api/login":
		s.login(w, r, cookie)
		return false
	case "/api/logout":
		if prior != nil && s.revoke(prior.Value) != nil {
			http.Error(w, "无法撤销登录，请重试", http.StatusInternalServerError)
			return false
		}
		cookie.MaxAge = -1
		http.SetCookie(w, cookie)
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	if prior != nil {
		if s.access.review.remaining(prior.Value, "session", reviewLifetime) > 0 {
			return true
		}
		if expiry, ok := s.logins.Load(prior.Value); ok && time.Now().Before(expiry.(time.Time)) {
			return true
		}
	}
	http.Error(w, "请重新登录", http.StatusUnauthorized)
	return false
}

func (s *server) login(w http.ResponseWriter, r *http.Request, cookie *http.Cookie) {
	var in struct{ Password, Review string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if in.Review == "" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Password)), []byte(s.access.password)) != 1 {
		http.Error(w, "密码不正确", http.StatusUnauthorized)
		return
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		http.Error(w, "无法创建登录会话", http.StatusInternalServerError)
		return
	}
	cookie.Value = hex.EncodeToString(token[:])
	if in.Review != "" {
		if !s.access.review.redeem(in.Review, cookie) {
			http.Error(w, "走查链接无效或已使用", http.StatusUnauthorized)
			return
		}
	} else {
		s.rememberLogin(cookie)
	}
	if old, err := r.Cookie(cookie.Name); err == nil {
		_ = s.revoke(old.Value)
	}
	http.SetCookie(w, cookie)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) rememberLogin(cookie *http.Cookie) {
	now := time.Now()
	s.logins.Range(func(key, expiry any) bool {
		if !now.Before(expiry.(time.Time)) {
			s.logins.Delete(key)
		}
		return true
	})
	const lifetime = 12 * time.Hour
	cookie.MaxAge = int(lifetime.Seconds())
	s.logins.Store(cookie.Value, now.Add(lifetime))
}
