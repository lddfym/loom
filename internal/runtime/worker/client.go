package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"loom/internal/harness"
	"loom/internal/runtime"
)

var (
	errAuth  = errors.New("runtime name or token rejected")
	errEnded = errors.New("task no longer active")
)

type Client struct {
	parallel          int
	locals            map[string]Local
	report            []runtime.Harness
	base, name, token string
	http              *http.Client
	root              string
	heartbeat         time.Duration
}

func New(server, name, token string, root, primary string, locals map[string]Local) (*Client, error) {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("--server requires HTTPS (HTTP allowed only on a loopback IP)")
	}
	if name == "" || token == "" {
		return nil, errors.New("--name and LOOM_RUNTIME_TOKEN required")
	}
	h := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if locals[primary].Adapter == nil {
		return nil, errors.New("missing default harness")
	}
	c := &Client{parallel: 1, base: strings.TrimRight(server, "/"), name: name, token: token, http: h, root: root, locals: maps.Clone(locals), heartbeat: 2 * time.Second}
	c.report = inventory(c.locals, primary)
	return c, nil
}

func (c *Client) post(ctx context.Context, path string, u *runtime.Update, t *runtime.Task) error {
	var message any = u
	if t != nil {
		message = runtime.Machine{Capacity: c.parallel, Harnesses: c.report}
	}
	buf, err := json.Marshal(message)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+path, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("X-Loom-Runtime", c.name)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return errAuth
	case http.StatusGone:
		return errEnded
	case http.StatusOK:
		if t != nil {
			return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(t)
		}
	}
	return fmt.Errorf("%s returned %s", path, res.Status)
}

// Run reconnects while idle. A failed update never replays a task.
func (c *Client) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		var t runtime.Task
		err := c.post(ctx, "/v1/poll", nil, &t)
		if err == nil && t.ID != "" {
			err = c.execute(ctx, t)
		}
		if errors.Is(err, errAuth) {
			return err
		}
		if err != nil && ctx.Err() == nil && !errors.Is(err, errEnded) {
			log.Printf("runtime %s: %v, reconnecting", c.name, err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
		}
	}
	return nil
}

func (c *Client) execute(parent context.Context, t runtime.Task) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	send := func(u runtime.Update) error {
		bounded, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		u.ID = t.ID
		return c.post(bounded, "/v1/update", &u, nil)
	}
	// Do not start a task that was cancelled during delivery.
	if err := send(runtime.Update{}); err != nil {
		return err
	}
	events := make(chan runtime.Update, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		emit := func(u runtime.Update) {
			select {
			case events <- u:
			case <-ctx.Done():
			}
		}
		res, err := c.turn(ctx, t, emit)
		final := runtime.Update{Result: res}
		if err != nil {
			final.Error = err.Error()
		}
		emit(final)
	}()
	defer func() { cancel(); <-done }()
	tick := time.NewTicker(c.heartbeat)
	defer tick.Stop()
	for {
		var u runtime.Update
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		case u = <-events:
		}
		if err := send(u); err != nil {
			return err
		}
		if u.Result != nil || u.Error != "" {
			return nil
		}
	}
}

func (c *Client) turn(ctx context.Context, t runtime.Task, emit func(runtime.Update)) (*runtime.Result, error) {
	if strings.HasPrefix(t.ResumeID, "-") || strings.HasPrefix(t.Model, "-") {
		return nil, errors.New("invalid resume ID or model")
	}
	name := t.Harness
	entry, ok := c.locals[name]
	if !ok {
		return nil, fmt.Errorf("harness %q unavailable", name)
	}
	dir, err := workspace(c.root, t.Cwd)
	if err != nil {
		return nil, err
	}
	conv, err := entry.Adapter.Open(ctx, harness.OpenOptions{Tools: t.Tools, Cwd: dir, PermissionMode: entry.Permission, Model: t.Model, ResumeID: t.ResumeID, SystemPrompt: t.SystemPrompt})
	if err != nil {
		return nil, fmt.Errorf("harness %q: %w", name, err)
	}
	defer conv.Close()
	res, err := conv.Turn(ctx, harness.TurnRequest{
		Prompt: t.Prompt,
		OnText: func(s string) { emit(runtime.Update{Text: s}) },
		OnTool: func(ev runtime.ToolEvent) { emit(runtime.Update{Tool: &ev}) },
	})
	if res == nil {
		res = &runtime.Result{}
	}
	if res.NativeID == "" {
		res.NativeID = conv.NativeID()
	}
	return res, err
}
