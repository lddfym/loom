// Package claude adapts the Claude Code CLI (also compatible with Baidu's
// `ducc` wrapper) to Loom's provider interface.
//
// One Conversation owns one long-lived `claude -p --input-format stream-json
// --output-format stream-json` process. stdin stays open for the whole
// session; each Turn writes one user frame and ends when one result frame
// arrives. That is what makes soft interrupt and mid-turn injection possible:
// the process and its native session survive both.
//
// --resume is used only when a process must be started again (CLI crash, app
// restart, or an engine-requested model/workflow restart).
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
	"loom/internal/runtime/procutil"
)

const (
	initRequestID      = "loom-init"
	interruptRequestID = "loom-interrupt"
	setModelRequestID  = "loom-set-model"

	initTimeout    = 10 * time.Second
	interruptGrace = 5 * time.Second
	terminateGrace = 2 * time.Second
	closeGrace     = 5 * time.Second
	controlTimeout = 8 * time.Second
)

// hookEvents that can carry injected text. Stop uses decision=block to keep
// the same loop running with the new message.
var hookEvents = []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop"}

// Provider is one configured Claude-compatible CLI.
type Provider struct {
	name string
	spec harness.Spec
}

// New builds a provider and verifies the binary exists.
func New(spec harness.Spec) (harness.Runner, error) {
	if _, err := harness.LookPath(spec); err != nil {
		return nil, err
	}
	return &Provider{name: spec.Name, spec: spec}, nil
}

// Name implements harness.Runner.
func (p *Provider) Name() string { return p.name }

// Capabilities implements harness.Runner.
func (p *Provider) Capabilities() resource.Capabilities {
	return resource.Capabilities{
		Persistent:      true,
		Streaming:       true,
		SoftInterrupt:   true,
		Steer:           true,
		LiveModelSwitch: true,
		NativeResume:    true,
	}
}

// Models implements harness.Runner.
func (p *Provider) Models() []string { return append([]string(nil), p.spec.Models...) }

// Open implements harness.Runner. The child starts lazily on first Turn.
func (p *Provider) Open(ctx context.Context, opts harness.OpenOptions) (harness.Conversation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Model == "" {
		opts.Model = p.spec.DefaultModel
	}
	if opts.PermissionMode == "" {
		opts.PermissionMode = p.spec.PermissionMode
	}
	services, err := opts.Services(p.spec)
	if err != nil {
		return nil, err
	}
	config, allowed := mcpConfig(services)
	return &Conversation{
		mcp: config, allowed: allowed,
		spec:    p.spec,
		open:    opts,
		model:   opts.Model,
		pending: map[string]chan bool{},
	}, nil
}

// Conversation is one long-lived CLI process and its native session id.
type Conversation struct {
	mcp     string
	allowed map[string]bool
	spec    harness.Spec
	open    harness.OpenOptions

	startMu sync.Mutex

	mu       sync.Mutex
	p        *proc
	alive    bool
	closed   bool
	nativeID string
	model    string
	turn     *turnState
	pending  map[string]chan bool
}

type proc struct {
	cmd     *exec.Cmd
	in      *procutil.InputWriter
	out     io.ReadCloser
	done    chan struct{}
	stderr  *procutil.LockedBuffer
	hooks   atomic.Bool
	initAck chan bool
	once    sync.Once
	reaped  atomic.Bool
	scanErr error
}

func (p *proc) markDone() { p.once.Do(func() { close(p.done) }) }

func (p *proc) exitError() error {
	msg := "claude exited"
	if p.scanErr != nil {
		msg += ": read stream: " + p.scanErr.Error()
	}
	if s := p.stderr.Tail(2000); strings.TrimSpace(s) != "" {
		msg += ": " + s
	}
	return errors.New(msg)
}

type turnState struct {
	publishing map[string]bool
	artifacts  []string
	submitted  chan struct{}
	reported   string
	p          *proc
	req        harness.TurnRequest
	result     chan *protocol.Result // buffered; nil means the process died
	seen       map[string]bool
	texts      []string
}

// NativeID implements harness.Conversation.
func (c *Conversation) NativeID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nativeID
}

// Model implements harness.Conversation.
func (c *Conversation) Model() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.model
}

