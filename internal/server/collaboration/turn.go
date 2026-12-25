package collaboration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/execution"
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
	s.mu.Lock()
	b, err := s.submit(ctx, submission{ID: id, Text: prompt, Agent: opts.Agent}, true)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-b.done:
	case <-ctx.Done():
		s.mu.Lock()
		s.pump(id)
		s.mu.Unlock()
		<-b.done
	}
	return b.primary, b.err
}

func (sc *Scheduler) runTurn(ctx context.Context, s *Session, w *work, j execution.Assignment, plan turnPlan) (out *TurnResult, err error) {
	e, id := sc.Engine, w.RequestID
	th, task := plan.thread, plan.task
	task.ID = w.ID
	task.Artifacts = j.Artifacts
	meta := map[string]any{"source": "loom", "version": 1, "execution_id": w.ID}
	next, _ := json.Marshal(meta)
	meta["agent_id"] = j.Agent
	meta["session_id"] = s.ID
	if len(w.Links) > 0 {
		meta["links"] = w.Links
	}
	first, _ := json.Marshal(meta)
	task.Record = &protocol.RecordMeta{Group: s.ID, Created: s.CreatedAt.Format(time.RFC3339Nano), First: first, Next: next}
	var input *Message
	stream := sc.stream(w)
	stream.OnStarted = func() error {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		sc.release(w)
		if input != nil {
			return nil
		}
		if w.State != "cancelling" {
			w.State = "running"
		}

		w.StartedAt = now()
		if err := sc.save(w); err != nil {
			return err
		}
		role := "user"
		if j.Kind == "wake" || j.Kind == "use" {
			role = "system"
		}
		var saveErr error
		input, saveErr = e.store.AppendMessage(Message{
			ID: "input-" + w.ID, SessionID: s.ID, RequestID: id, SourceID: w.MessageID, ExecutionID: w.ID, Agent: j.Agent, Provider: th.Provider, Model: task.Model,
			Role: role, Kind: j.Kind, Text: j.Input, From: j.From, Depth: j.Depth, Evidence: plan.evidence,
		})
		return saveErr
	}
	start := time.Now()
	event := TurnEvent{Type: "turn.start", ExecutionID: w.ID, RequestID: id, Agent: j.Agent, Provider: th.Provider, Model: task.Model, Workflow: s.Workflow,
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
	stream.OnDelivered = func(msg protocol.Supplement) {
		text := msg.Text
		sc.mu.Lock()
		defer sc.mu.Unlock()
		if w.Pending != text || w.PendingID != msg.ID {
			return
		}
		_, deliveryErr = e.store.AppendMessage(Message{ID: w.PendingID, ExecutionID: w.ID, SessionID: s.ID, RequestID: id, Agent: j.Agent, Provider: th.Provider, Model: task.Model, Role: "user", Kind: "steer", Text: text})
		if deliveryErr == nil {
			w.Pending = ""
			w.PendingID = ""
			deliveryErr = sc.save(w)
		}
	}
	stream.OnRejected = func(id, reason string) {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		if w.PendingID == id {
			w.Error = "插话未送达：" + reason
			w.Pending = ""
			w.PendingID = ""
			deliveryErr = sc.save(w)
		}
	}
	stream.OnTool = func(tool protocol.ToolEvent) {
		kind := "tool.start"
		if tool.Done {
			kind = "tool.end"
		}
		// Only the operation name belongs in the public timeline. Arguments and results may contain secrets.
		e.event(s.ID, TurnEvent{ExecutionID: task.ID, RequestID: id, Agent: j.Agent, Type: kind, Detail: tool.Name})
	}
	res, runErr := plan.executor.Execute(ctx, task, stream)
	runErr = errors.Join(runErr, deliveryErr)
	if input == nil && runErr != nil {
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
	if text == "" {
		text = strings.TrimSpace(w.text.String())
	}
	kind, title := "reply", ""
	switch {
	case errors.Is(runErr, context.Canceled), errors.Is(runErr, context.DeadlineExceeded):
		kind = "interrupted"
	case runErr != nil:
		kind = "error"
	default:
		// Do not advance past a concurrent peer's unseen message.
		th.LastSeq = s.LastSeq
		if input != nil && input.Seq == th.LastSeq+1 {
			th.LastSeq = input.Seq
		}
		if j.Primary && j.Kind != "wake" && j.Selection == nil {
			title = deriveTitle(j.Input)
		}
	}
	if res.NativeID != "" {
		th.NativeID = res.NativeID
	}
	th.Model = task.Model
	if text != "" && !errors.Is(runErr, protocol.ErrUnknown) {
		reply, saveErr := e.store.AppendMessage(Message{ID: w.ID, SessionID: s.ID, RequestID: id, ExecutionID: w.ID, Agent: j.Agent,
			Provider: th.Provider, Model: task.Model, Role: "assistant", Kind: kind, Text: text, Depth: j.Depth})
		if saveErr != nil {
			return nil, errors.Join(runErr, saveErr)
		}
		if runErr == nil && reply.Seq == th.LastSeq+1 {
			th.LastSeq = reply.Seq
		}
	}
	out = &TurnResult{Outputs: res.Artifacts, RequestID: id, SessionID: s.ID, Agent: j.Agent, Provider: th.Provider, Model: task.Model,
		Workflow: s.Workflow, Text: text, NativeID: th.NativeID, Usage: res.Usage, Handoff: plan.handoffCount > 0,
		Interrupted: kind == "interrupted", IsError: kind == "error"}
	return out, errors.Join(runErr, e.store.SaveThread(s.ID, th, title))
}
