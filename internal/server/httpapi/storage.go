package httpapi

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	api "loom/internal/api/storage"
)

type storageAccess struct {
	base, key  string
	sameOrigin bool
}

// A reverse proxy can route /v1 directly to Storage. The Runtime still
// receives the absolute URL, while browsers can use a relative grant URL.
func (s storageAccess) webBase() string {
	if s.sameOrigin {
		return ""
	}
	return s.base
}

func readStorage() (storageAccess, error) {
	base := strings.TrimRight(os.Getenv("LOOM_STORAGE_URL"), "/")
	if base == "" {
		return storageAccess{}, nil
	}
	key := os.Getenv("LOOM_STORAGE_TOKEN")
	u, err := url.Parse(base)
	if err != nil || key == "" || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return storageAccess{}, errors.New("invalid storage origin or missing LOOM_STORAGE_TOKEN")
	}
	return storageAccess{base: base, key: key, sameOrigin: os.Getenv("LOOM_STORAGE_SAME_ORIGIN") == "1"}, nil
}
func validArtifact(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}
func (s *server) storageGrant(in request) (any, error) {
	if s.store.base == "" {
		return nil, errors.New("尚未配置 Storage")
	}
	session, err := s.scheduler.Engine.GetSession(in.ID)
	if err != nil {
		return nil, err
	}
	op, path := "POST", "/v1/artifacts"
	if in.Import {
		path += "/import"
	}
	if in.ExecutionID != "" || in.ArtifactID != "" {
		op, path = "GET", ""
		for _, x := range session.Executions {
			if x.ID != in.ExecutionID {
				continue
			}
			if in.ArtifactID == "" {
				path = "/v1/records?stream=" + x.ID
				break
			}
			for _, id := range append(x.Artifacts, x.Outputs...) {
				if id == in.ArtifactID && validArtifact(id) {
					path = "/v1/artifacts/" + id + "/content"
					break
				}
			}
		}
		if path == "" {
			return nil, errors.New("当前会话无此资源")
		}
	}
	return map[string]string{"url": s.store.webBase() + path, "token": api.Grant(s.store.key, op+" "+path, time.Now().Add(5*time.Minute))}, nil
}