// Turn implements harness.Conversation.
func (c *Conversation) Turn(ctx context.Context, req harness.TurnRequest) (*protocol.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := c.ensureStarted(ctx)
	if err != nil {
		return nil, err
	}

	t := &turnState{submitted: make(chan struct{}), p: p, req: req, result: make(chan *protocol.Result, 1), seen: map[string]bool{}}
	c.mu.Lock()
	if c.turn != nil {
		c.mu.Unlock()
		return nil, errors.New("a turn is already running on this conversation")
	}
	c.turn = t
	c.mu.Unlock()

	if err := p.in.Frame(userFrame(req.Prompt)); err != nil {
		close(t.submitted)
		c.clearTurn(t)
		if !errors.Is(err, procutil.ErrClosed) {
			c.hardStop(p)
		}
		return nil, err
	}

	if req.Observer != nil {
		req.Observer.Input(req.Prompt, c.open.SystemPrompt)
	}
	if req.OnReady != nil {
		req.OnReady()
	}
	close(t.submitted)
	select {
	case res := <-t.result:
		if res == nil {
			return nil, p.exitError()
		}
		return res, nil
	case <-ctx.Done():
		return c.interrupt(ctx, p, t)
	}
}

// interrupt asks the CLI to stop the current turn (Esc semantics). The process
// and native session stay alive; only an unresponsive CLI is killed.
func (c *Conversation) interrupt(ctx context.Context, p *proc, t *turnState) (*protocol.Result, error) {
	_ = p.in.Frame(map[string]any{
		"type":       "control_request",
		"request_id": interruptRequestID,
		"request":    map[string]any{"subtype": "interrupt"},
	})
	select {
	case res := <-t.result:
		return res, ctx.Err()
	case <-time.After(interruptGrace):
		c.clearTurn(t)
		c.hardStop(p)
		return nil, ctx.Err()
	case <-p.done:
		return nil, ctx.Err()
	}
}

// Interrupt implements harness.Conversation. It does not wait for the turn;
// the turn's own ctx cancellation is the normal path.
func (c *Conversation) Interrupt() error {
	c.mu.Lock()
	p := c.p
	c.mu.Unlock()
	if p == nil {
		return nil
	}
	return p.in.Frame(map[string]any{
		"type":       "control_request",
		"request_id": interruptRequestID,
		"request":    map[string]any{"subtype": "interrupt"},
	})
}

// SetModel switches the model for subsequent turns of the live process.
func (c *Conversation) SetModel(ctx context.Context, model string) error {
	if model == "" || c.Model() == model {
		if model != "" {
			c.mu.Lock()
			c.model = model
			c.mu.Unlock()
		}
		return nil
	}
	p, err := c.ensureStarted(ctx)
	if err != nil {
		return err
	}
	ch := make(chan bool, 1)
	c.mu.Lock()
	c.pending[setModelRequestID] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, setModelRequestID)
		c.mu.Unlock()
	}()

	if err := p.in.Frame(map[string]any{
		"type":       "control_request",
		"request_id": setModelRequestID,
		"request":    map[string]any{"subtype": "set_model", "model": model},
	}); err != nil {
		return err
	}
	select {
	case accepted := <-ch:
		if !accepted {
			return errors.New("Claude refused model change")
		}
		c.mu.Lock()
		c.model = model
		c.mu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(controlTimeout):
		return errors.New("set_model: timeout")
	case <-p.done:
		return errors.New("set_model: claude exited")
	}
}

// Close implements harness.Conversation.
func (c *Conversation) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	p := c.p
	c.mu.Unlock()
	if p == nil {
		return nil
	}
	p.in.Close()
	select {
	case <-p.done:
	case <-time.After(closeGrace):
		c.hardStop(p)
		select {
		case <-p.done:
		case <-time.After(terminateGrace):
			return errors.New("Claude process did not exit")
		}
	}
	return procutil.Cleanup(p.cmd)
}

