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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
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
	routes   map[string]*job
	pools    map[string]*scheduler.Pool

	mu                sync.Mutex
	receipts          map[string]protocol.Frame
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
	c := &Client{seen: map[string]bool{}, receipts: make(map[string]protocol.Frame), base: strings.TrimRight(server, "/"), name: name, token: token, http: h, root: root, locals: maps.Clone(locals)}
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
	var reports []protocol.Frame
	for _, v := range c.receipts {
		reports = append(reports, v)
	}
	for id, j := range c.routes {
		reports = append(reports, protocol.Frame{Kind: "status", ID: id, State: j.state})
	}
	err = socket.Send(protocol.Frame{Kind: "register", Instance: c.instance, Reports: reports, Machine: &resource.Machine{Harnesses: c.report}})
	c.mu.Unlock()
	if err != nil {
		return err
	}
	for {
		f, err := socket.Receive()
		if err != nil {
			return err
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
				for id, r := range c.receipts {
					if _, ok := sent[id]; !ok {
						socket.Send(r)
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
	var id [16]byte
	rand.Read(id[:])
	c.instance = fmt.Sprintf("%x", id)
	c.routes = map[string]*job{}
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
