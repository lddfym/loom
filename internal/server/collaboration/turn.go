package collaboration

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/member/human"
)

type AskOptions struct{ Agent string }

// TurnResult is the outcome of one root turn.
type TurnResult struct {
	Outputs   []string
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
	Usage       protocol.Usage
	Delegated   []Delegation
}

// Delegation is one A2A delivery.
type Delegation struct {
	From, To, Text string
	Depth          int
}

// Ask is the synchronous entry to the same scheduler used by the web API.
func (e *Engine) Ask(ctx context.Context, id, prompt string, opts AskOptions) (*TurnResult, error) {
	s := e.Scheduler
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer func() { stop(); cancel() }()
	s.mu.Lock()
	b, err := e.submit(ctx, id, human.Draft{NewTurn: true, Text: prompt, Agent: opts.Agent}, true)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-b.done:
	case <-ctx.Done():
		s.mu.Lock()
		if s.batches[b.request] == b {
			err = s.workspace.store.UpdateSession(id, func(p *Session) error {
				for _, d := range p.pending() {
					if m := p.Message(d.MessageID); m != nil && m.RequestID == b.request {
						d.State, d.Reason = "skipped", "cancelled"
					}
				}
				return nil
			})
			s.pump(id)
		}
		s.mu.Unlock()
		return nil, errors.Join(ctx.Err(), err)
	}
	return b.primary, b.err
}

func (sc *Scheduler) runTurn(ctx context.Context, s *Session, w *work, j execution.Assignment, plan turnPlan) (out *TurnResult, err error) {
	e, id := sc.workspace, w.RequestID
	th, task := plan.thread, plan.task
	task.ID = w.ID
	if slices.Contains(task.Tools, ai.SendPermission) {
		sc.mu.Lock()
		w.grant, w.grantCtx = rand.Text(), ctx
		task.MemberGrant = w.grant
		sc.mu.Unlock()
		defer func() { sc.mu.Lock(); w.grant = ""; sc.mu.Unlock() }()
	}
	meta := map[string]any{"source": "loom", "version": 2}
	next, _ := json.Marshal(meta)
	meta["agent_id"] = j.Agent
	meta["member_id"] = w.MemberID
	meta["session_id"] = s.ID
	if len(w.Links) > 0 {
		var links []map[string]string
		for _, l := range w.Links {
			if l.ExecutionID != "" {
				links = append(links, map[string]string{"relation": l.Relation, "stream_id": l.ExecutionID})
			}
		}
		if len(links) > 0 {
			meta["links"] = links
		}
	}
	first, _ := json.Marshal(meta)
	task.Record = &protocol.RecordMeta{Group: s.ID, Created: s.CreatedAt.Format(time.RFC3339Nano), First: first, Next: next}
	var accepted bool
	stream := sc.stream(w)
	stream.OnStarted = func() error {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		accepted = true
		w.Inputs[0].State = "delivered"
		if w.StartedAt != nil {
			return sc.save(w)
		}
		return sc.markRunning(w)
	}
	start := time.Now()
	event := TurnEvent{Type: "turn.start", ExecutionID: w.ID, RequestID: id, Agent: j.Agent, Provider: th.Provider, Model: task.Model, Workflow: w.Config.Workflow,
		Detail: fmt.Sprintf("depth=%d handoff_msgs=%d kind=%s", j.Depth, plan.handoffCount, j.Kind)}
	e.event(s.ID, event)
	defer func() {
		event.Type = "turn.end"
		event.DurationMS = time.Since(start).Milliseconds()
		if err != nil {
			event.Error = err.Error()
		}
		e.event(s.ID, event)
	}()

	var deliveryErr error
	settle := func(mid, state, reason string) {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		if mid != w.PendingID {
			return
		}
		w.Inputs[w.AppendIndex].State = state
		w.Pending, w.PendingID = "", ""
		w.Error = reason
		if deliveryErr == nil {
			deliveryErr = sc.save(w)
		}
		if deliveryErr == nil && state == "delivered" {
			sc.pump(s.ID)
		}
	}
	stream.OnDelivered = func(m protocol.Supplement) { settle(m.ID, "delivered", "") }
	stream.OnRejected = func(mid, why string) { settle(mid, "rejected", why) }
	stream.OnUnknown = func(mid string) { settle(mid, "unknown", "追加交付未知") }
	stream.OnTool = func(tool protocol.ToolEvent) {
		kind := "tool.start"
		if tool.Done {
			kind = "tool.end"
		}
		// Only the operation name belongs in the public timeline. Arguments and results may contain secrets.
		e.event(s.ID, TurnEvent{ExecutionID: task.ID, RequestID: id, Agent: j.Agent, Type: kind, Detail: tool.Name})
	}
	res, runErr := plan.executor.Execute(ctx, task, stream)
	if deliveryErr != nil {
		return nil, errors.Join(protocol.ErrUnknown, deliveryErr)
	}
	if !accepted && errors.Is(runErr, protocol.ErrNativeSessionUnavailable) {
		sc.mu.Lock()
		for i := range w.Inputs {
			if w.Inputs[i].State != "delivered" {
				w.Inputs[i].State = "rejected"
			}
		}
		w.PendingID, w.Pending = "", ""
		sc.mu.Unlock()
		return nil, runErr
	}
	if !accepted && runErr != nil {
		return nil, runErr
	}
	if res == nil {
		if runErr == nil {
			runErr = fmt.Errorf("empty result from %s", th.Provider)
		}
		res = &protocol.Result{}
	}
	event.ReportedModel = res.Model
	event.UsageReported = res.UsageReported
	event.InputTokens = res.Usage.InputTokens
	event.OutputTokens = res.Usage.OutputTokens
	if res.IsError && runErr == nil {
		runErr = fmt.Errorf("runtime %q: %s", th.Provider, res.Text)
	}
	text := strings.TrimSpace(res.Text)

	kind := "reply"
	if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
		kind = "interrupted"
	} else if runErr != nil {
		kind = "error"
	}
	if res.NativeID != "" {
		th.NativeID = res.NativeID
	}
	th.Model = task.Model
	w.thread = th
	out = &TurnResult{Outputs: res.Artifacts, RequestID: id, SessionID: s.ID, Agent: j.Agent, Provider: th.Provider, Model: task.Model,
		Workflow: w.Config.Workflow, Text: text, NativeID: th.NativeID, Usage: res.Usage, Handoff: plan.handoffCount > 0,
		Interrupted: kind == "interrupted", IsError: kind == "error"}
	return out, runErr
}
