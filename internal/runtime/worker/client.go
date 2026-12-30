package worker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/execution"
	"loom/internal/runtime/harness"
	"loom/internal/runtime/prepare"
	"loom/internal/runtime/scheduler"
	"loom/internal/runtime/storageclient"
)

var errAuth = errors.New("runtime name or token rejected")

type Client struct {
	drain    func(time.Duration)
	store    *storageclient.Client
	life     context.Context
	wg       sync.WaitGroup
	instance string
	socket   *protocol.Socket
	online   atomic.Bool
	routes   map[string]*route
	pools    map[string]*scheduler.Pool

	mu                sync.Mutex
	stats             map[string]resource.Stats
	receipts          map[string]execution.Receipt
	seen              map[string]bool
	locals            map[string]harness.Local
	report            []resource.Harness
	base, name, token string
	http              *http.Client
	root              string
}

func New(server, name, token string, root, primary string, locals map[string]harness.Local) (*Client, error) {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "wss" && !((u.Scheme == "http" || u.Scheme == "ws") && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("--server requires HTTPS (HTTP allowed only on a loopback IP)")
	}
	if name == "" || token == "" {
		return nil, errors.New("--name and LOOM_RUNTIME_TOKEN required")
	}
	h := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if locals[primary].Adapter == nil {
		return nil, errors.New("missing default harness")
	}
	if root == "" {
		return nil, errors.New("missing runtime root")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root, err = prepare.Workspace(root, ".")
	if err != nil {
		return nil, fmt.Errorf("runtime root: %w", err)
	}
	c := &Client{seen: map[string]bool{}, receipts: make(map[string]execution.Receipt), base: strings.TrimRight(server, "/"), name: name, token: token, http: h, root: root, locals: maps.Clone(locals)}
	c.report = inventory(c.locals, primary)
	return c, nil
}

func (c *Client) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	c.start(ctx)
	defer func() {
		c.wg.Wait()
		if c.drain != nil {
			c.drain(3 * time.Second)
		}
	}()
	defer cancel()
	for ctx.Err() == nil {
		err := c.connect(ctx)
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, errAuth) {
			return err
		}
		log.Printf("runtime %s: %v, reconnecting", c.name, err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

func (c *Client) connect(ctx context.Context) error {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+c.token)
	headers.Set("X-Loom-Runtime", c.name)
	conn, res, err := websocket.Dial(ctx, c.base+"/v1/runtime", &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: headers})
	if err != nil {
		if res != nil && (res.StatusCode == 401 || res.StatusCode == 403) {
			return errAuth
		}
		return err
	}
	socket := protocol.Connect(ctx, conn)
	defer socket.Shutdown()
	defer func() { c.mu.Lock(); c.online.Store(false); c.socket = nil; c.mu.Unlock() }()
	c.mu.Lock()
	sent := maps.Clone(c.receipts)
	var info []protocol.HarnessInfo
	for _, h := range c.report {
		info = append(info, protocol.Describe(h))
	}
	var reports []protocol.Frame
	for _, v := range c.receipts {
		reports = append(reports, v.Inputs...)
		reports = append(reports, v.End)
	}
	for _, j := range c.routes {
		reports = append(reports, j.Reports()...)
	}
	hello := protocol.Frame{Kind: "register", Instance: c.instance, Runtime: c.name, Root: c.root, Harnesses: info}
	c.mu.Unlock()
	if err := socket.Send(hello); err != nil {
		return err
	}
	if err := socket.SendReports(hello.Runtime, hello.Instance, reports); err != nil {
		return err
	}
	ready := false
	for {
		f, err := socket.Receive()
		if err != nil {
			return err
		}
		if !ready {
			if f.Kind != "sync" || f.Settings == nil || !f.Ready {
				return errors.New("runtime not admitted")
			}
			ready = true
		}
		if f.Kind == "sync" && f.Settings != nil {
			if c.pools == nil {
				if f.Storage != nil {
					c.store, err = storageclient.New(f.Storage.URL, f.Storage.Writer)
					if err != nil {
						return err
					}
				}
				c.startPools(c.life)
			}
			for _, control := range f.Reports {
				if control.Kind == "interrupt" {
					c.dispatch(control)
				}
			}
			c.mu.Lock()
			if c.socket == nil {
				c.socket = socket
				// A running adapter may have confirmed input during the handshake.
				for _, j := range c.routes {
					c.send(j.Reports()...)
				}
				c.wg.Add(1)
				go c.reportLoad(socket)
				for id, r := range c.receipts {
					if _, ok := sent[id]; !ok {
						c.send(r.Inputs...)
						c.send(r.End)
					}
				}
			}
			for _, pool := range c.pools {
				pool.Post(scheduler.Event{Kind: "sync", Settings: f.Settings})
			}
			c.online.Store(true)
			for _, pool := range c.pools {
				pool.Wake()
			}
			c.mu.Unlock()
			continue
		}
		if !c.online.Load() {
			return errors.New("sync required")
		}
		c.dispatch(f)
	}
}

func (c *Client) start(ctx context.Context) {
	c.life = ctx
	c.stats = map[string]resource.Stats{}
	for _, h := range c.report {
		c.stats[h.Name] = h.Stats
	}
	var id [16]byte
	rand.Read(id[:])
	c.instance = fmt.Sprintf("%x", id)
	c.routes = map[string]*route{}
}
func (c *Client) startPools(ctx context.Context) {
	if c.store != nil {
		c.drain = c.store.Start()
	}
	c.pools = map[string]*scheduler.Pool{}
	for name, local := range c.locals {
		if c.store != nil {
			local.Writer = c.store
			local.ToolEnv = c.store.UploadEnv
		}
		pool := scheduler.NewPool(name, c.root, local, c.emit)
		pool.Online = c.online.Load
		c.pools[name] = pool
		c.wg.Add(1)
		go func() { defer c.wg.Done(); pool.Run(ctx) }()
	}
}