func (c *Conversation) CanSteer() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.alive && c.p.hooks.Load()
}
func (c *Conversation) Alive() bool                     { c.mu.Lock(); defer c.mu.Unlock(); return c.alive && !c.closed }
func (c *Conversation) Start(ctx context.Context) error { _, err := c.ensureStarted(ctx); return err }
func (c *Conversation) ensureStarted(ctx context.Context) (*proc, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("conversation is closed")
	}
	if c.alive && c.p != nil {
		p := c.p
		c.mu.Unlock()
		return p, nil
	}
	resume := c.nativeID
	if resume == "" {
		resume = c.open.ResumeID
	}
	model := c.model
	c.mu.Unlock()

	args := append([]string(nil), c.spec.Args...)
	args = append(args,
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
	)
	if model != "" {
		args = append(args, "--model", model)
	}
	if c.open.Effort != "" {
		args = append(args, "--effort", c.open.Effort)
	}
	if c.open.PermissionMode != "" {
		args = append(args, "--permission-mode", c.open.PermissionMode)
	}
	if c.open.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", c.open.SystemPrompt)
	}
	if resume != "" {
		args = append(args, "--resume", resume)
	}
	args = append(args, c.spec.ExtraArgs...)
	args = append(args, "--strict-mcp-config", "--mcp-config", c.mcp)
	for tool, auto := range c.allowed {
		if auto {
			args = append(args, "--allowedTools", tool)
		}
	}

	cmd := harness.Command(c.spec, c.open, args)
	procutil.SetProcessGroup(cmd)
	stderr := &procutil.LockedBuffer{}
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", c.spec.Command, err)
	}

	p := &proc{
		cmd:     cmd,
		in:      procutil.NewInputWriter(stdin),
		out:     stdout,
		done:    make(chan struct{}),
		stderr:  stderr,
		initAck: make(chan bool, 1),
	}
	c.mu.Lock()
	c.p = p
	c.alive = true
	c.mu.Unlock()

	go c.readLoop(p, stdout)

	// Register hook callbacks once per process. They are how inserted text
	// reaches a running turn without a new process.
	hooks := make(map[string]any, len(hookEvents))
	for _, ev := range hookEvents {
		hooks[ev] = []any{map[string]any{"hookCallbackIds": []string{"loom-steer-" + ev}}}
	}
	_ = p.in.Frame(map[string]any{
		"type":       "control_request",
		"request_id": initRequestID,
		"request":    map[string]any{"subtype": "initialize", "hooks": hooks},
	})
	select {
	case <-ctx.Done():
		c.hardStop(p)
		return nil, ctx.Err()
	case ok := <-p.initAck:
		p.hooks.Store(ok)
		if !ok {
			c.hardStop(p)
			return nil, errors.New("Claude rejected hook registration")
		}
	case <-time.After(initTimeout):
		if len(c.allowed) > 0 {
			c.hardStop(p)
			return nil, errors.New("Claude did not acknowledge MCP permission hooks")
		}
		// No hooks are available for this process until acknowledged.
	case <-p.done:
		return nil, fmt.Errorf("claude exited during initialize: %w", p.exitError())
	}
	return p, nil
}

// readLoop is the single reader of stdout. It routes events to the turn the
// process currently serves.
func (c *Conversation) readLoop(p *proc, stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
read:
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev event
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		t := c.turnFor(p)
		if t != nil && t.submitted != nil {
			<-t.submitted
		}
		if t != nil && t.req.Observer != nil {
			switch ev.Type {
			case "assistant", "user", "result":
				t.req.Observer.Output(line)
			case "system":
				if ev.Subtype == "compact_boundary" {
					t.req.Observer.Output(line)
				}
			}
		}

		switch ev.Type {
		case "system":
			if ev.Subtype == "init" {
				if err := c.checkMCP(ev); err != nil {
					p.scanErr = err
					p.in.Close()
					procutil.Kill(p.cmd)
					break read
				}
			}
			if ev.Subtype == "init" && ev.SessionID != "" {
				c.mu.Lock()
				c.nativeID = ev.SessionID
				c.mu.Unlock()
			}
		case "assistant":
			if t != nil && ev.Message != nil && ev.Message.Model != "" {
				t.reported = ev.Message.Model
			}
			c.handleAssistant(t, ev)
		case "user":
			if t != nil && ev.Message != nil {
				for _, block := range ev.Message.Content {
					if block.Type == "tool_result" {
						if t.publishing[block.ToolID] && !block.Failed {
							t.artifacts = harness.Published(t.artifacts, block.Result)
							delete(t.publishing, block.ToolID)
						}
						if t.req.OnTool != nil {
							t.req.OnTool(protocol.ToolEvent{Name: "tool_result", Done: true})
						}
					}
				}
			}
		case "control_response":
			c.handleControlResponse(p, line)
		case "control_request":
			var req harness.TurnRequest
			if t != nil {
				req = t.req
			}
			respondToControlRequest(p.in, ev, req, c.allowed)
		case "result":
			res := &protocol.Result{
				NativeID: ev.SessionID,
				IsError:  ev.IsError,
				NumTurns: ev.NumTurns,
			}
			if t != nil {
				res.Artifacts = t.artifacts
			}
			if ev.Result != nil {
				res.Text = *ev.Result
			}
			if res.Text == "" && t != nil {
				res.Text = strings.TrimSpace(strings.Join(t.texts, "\n\n"))
			}
			if t != nil {
				res.Model = t.reported
			}
			if ev.Usage != nil {
				res.UsageReported = true
				res.Usage = protocol.Usage{
					InputTokens:       ev.Usage.InputTokens,
					OutputTokens:      ev.Usage.OutputTokens,
					CacheReadTokens:   ev.Usage.CacheReadInputTokens,
					CacheCreateTokens: ev.Usage.CacheCreationInputTokens,
				}
			}
			if res.NativeID == "" {
				res.NativeID = c.NativeID()
			}
			if res.NativeID != "" {
				c.mu.Lock()
				c.nativeID = res.NativeID
				c.mu.Unlock()
			}
			c.finishTurn(p, res)
		}
	}

	scanErr := sc.Err()
	if errors.Is(scanErr, os.ErrClosed) {
		scanErr = nil
	}
	if scanErr != nil {
		p.scanErr = scanErr
		p.in.Close()
		procutil.Terminate(p.cmd)
		procutil.WaitGone(p.cmd, int(terminateGrace/time.Millisecond))
		procutil.Kill(p.cmd)
	}
	_ = p.cmd.Wait()
	p.reaped.Store(true)
	c.mu.Lock()
	if c.p == p {
		c.alive = false
	}
	c.mu.Unlock()
	c.finishTurn(p, nil)
	p.markDone()
}

