package codex

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
)

type Provider struct{ spec harness.Spec }

func New(spec harness.Spec) (harness.Runner, error) {
	if _, err := harness.LookPath(spec); err != nil {
		return nil, err
	}
	return &Provider{spec}, nil
}
func (p *Provider) Name() string     { return p.spec.Name }
func (p *Provider) Models() []string { return append([]string(nil), p.spec.Models...) }
func (p *Provider) Capabilities() resource.Capabilities {
	return resource.Capabilities{Streaming: true, Persistent: true, SoftInterrupt: true, Steer: true, LiveModelSwitch: true, NativeResume: true}
}

func (p *Provider) Open(ctx context.Context, opts harness.OpenOptions) (harness.Conversation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.PermissionMode == "" {
		opts.PermissionMode = p.spec.PermissionMode
	}
	services, err := opts.Services(p.spec)
	if err != nil {
		return nil, err
	}
	args := append([]string(nil), p.spec.Args...)
	args = append(args, "app-server", "--stdio")
	args = append(args, p.spec.ExtraArgs...)
	server, err := launch(harness.Command(p.spec, opts, args))
	if err != nil {
		return nil, err
	}
	if opts.Model == "" {
		opts.Model = p.spec.DefaultModel
	}
	c := &Conversation{rpc: server, system: opts.SystemPrompt, effort: opts.Effort, model: opts.Model}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := c.init(ctx, opts, services); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}

type Conversation struct {
	*rpc
	thread, system, effort string
	mu                     sync.Mutex
	model                  string
	cancel                 context.CancelFunc
	closed                 bool
	once                   sync.Once
	closeErr               error
}

func (c *Conversation) init(ctx context.Context, o harness.OpenOptions, services map[string]harness.MCPService) error {
	if err := c.call(ctx, "initialize", object{"clientInfo": object{"name": "loom", "version": "1"}}, nil, nil); err != nil {
		return err
	}
	if err := c.write(object{"method": "initialized"}); err != nil {
		return err
	}
	cfg, err := c.threadConfig(ctx, o.Cwd, services)
	if err != nil {
		return err
	}
	params := object{"config": cfg}
	for k, v := range map[string]string{"cwd": o.Cwd, "model": o.Model, "sandbox": o.PermissionMode, "developerInstructions": o.SystemPrompt} {
		if v != "" {
			params[k] = v
		}
	}
	method := "thread/start"
	if o.ResumeID != "" {
		method = "thread/resume"
		params["threadId"] = o.ResumeID
		params["excludeTurns"] = true
	}
	var result struct {
		Thread struct{ ID string }
		Model  string
	}
	if err := c.call(ctx, method, params, &result, nil); err != nil {
		return err
	}
	c.thread = result.Thread.ID
	if o.ResumeID != "" && c.thread != o.ResumeID {
		return protocol.ErrNativeSessionUnavailable
	}
	if c.thread == "" {
		return errors.New("Codex returned an unexpected thread ID")
	}
	if result.Model != "" {
		c.model = result.Model
	}
	return c.verifyMCP(ctx, c.thread, services)
}
func (c *Conversation) NativeID() string { return c.thread }
func (c *Conversation) Model() string    { c.mu.Lock(); defer c.mu.Unlock(); return c.model }
func (c *Conversation) SetModel(ctx context.Context, m string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if m != "" {
		c.model = m
	}
	return nil
}
func (c *Conversation) Alive() bool {
	select {
	case <-c.done:
		return false
	case <-c.stop:
		return false
	default:
		return true
	}
}
func (c *Conversation) Interrupt() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
	return nil
}
func (c *Conversation) Close() error {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.cancel != nil {
			c.cancel()
		}
		c.mu.Unlock()
		c.closeErr = c.rpc.close()
	})
	return c.closeErr
}
func input(text string) []object {
	return []object{{"type": "text", "text": text, "text_elements": []any{}}}
}

func (c *Conversation) Turn(ctx context.Context, req harness.TurnRequest) (*protocol.Result, error) {
	c.mu.Lock()
	if c.closed || c.cancel != nil {
		c.mu.Unlock()
		return nil, errors.New("codex conversation unavailable")
	}
	ctx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	model := c.model
	c.mu.Unlock()
	defer func() { cancel(); c.mu.Lock(); c.cancel = nil; c.mu.Unlock() }()

	params := object{"threadId": c.thread, "input": input(req.Prompt)}
	if model != "" {
		params["model"] = model
	}
	if c.effort != "" {
		params["effort"] = c.effort
	}
	var started struct{ Turn struct{ ID string } }
	var early []frame
	startCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	err := c.call(startCtx, "turn/start", params, &started, &early)
	stop()
	if err != nil || started.Turn.ID == "" {
		// Without a turn ID the remote turn cannot be safely interrupted or reused.
		if err == nil {
			err = errors.New("missing Codex turn ID")
		}
		return nil, errors.Join(err, c.Close())
	}
	if req.Observer != nil {
		req.Observer.Input(req.Prompt, c.system)
	}
	if req.OnReady != nil {
		req.OnReady()
	}
	t := turn{id: started.Turn.ID, req: req, result: protocol.Result{NativeID: c.thread, Model: model}}
	err = c.drive(ctx, &t, early)
	if !t.ended {
		err = errors.Join(err, c.Close())
	}
	return &t.result, err
}

// Only this loop consumes frames while a turn is active. Sending a control
// request never suspends progress or waits for a second reader.
func (c *Conversation) drive(ctx context.Context, t *turn, early []frame) error {
	for _, f := range early {
		if err := t.notify(f); err != nil || t.ended {
			return err
		}
	}
	steer := t.req.Supplement
	var pending protocol.Supplement
	var steerID string
	cancelled := ctx.Done()
	var deadline <-chan time.Time
	for {
		select {
		case <-cancelled:
			cancelled = nil
			steer = nil
			if _, err := c.request("turn/interrupt", object{"threadId": c.thread, "turnId": t.id}); err != nil {
				return errors.Join(ctx.Err(), err)
			}
			deadline = time.After(5 * time.Second)
		case <-deadline:
			return ctx.Err()
		case msg, ok := <-steer:
			steer = nil
			if !ok {
				continue
			}
			pending = msg
			var err error
			steerID, err = c.request("turn/steer", object{"threadId": c.thread, "expectedTurnId": t.id, "input": input(msg.Text)})
			if err != nil {
				return err
			}
		case f, ok := <-c.frames:
			if !ok {
				return errors.Join(ctx.Err(), c.readErr)
			}
			switch {
			case f.Method != "" && f.ID != nil:
				if err := c.deny(f); err != nil {
					return err
				}
			case f.Method != "":
				err := t.notify(f)
				if t.ended && ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil || t.ended {
					return err
				}
			case steerID != "" && string(f.ID) == steerID:
				var ack struct{ TurnID string }
				if f.Error == nil && json.Unmarshal(f.Result, &ack) == nil && ack.TurnID == t.id {
					if t.req.Observer != nil {
						t.req.Observer.Input(pending.Text, "")
					}
					if t.req.OnSupplementDelivered != nil {
						t.req.OnSupplementDelivered(pending, "turn/steer")
					}
				} else if t.req.OnRejected != nil {
					t.req.OnRejected(pending.ID, "Codex rejected turn/steer")
				}
				steerID = ""
				if cancelled != nil {
					steer = t.req.Supplement
				}
			}
		}
	}
}
