package collaboration

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"loom/internal/runtime"
)

// AskOptions provides a default recipient and observes the batch.
type AskOptions struct {
	Wake        bool
	Agent       string
	OnText      func(agent, text string)
	OnTurnEnd   func(agent string, err error)
	OnTurnStart func(agent, kind string, depth int)
	OnTool      func(runtime.ToolEvent)
}

// TurnResult is the outcome of one root turn.
type TurnResult struct {
	RequestID string
	SessionID string
	Agent     string
	Provider  string
	Model     string
	Workflow  string
	Text      string
	NativeID  string

	IsError     bool
	Interrupted bool
	Handoff     bool
	Usage       runtime.Usage
	Delegated   []Delegation
}

// Delegation is one A2A delivery.
type Delegation struct {
	From, To, Text string
	Depth          int
}

// Ask runs one user turn. Turns are serialized per session; a second
// concurrent Ask returns ErrBusy. Cancelling ctx soft-interrupts.
func (e *Engine) Ask(ctx context.Context, sessionID, prompt string, opts AskOptions) (*TurnResult, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, fmt.Errorf("empty prompt")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if e.cfg.TurnTimeout > 0 {
		tctx, tcancel := context.WithTimeout(ctx, e.cfg.TurnTimeout)
		defer tcancel()
		ctx = tctx
	}

	e.mu.Lock()
	if e.active[sessionID] != nil {
		e.mu.Unlock()
		return nil, ErrBusy
	}
	e.active[sessionID] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.active, sessionID)
		e.mu.Unlock()
	}()

	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return nil, err
	}
	requestID := NewUUID()
	remaining := e.cfg.A2A.MaxTurns
	fallback := opts.Agent
	if fallback == "" {
		fallback = sess.DefaultAgent
	}
	jobs, err := e.assignments(sess, prompt, fallback)
	if err != nil {
		return nil, err
	}
	if opts.Wake {
		jobs[0].kind = "wake"
	}
	return e.dispatch(ctx, sess, jobs, opts, requestID, &remaining)
}

func (e *Engine) runTurn(ctx context.Context, s *Session, j job, opts AskOptions, id string) (out *TurnResult, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plan, err := e.plan(s, j)
	if err != nil {
		return nil, err
	}
	th, task := plan.thread, plan.task
	role := "user"
	if j.kind == "wake" || j.kind == "use" {
		role = "system"
	}
	input, err := e.store.AppendMessage(Message{
		SessionID: s.ID, RequestID: id, Agent: j.agent, Provider: th.Provider, Model: task.Model,
		Role: role, Kind: j.kind, Text: j.text, From: j.from, Depth: j.depth, Evidence: plan.evidence,
	})
	if err != nil {
		return nil, err
	}
	start := time.Now()
	event := TurnEvent{Type: "turn.start", RequestID: id, Agent: j.agent, Provider: th.Provider, Model: task.Model, Workflow: s.Workflow,
		Detail: fmt.Sprintf("depth=%d handoff_msgs=%d kind=%s", j.depth, plan.handoffCount, j.kind)}
	e.event(s.ID, event)
	defer func() {
		event.Type = "turn.end"
		event.DurationMS = time.Since(start).Milliseconds()
		if err != nil {
			event.Error = err.Error()
		}
		e.event(s.ID, event)
	}()

	var partial strings.Builder
	res, runErr := plan.executor.Execute(ctx, task, runtime.Stream{OnTool: opts.OnTool, OnText: func(text string) {
		partial.WriteString(text)
		if opts.OnText != nil {
			opts.OnText(j.agent, text)
		}
	}})
	if res == nil {
		if runErr == nil {
			runErr = fmt.Errorf("empty result from %s", th.Provider)
		}
		res = &runtime.Result{}
	}
	event.ReportedModel = res.Model
	event.UsageReported = res.UsageReported
	event.InputTokens = res.Usage.InputTokens
	event.OutputTokens = res.Usage.OutputTokens
	if res.IsError && runErr == nil {
		runErr = fmt.Errorf("runtime %q: %s", th.Provider, res.Text)
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		text = strings.TrimSpace(partial.String())
	}
	kind, title := "reply", ""
	switch {
	case ctx.Err() != nil:
		kind, runErr = "interrupted", ctx.Err()
	case runErr != nil:
		kind = "error"
	default:
		// Do not advance past a concurrent peer's unseen message.
		th.LastSeq = s.LastSeq
		if input.Seq == th.LastSeq+1 {
			th.LastSeq = input.Seq
		}
		if j.primary && !opts.Wake && j.use == nil {
			title = deriveTitle(j.text)
		}
	}
	th.NativeID = res.NativeID
	th.Model = task.Model
	if text != "" {
		reply, saveErr := e.store.AppendMessage(Message{SessionID: s.ID, RequestID: id, Agent: j.agent,
			Provider: th.Provider, Model: task.Model, Role: "assistant", Kind: kind, Text: text, Depth: j.depth})
		if saveErr != nil {
			return nil, errors.Join(runErr, saveErr)
		}
		if runErr == nil && reply.Seq == th.LastSeq+1 {
			th.LastSeq = reply.Seq
		}
	}
	out = &TurnResult{RequestID: id, SessionID: s.ID, Agent: j.agent, Provider: th.Provider, Model: task.Model,
		Workflow: s.Workflow, Text: text, NativeID: th.NativeID, Usage: res.Usage, Handoff: plan.handoffCount > 0,
		Interrupted: kind == "interrupted", IsError: kind == "error"}
	return out, errors.Join(runErr, e.store.SaveThread(s.ID, th, title))
}