func (c *Conversation) handleAssistant(t *turnState, ev event) {
	if t == nil || ev.Message == nil {
		return
	}
	for i, block := range ev.Message.Content {
		switch block.Type {
		case "text":
			if block.Text == "" {
				continue
			}
			// Dedupe by (message id, block index, length) in case a CLI
			// re-emits the same completed block.
			key := ev.Message.ID + "|" + strconv.Itoa(i) + "|" + strconv.Itoa(len(block.Text))
			if t.seen[key] {
				continue
			}
			t.seen[key] = true
			t.texts = append(t.texts, block.Text)
			if t.req.OnText != nil {
				t.req.OnText(block.Text)
			}
		case "tool_use":
			if block.ID != "" && strings.HasPrefix(block.Name, "mcp__") && strings.HasSuffix(block.Name, "__publish_file") {
				if t.publishing == nil {
					t.publishing = map[string]bool{}
				}
				t.publishing[block.ID] = true
			}
			if t.req.OnTool != nil {
				t.req.OnTool(protocol.ToolEvent{Name: block.Name, Detail: toolDetail(block.Input)})
			}
		}
	}
}

func (c *Conversation) handleControlResponse(p *proc, line []byte) {
	var cr struct {
		Response struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
		} `json:"response"`
	}
	if json.Unmarshal(line, &cr) != nil {
		return
	}
	if cr.Response.RequestID == initRequestID {
		select {
		case p.initAck <- cr.Response.Subtype == "success":
		default:
		}
		return
	}
	c.mu.Lock()
	ch := c.pending[cr.Response.RequestID]
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- cr.Response.Subtype == "success":
		default:
		}
	}
}

func (c *Conversation) turnFor(p *proc) *turnState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn != nil && c.turn.p == p {
		return c.turn
	}
	return nil
}

func (c *Conversation) finishTurn(p *proc, res *protocol.Result) {
	c.mu.Lock()
	t := c.turn
	if t == nil || t.p != p {
		c.mu.Unlock()
		return
	}
	c.turn = nil
	c.mu.Unlock()
	select {
	case t.result <- res:
	default:
	}
}

func (c *Conversation) clearTurn(t *turnState) {
	c.mu.Lock()
	if c.turn == t {
		c.turn = nil
	}
	c.mu.Unlock()
}

func (c *Conversation) hardStop(p *proc) {
	c.mu.Lock()
	if c.p == p {
		c.alive = false
	}
	c.mu.Unlock()
	p.in.Close()
	procutil.Terminate(p.cmd)
	if !procutil.WaitGone(p.cmd, int(terminateGrace/time.Millisecond)) {
		procutil.Kill(p.cmd)
	}
}

func userFrame(prompt string) map[string]any {
	return map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": prompt}},
		},
	}
}
