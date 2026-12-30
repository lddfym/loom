package httpapi

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Only the deployment operator can provision an invitation. Neither the link
// nor the resulting browser credential is stored in plaintext.
type reviewDir string

func (d reviewDir) path(token, suffix string) string {
	return filepath.Join(string(d), fmt.Sprintf("%x.%s", sha256.Sum256([]byte(token)), suffix))
}

func (d reviewDir) remaining(token, suffix string, lifetime time.Duration) time.Duration {
	if d == "" || len(token) != 64 {
		return 0
	}
	info, err := os.Lstat(d.path(token, suffix))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return 0
	}
	age := time.Since(info.ModTime())
	if age < 0 || age >= lifetime {
		return 0
	}
	return lifetime - age
}

const reviewLifetime = 7 * 24 * time.Hour

func (d reviewDir) redeem(invite string, cookie *http.Cookie) bool {
	left := d.remaining(invite, "invite", 24*time.Hour)
	if left == 0 {
		return false
	}
	// One atomic rename elects a single recipient and keeps the issue time.
	if os.Rename(d.path(invite, "invite"), d.path(cookie.Value, "session")) != nil {
		return false
	}
	cookie.MaxAge = int((reviewLifetime - 24*time.Hour + left).Seconds())
	return true
}

func (s *server) revoke(token string) error {
	s.logins.Delete(token)
	if d := s.access.review; d != "" && len(token) == 64 {
		if err := os.Remove(d.path(token, "session")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
