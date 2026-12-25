// Package storageclient owns batching, bounded buffering and retries.
package storageclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	api "loom/internal/api/storage"
)

type Client struct {
	closing   bool
	done      chan struct{}
	base, key string
	http      *http.Client
	mu        sync.Mutex
	pending   []api.Batch
	bytes     int
	wake      chan struct{}
}

func New(base, key string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || key == "" || u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil, errors.New("invalid storage address or credential")
	}
	return &Client{done: make(chan struct{}), base: strings.TrimRight(base, "/"), key: key, http: &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, wake: make(chan struct{}, 1)}, nil
}
func size(b api.Batch) int {
	n := len(b.Group) + 256
	for _, r := range b.Records {
		n += len(r.Meta) + len(r.Data) + len(r.ID.StreamID) + 128
	}
	return n
}
func (c *Client) TryAppend(b api.Batch) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := size(b)
	if c.closing {
		return false
	}
	if n > 12<<20 || c.bytes+n > 32<<20 {
		log.Print("storage buffer full, incomplete recording")
		return false
	}
	c.bytes += n
	c.pending = append(c.pending, b)
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return true
}
func (c *Client) take() (api.Batch, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b api.Batch
	n := 0
	for len(c.pending) > 0 {
		a := c.pending[0]
		if n > 0 && (b.Group != a.Group || !b.Created.Equal(a.Created) || n+size(a) > 1<<20 || len(b.Records) >= 128) {
			break
		}
		b.Group = a.Group
		b.Created = a.Created
		b.Records = append(b.Records, a.Records...)
		b.Last = append(b.Last, a.Last...)
		n += size(a)
		c.pending[0] = api.Batch{}
		c.pending = c.pending[1:]
	}
	return b, n
}

// Start keeps storage independent of WebSocket and turn cancellation.
// The owner calls the returned drain after all producers have stopped.
func (c *Client) Start() func(time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	go c.Run(ctx)
	return func(grace time.Duration) {
		c.mu.Lock()
		c.closing = true
		c.mu.Unlock()
		select {
		case c.wake <- struct{}{}:
		default:
		}
		timer := time.AfterFunc(grace, cancel)
		<-c.done
		timer.Stop()
		cancel()
		c.http.CloseIdleConnections()
	}
}
func (c *Client) Run(ctx context.Context) {
	defer close(c.done)
	for ctx.Err() == nil {
		b, n := c.take()
		if n == 0 {
			c.mu.Lock()
			drained := c.closing && len(c.pending) == 0
			c.mu.Unlock()
			if drained {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-c.wake:
			}
			continue
		}
		data, err := json.Marshal(b)
		if err == nil {
			for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
				req, _ := http.NewRequestWithContext(ctx, "POST", c.base+"/v1/records/batches", bytes.NewReader(data))
				req.Header.Set("Authorization", "Bearer "+c.key)
				req.Header.Set("Content-Type", "application/json")
				resp, err := c.http.Do(req)
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					if resp.StatusCode == 200 {
						break
					}
					if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 && resp.StatusCode != 408 {
						log.Printf("storage rejected batch: %d", resp.StatusCode)
						break
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		}
		c.mu.Lock()
		c.bytes -= n
		c.mu.Unlock()
	}
}
func (c *Client) Download(ctx context.Context, id, dir, grant string) (string, error) {
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", errors.New("invalid artifact ID")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/v1/artifacts/"+id+"/content", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+grant)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("artifact %s: HTTP %d", id, resp.StatusCode)
	}
	path := filepath.Join(dir, id)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, resp.Body)
	return path, errors.Join(err, f.Close())
}

// Only the upload capability may be passed to the publishing MCP process.
func (c *Client) UploadEnv(tools []string) []string {
	if c != nil {
		for _, tool := range tools {
			if strings.HasSuffix(tool, ".publish_file") {
				return []string{"LOOM_STORAGE_URL=" + c.base, "LOOM_UPLOAD_GRANT=" + api.Grant(c.key, "POST /v1/artifacts", time.Now().Add(24*time.Hour))}
			}
		}
	}
	return nil
}
