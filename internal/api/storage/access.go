package storage

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

// A short-lived grant binds one HTTP operation to an exact resource.
func Grant(key, operation string, expiry time.Time) string {
	deadline := strconv.FormatInt(expiry.Unix(), 10)
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(deadline + "\n" + operation))
	return deadline + "." + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}
func Allows(key, token, operation string) bool {
	s, _, ok := strings.Cut(token, ".")
	n, err := strconv.ParseInt(s, 10, 64)
	if key == "" || !ok || err != nil || n <= time.Now().Unix() {
		return false
	}
	return hmac.Equal([]byte(token), []byte(Grant(key, operation, time.Unix(n, 0))))
}

// RuntimeKey authorizes record append and issuing upload-only grants.
// It cannot sign read access to any stored conversation.
func RuntimeKey(key string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte("loom-runtime/record-writer/v1"))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// A receipt is issued only after an upload succeeds. It binds the new
// object to its uploader's opaque scope, not to the download endpoint.
func UploadReceipt(scope, id string) string {
	return "ATTACH " + scope + " " + id
}

type Access struct {
	URL    string `json:"url"`
	Writer string `json:"writer"`
}
