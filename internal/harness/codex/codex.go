// Package codex adapts the OpenAI Codex CLI through `codex exec --json`.
//
// Unlike Claude, `exec` is one process per turn: the native thread id emitted
// in `thread.started` is persisted by the engine, and the next turn resumes it
// with `codex exec resume <id>`. Loom therefore gets native context continuity
// but no soft interrupt and no mid-turn injection; those capabilities are
// declared false and degraded by the engine.
//
// This adapter targets the documented exec JSONL surface. Codex's long-lived
// app-server (JSON-RPC `thread/start`, `turn/start`, `turn/steer`,
// `turn/interrupt`) is the upgrade path if those capabilities become required;
// it can replace this file without touching the engine.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"loom/internal/harness"
	"loom/internal/procutil"
	"loom/internal/runtime"
)

const killGrace = 2 * time.Second

// Provider is one configured Codex CLI.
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
func (p *Provider) Capabilities() runtime.Capabilities {
	return runtime.Capabilities{
		Streaming:       true, // item-level, not token-level
		SoftInterrupt:   false,
		Steer:           false,
		LiveModelSwitch: false,
		NativeResume:    true,
	}
}

// Models implements harness.Runner.
func (p *Provider) Models() []string { return append([]string(nil), p.spec.Models...) }

// Open implements harness.Runner.
func (p *Provider) Open(ctx context.Context, opts harness.OpenOptions) (harness.Conversation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Model == "" {
		opts.Model = p.spec.DefaultModel
	}
	services, err := harness.ResolveMCP(p.spec, opts.Tools)
	if err != nil {
		return nil, err
	}
	return &Conversation{mcp: mcpArgs(services), spec: p.spec, open: opts, model: opts.Model, nativeID: opts.ResumeID}, nil
}

// Conversation is the resumable state of one Codex native thread.
type Conversation struct {
	mcp  []string
	spec harness.Spec
	open harness.OpenOptions

	mu       sync.Mutex
	model    string
	nativeID string
	closed   bool
	running  *exec.Cmd
	seeded   bool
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

// SetModel implements harness.Conversation. Codex cannot change a model
// inside a live native thread through exec, so the next turn simply starts a
// new process with the new --model and the same thread id.
func (c *Conversation) SetModel(_ context.Context, model string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if model != "" {
		c.model = model
	}
	return nil
}

// Interrupt implements harness.Conversation by stopping the current process
// group. The native thread remains resumable.
func (c *Conversation) Interrupt() error {
	c.mu.Lock()
	cmd := c.running
	c.mu.Unlock()
	if cmd == nil {
		return nil
	}
	procutil.Terminate(cmd)
	if !procutil.WaitGone(cmd, int(killGrace/time.Millisecond)) {
		procutil.Kill(cmd)
	}
	return nil
}

// Close implements harness.Conversation.
func (c *Conversation) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	cmd := c.running
	c.mu.Unlock()
	if cmd != nil {
		procutil.Terminate(cmd)
		procutil.WaitGone(cmd, int(killGrace/time.Millisecond))
		procutil.Kill(cmd)
	}
	return nil
}

// Turn implements harness.Conversation. It spawns one `codex exec` process
// for this turn and parses its JSONL events.
func (c *Conversation) Turn(ctx context.Context, req harness.TurnRequest) (*runtime.Result, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("conversation is closed")
	}
	model := c.model
	nativeID := c.nativeID
	c.mu.Unlock()
	prompt := c.decorate(req.Prompt)

	args := c.buildArgs(model, nativeID, prompt)
	cmd := harness.Command(c.spec, c.open, args)
	procutil.SetProcessGroup(cmd)
	stderr := &procutil.LockedBuffer{}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", c.spec.Command, err)
	}

	c.mu.Lock()
	c.running = cmd
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.running == cmd {
			c.running = nil
		}
		c.mu.Unlock()
	}()

	// Cancellation kills the process group; exec emits no terminal event on
	// interrupt, so the synthetic result below is the source of truth.
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			procutil.Terminate(cmd)
			if !procutil.WaitGone(cmd, int(killGrace/time.Millisecond)) {
				procutil.Kill(cmd)
			}
		case <-watchDone:
		}
	}()

	res, runErr := c.readEvents(ctx, cmd, stdout, req)
	close(watchDone)
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if runErr != nil || waitErr != nil {
		if runErr == nil {
			runErr = waitErr
		}
		if tail := strings.TrimSpace(stderr.Tail(1500)); tail != "" {
			return res, fmt.Errorf("%w: %s", runErr, tail)
		}
		return res, runErr
	}
	if res.IsError {
		msg := res.Text
		if msg == "" {
			msg = "codex turn failed"
		}
		if tail := strings.TrimSpace(stderr.Tail(1500)); tail != "" {
			msg += ": " + tail
		}
		return res, errors.New(msg)
	}
	return res, nil
}

// decorate prepends the system prompt on the first turn of this process
// lifetime. A resumed thread that gets a new workflow on app restart sees the
// new instructions once; repeating them every turn would waste context.
func (c *Conversation) decorate(prompt string) string {
	c.mu.Lock()
	seeded := c.seeded
	c.mu.Unlock()
	if seeded || strings.TrimSpace(c.open.SystemPrompt) == "" {
		return prompt
	}
	return "[Loom system context]\n" + c.open.SystemPrompt + "\n\n[User message]\n" + prompt
}

func (c *Conversation) markSeeded() {
	c.mu.Lock()
	c.seeded = true
	c.mu.Unlock()
}

