package harness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"loom/internal/api/execution"
	"loom/internal/runtime/recorder"
)

type Resource struct {
	conv      Conversation
	dir       string
	canSwitch bool
	binding   protocol.ExecutionRequest
	IdleSince time.Time
}

// Sharing a native ID alone is insufficient. A process retains its startup
// instructions, MCP grants and working directory for its entire lifetime.
func (p *Resource) Matches(t protocol.ExecutionRequest) bool {
	a := p.binding
	// A CLI process can retain MCP credentials for its entire lifetime.
	if a.MemberGrant != "" || t.MemberGrant != "" {
		return false
	}
	if health, ok := p.conv.(interface{ Alive() bool }); ok && !health.Alive() {
		return false
	}
	if (a.Publisher == nil) != (t.Publisher == nil) || a.Publisher != nil && *a.Publisher != *t.Publisher {
		return false
	}
	sameModel := a.Model == t.Model || p.canSwitch && t.Model != ""
	return t.ResumeID != "" && p.conv.NativeID() == t.ResumeID &&
		a.Cwd == t.Cwd && sameModel && a.Effort == t.Effort && a.SystemPrompt == t.SystemPrompt && slices.Equal(a.Tools, t.Tools)
}

func (l Local) Validate(t *protocol.ExecutionRequest) error {
	if t.Model == "" {
		t.Model = l.DefaultModel
	}
	if strings.HasPrefix(t.ResumeID, "-") || strings.HasPrefix(t.Model, "-") {
		return errors.New("invalid resume ID or model")
	}

	m := l.Profiles[t.Model]
	// A CLI can expose the capabilities of its default alias without
	// requiring an explicit --model argument.
	if t.Model == "" && l.Profiles["default"].ResolvedModel != "" {
		m = l.Profiles["default"]
	}
	if t.Effort == "" {
		t.Effort = m.DefaultEffort
	}
	if t.Effort != "" && (!slices.Contains(m.Efforts, t.Effort) || strings.ContainsAny(t.Effort, " -\t\r\n\"")) {
		return fmt.Errorf("unsupported reasoning effort %q for %q", t.Effort, t.Model)
	}
	return nil
}

func (p *Resource) Close() error { return p.conv.Close() }
func Bind(c Conversation, t protocol.ExecutionRequest) *Resource {
	t.ReadGrants = nil
	t.Prompt = ""
	t.Record = nil
	t.Artifacts = nil
	return &Resource{conv: c, binding: t, dir: t.Cwd}
}

type Completion struct {
	ID       string
	Startup  time.Duration
	Resource *Resource
	Result   *protocol.Result
	Err      error
}

// Execute owns the reserved resource until it returns, including all native I/O.
func (l Local) Execute(ctx context.Context, t protocol.ExecutionRequest, proc *Resource, stream protocol.Stream) (out Completion) {
	var started time.Time

	out.ID = t.ID
	rec := recorder.New(l.Writer, t.ID, t.Record)
	defer func() { rec.Finish(out.Result, t, out.Err) }()
	dir := t.Cwd
	if proc != nil && (!proc.Matches(t) || proc.dir != dir) {
		if out.Err = proc.conv.Close(); out.Err != nil {
			return
		}
		proc = nil
	}
	if proc != nil && proc.binding.Model != t.Model {
		if err := proc.conv.SetModel(ctx, t.Model); err != nil {
			out.Err = errors.Join(err, proc.conv.Close())
			return
		}
		proc.binding.Model = t.Model
	}
	if proc == nil {
		var env []string
		if l.ToolEnv != nil {
			env = l.ToolEnv(t.Tools)
		}
		started = time.Now()
		conv, err := l.Adapter.Open(ctx, OpenOptions{
			MemberGrant: t.MemberGrant, Publisher: t.Publisher, Env: env, Tools: t.Tools, Cwd: dir, PermissionMode: l.Permission,
			Model: t.Model, Effort: t.Effort, ResumeID: t.ResumeID, SystemPrompt: t.SystemPrompt,
		})
		if err != nil {
			out.Err = fmt.Errorf("harness %q: %w", t.Harness, err)
			return
		}
		if ready, ok := conv.(interface{ Start(context.Context) error }); ok {
			if err := ready.Start(ctx); err != nil {
				out.Err = errors.Join(err, conv.Close())
				return
			}
		}
		if l.Adapter.Capabilities().Persistent {
			out.Startup = time.Since(started)
		}
		proc = Bind(conv, t)
		proc.canSwitch = l.Adapter.Capabilities().LiveModelSwitch
	}
	steer := stream.Steer
	if h, ok := proc.conv.(interface{ CanSteer() bool }); ok && !h.CanSteer() {
		steer = nil
	}
	if stream.TakeInput != nil {
		t.Prompt = stream.TakeInput(steer != nil)
	}
	stream.OnState("running", steer != nil)
	res, err := proc.conv.Turn(ctx, TurnRequest{Observer: rec, OnRejected: stream.OnRejected,
		OnReady: func() {
			if stream.OnReady != nil {
				stream.OnReady()
			}
			if !started.IsZero() {
				out.Startup = time.Since(started)
			}
		}, Prompt: t.Prompt, Supplement: steer,
		OnSupplementDelivered: func(msg protocol.Supplement, _ string) { stream.OnDelivered(msg) }, OnText: stream.OnText, OnTool: stream.OnTool,
	})
	if res == nil {
		res = &protocol.Result{}
	}
	if res.NativeID == "" {
		res.NativeID = proc.conv.NativeID()
	}
	out.Result = res
	caps := l.Adapter.Capabilities()
	reusable := t.MemberGrant == "" && caps.Persistent && res.NativeID != "" && !res.IsError
	if health, ok := proc.conv.(interface{ Alive() bool }); ok && !health.Alive() {
		reusable = false
	}
	if reusable && (err == nil || errors.Is(err, context.Canceled) && caps.SoftInterrupt) {
		out.Resource = proc
	} else {
		err = errors.Join(err, proc.conv.Close())
	}
	out.Err = err
	return
}

// Evict uses the scheduler's best pending score for each idle resource.
// Idle resources are ordered by age, so ties retire the oldest.
func Evict(keep []time.Duration) int {
	if len(keep) == 0 {
		return -1
	}
	index := 0
	for k := range keep {
		if keep[k] < keep[index] {
			index = k
		}
	}
	return index
}