func (c *Conversation) buildArgs(model, nativeID, prompt string) []string {
	// Parent `exec` options, then the optional resume subcommand, then the
	// prompt. Options come from config first so a user can override defaults.
	args := append([]string(nil), c.spec.Args...)
	args = append(args, "exec", "--json", "--skip-git-repo-check")
	if c.open.Cwd != "" {
		args = append(args, "-C", c.open.Cwd)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if c.open.PermissionMode != "" {
		args = append(args, "--sandbox", c.open.PermissionMode)
	}
	args = append(args, c.spec.ExtraArgs...)
	args = append(args, c.mcp...)
	if nativeID != "" {
		args = append(args, "resume", nativeID)
	}
	if strings.HasPrefix(prompt, "-") {
		args = append(args, "--")
	}
	args = append(args, prompt)
	return args
}

func (c *Conversation) readEvents(ctx context.Context, cmd *exec.Cmd, stdout io.Reader, req harness.TurnRequest) (*runtime.Result, error) {
	res := &runtime.Result{}
	var texts []string
	seenText := map[string]string{}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev cxEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if req.OnEvent != nil {
			req.OnEvent(harness.Event{Kind: ev.Type, Raw: append(json.RawMessage(nil), line...)})
		}
		if ev.Model != "" {
			res.Model = ev.Model
		}
		switch ev.Type {
		case "thread.started":
			if ev.ThreadID != "" {
				c.mu.Lock()
				c.nativeID = ev.ThreadID
				c.mu.Unlock()
				res.NativeID = ev.ThreadID
			}
			c.markSeeded()
		case "item.started", "item.updated", "item.completed":
			if ev.Item == nil {
				continue
			}
			c.handleItem(ev.Item, req, &texts, seenText)
		case "turn.completed":
			if ev.Usage != nil {
				res.UsageReported = true
				res.Usage = runtime.Usage{
					InputTokens:     ev.Usage.InputTokens,
					OutputTokens:    ev.Usage.OutputTokens,
					CacheReadTokens: ev.Usage.CachedInputTokens,
				}
			}
			res.Text = strings.TrimSpace(strings.Join(texts, "\n\n"))
			c.markSeeded()
			return res, nil
		case "turn.failed", "error":
			res.IsError = true
			res.Text = firstNonEmpty(ev.Message, errorMessage(ev.Error))
			if res.Text == "" {
				res.Text = strings.TrimSpace(strings.Join(texts, "\n\n"))
			}
			return res, nil
		}
	}
	if err := sc.Err(); err != nil {
		return res, fmt.Errorf("read codex stream: %w", err)
	}
	// No terminal event: process died or was interrupted.
	res.Text = strings.TrimSpace(strings.Join(texts, "\n\n"))
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, errors.New("codex exited without turn.completed")
}

func (c *Conversation) handleItem(item *cxItem, req harness.TurnRequest, texts *[]string, seen map[string]string) {
	switch item.Type {
	case "agent_message":
		if item.Text == "" {
			return
		}
		prev := seen[item.ID]
		if item.Text == prev {
			return
		}
		// Emit only the new suffix when the CLI updates a message in place.
		if strings.HasPrefix(item.Text, prev) && req.OnText != nil {
			req.OnText(item.Text[len(prev):])
		} else if prev == "" && req.OnText != nil {
			req.OnText(item.Text)
		}
		seen[item.ID] = item.Text
		if item.Status == "completed" || item.Status == "" {
			// Replace the item's contribution in the final text.
			found := false
			for i, t := range *texts {
				if t == prev && prev != "" {
					(*texts)[i] = item.Text
					found = true
					break
				}
			}
			if !found {
				*texts = append(*texts, item.Text)
			}
		}
	case "command_execution":
		if req.OnTool != nil {
			req.OnTool(runtime.ToolEvent{Name: "command", Detail: item.Command, Done: item.Status == "completed"})
		}
	case "file_change":
		if req.OnTool != nil {
			req.OnTool(runtime.ToolEvent{Name: "file_change", Detail: item.Path, Done: item.Status == "completed"})
		}
	case "mcp_tool_call":
		if req.OnTool != nil {
			req.OnTool(runtime.ToolEvent{Name: "mcp:" + item.Server, Detail: item.Tool, Done: item.Status == "completed"})
		}
	}
}

// --- wire ------------------------------------------------------------------

type cxEvent struct {
	Model    string          `json:"model"`
	Type     string          `json:"type"`
	ThreadID string          `json:"thread_id,omitempty"`
	Item     *cxItem         `json:"item,omitempty"`
	Usage    *cxUsage        `json:"usage,omitempty"`
	Message  string          `json:"message,omitempty"`
	Error    json.RawMessage `json:"error,omitempty"`
}

type cxItem struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Text             string `json:"text,omitempty"`
	Command          string `json:"command,omitempty"`
	AggregatedOutput string `json:"aggregated_output,omitempty"`
	ExitCode         *int   `json:"exit_code,omitempty"`
	Status           string `json:"status,omitempty"`
	Path             string `json:"path,omitempty"`
	Server           string `json:"server,omitempty"`
	Tool             string `json:"tool,omitempty"`
}

type cxUsage struct {
	InputTokens       int `json:"input_tokens"`
	CachedInputTokens int `json:"cached_input_tokens"`
	OutputTokens      int `json:"output_tokens"`
}

func errorMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Message
	}
	return string(raw)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
