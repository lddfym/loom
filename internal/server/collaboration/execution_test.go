package collaboration_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/interaction/standard"
)

func waitFor(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for execution")
		}
		time.Sleep(time.Millisecond)
	}
}

func records(t *testing.T, h *fixture, id string) []execution.Execution {
	t.Helper()
	s, err := h.eng.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Executions
}

func TestExecutionQueueAndConfigBoundary(t *testing.T) {
	started := make(chan string, 3)
	release := make(chan struct{}, 3)
	p := &fakeProvider{name: "dev", respond: func(prompt, model string) string {
		started <- model
		<-release
		return "done"
	}}
	h := newHarness(t, p)
	sc := h.eng
	defer sc.Close()
	defer close(release)
	id := h.newSession(t, p.name).ID
	ask := func(agent, text string) {
		if err := sc.Start(id, agent, text); err != nil {
			t.Fatal(err)
		}
	}
	ask("main", "one")
	waitFor(t, func() bool { return len(started) > 0 })
	if <-started != "m1" {
		t.Fatal("wrong initial model")
	}
	first := records(t, h, id)[0]
	ask("main", "not sent")
	ask("main", "last")
	ask("reviewer", "peer")
	waitFor(t, func() bool { return len(started) > 0 })
	<-started
	x := records(t, h, id)
	saved, _ := h.eng.GetSession(id)
	if len(x) != 2 || x[1].State != "running" || saved.Deliveries[1].State != "pending" || saved.Deliveries[2].Attempt != "" {
		t.Fatal(saved)
	}
	if err := sc.Withdraw(id, first.MessageID); err == nil {
		t.Fatal("running message withdrawn")
	}
	if err := sc.Withdraw(id, saved.Deliveries[1].MessageID); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SwitchProvider(id, "main", "dev", "cli", "m2", "high"); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}

	select {
	case release <- struct{}{}:
	case <-time.After(2 * time.Second):
		t.Fatal("missing peer")
	}
	waitFor(t, func() bool { return len(started) > 0 })
	if <-started != "m2" {
		t.Fatal("pending execution ignored new config")
	}
	if err := sc.Interrupt(id, first.ID); err == nil {
		t.Fatal("stale stop was accepted")
	}
	release <- struct{}{}
	waitFor(t, func() bool { return !sc.Active(id) })
	x = records(t, h, id)
	if x[0].Config.Model != "m1" || len(x) != 3 || x[2].State != "completed" || x[2].Config.Effort != "high" || x[2].ID != p.tasks[2].ID {
		t.Fatal(x)
	}
	msgs, _ := h.eng.Messages(id)
	for _, m := range msgs {
		if strings.Contains(m.Text, "not sent") {
			t.Fatal(m)
		}
	}
	for _, q := range p.prompts() {
		if strings.Contains(q, "not sent") {
			t.Fatal(q)
		}
	}
}

type gated struct {
	*fakeProvider
	queued chan protocol.ExecutionRequest
	grant  chan struct{}
}

func (g *gated) Execute(ctx context.Context, t protocol.ExecutionRequest, st protocol.Stream) (*protocol.Result, error) {
	st.OnState("queued", false)
	g.queued <- t
	select {
	case <-g.grant:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	if err := st.OnStarted(); err != nil {
		return nil, err
	}
	return &protocol.Result{Text: "processed"}, nil
}

type lostRuntime struct {
	*fakeProvider
	receipt *protocol.Frame
}

func (r *lostRuntime) Execute(_ context.Context, t protocol.ExecutionRequest, st protocol.Stream) (*protocol.Result, error) {
	if err := st.OnStarted(); err != nil {
		return nil, err
	}
	st.OnText("partial")
	return nil, protocol.ErrUnknown
}
func (r *lostRuntime) Receipt(id string) (protocol.Frame, bool) {
	if r.receipt == nil || id != r.receipt.ID {
		return protocol.Frame{}, false
	}
	return *r.receipt, true
}
func (r *lostRuntime) Acknowledge(id string) { r.receipt = nil }

func TestUnknownBlocksOnlyItsAgentAndSurvivesRestart(t *testing.T) {
	for _, manual := range []bool{false, true} {
		p := &fakeProvider{name: "dev", respond: func(q, m string) string { return "after" }}
		h := newHarness(t, p)
		id := h.newSession(t, p.name).ID
		lost := &lostRuntime{fakeProvider: p}
		h.runners[p.name] = lost
		sc := h.eng
		if _, err := h.eng.Ask(context.Background(), id, "first", collaboration.AskOptions{}); !errors.Is(err, protocol.ErrUnknown) {
			t.Fatal(err)
		}
		if err := sc.Start(id, "main", "next"); err != nil {
			t.Fatal(err)
		}
		x := records(t, h, id)
		if x[0].State != "unknown" || x[0].Partial != "partial" || len(x) != 1 {
			t.Fatal(x)
		}
		sc.Close()
		if manual {
			h.runners[p.name] = p
		}
		h.eng = collaboration.New(context.Background(), h.cfg, h.store, h.runners, knowledge.NewWorkflows(""), recent.Policy{}, standard.Policy{})
		sc = h.eng
		if err := sc.Restore(); err != nil {
			t.Fatal(err)
		}
		if len(records(t, h, id)) != 1 {
			t.Fatal("work restarted without confirmation")
		}
		if manual {
			if err := sc.Confirm(id, x[0].ID); err != nil {
				t.Fatal(err)
			}
		} else {
			lost.receipt = new(protocol.Frame)
			*lost.receipt = protocol.End(x[0].ID, 0, &protocol.Result{Text: "recovered"}, "", false)
			lost.receipt.ResolvedCwd = "/dev/test"
			// Reconcile the prior execution, letting the next one use the same protocol.
			if err := sc.Restore(); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, func() bool { return !sc.Active(id) })
		if err := sc.Restore(); err != nil {
			t.Fatal(err)
		}
		result := records(t, h, id)
		msgs, _ := h.eng.Messages(id)
		if manual && (!result[0].Confirmed || result[1].State != "completed" || len(p.tasks) != 1) {
			t.Fatal(result)
		}
		if !manual && (result[0].ResolvedCwd != "/dev/test" || result[0].State != "completed" || len(msgs) != 3 || msgs[2].Text != "recovered") {
			t.Fatal(result, msgs)
		}
		sc.Close()
	}
}

func TestMultiRuntimeWithdrawalCutoff(t *testing.T) {
	a, b := &fakeProvider{name: "first"}, &fakeProvider{name: "second"}
	h := newHarness(t, a, b)
	sc := h.eng
	defer sc.Close()
	left := &gated{a, make(chan protocol.ExecutionRequest, 1), make(chan struct{}, 1)}
	right := &gated{b, make(chan protocol.ExecutionRequest, 1), make(chan struct{}, 1)}
	h.runners[a.name], h.runners[b.name] = left, right
	id := h.newSession(t, a.name).ID
	if err := h.eng.SwitchProvider(id, "reviewer", b.name, "cli", "m1", ""); err != nil {
		t.Fatal(err)
	}
	confirmDir(t, h, id, "reviewer")
	if err := sc.Start(id, "", "@main first\n@reviewer second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(left.queued) == 1 && len(right.queued) == 1 })
	xs := records(t, h, id)
	if xs[0].MessageID != xs[1].MessageID || sc.Withdraw(id, xs[0].MessageID) == nil {
		t.Fatal("submitted message withdrawn")
	}
	right.grant <- struct{}{}
	left.grant <- struct{}{}
	waitFor(t, func() bool { return !sc.Active(id) })
	for _, x := range records(t, h, id) {
		if x.State != "completed" {
			t.Fatal(x)
		}
	}
}

func TestReconcileMissingAppend(t *testing.T) {
	p := &fakeProvider{name: "dev"}
	h := newHarness(t, p)
	sc := h.eng
	defer sc.Close()
	id := h.newSession(t, p.name).ID
	now := time.Now()
	if err := h.store.UpdateSession(id, func(s *collaboration.Session) error {
		s.Executions = []execution.Execution{{ID: "r", State: "unknown", Config: &execution.Snapshot{Provider: p.name}, SubmittedAt: &now, Pending: "extra", PendingID: "m", AppendIndex: 1}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check := func(want string, reports ...protocol.Frame) {
		t.Helper()
		actions, err := sc.Reconcile("dev", reports)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if len(actions) != 0 {
				t.Fatal(actions)
			}
			return
		}
		if len(actions) != 1 || actions[0].Kind != want {
			t.Fatal(actions)
		}
		if want == "message" {
			f := actions[0]
			a, err := f.DecodeInput()
			if err != nil || a.Prompt != "extra" || *f.Index != 1 || f.ID != "r" {
				t.Fatal(f, err)
			}
		}
	}
	initial := protocol.Status("r", 0, "delivered")
	check("message", initial)
	check("", initial, protocol.Status("r", 1, "unknown"))
	check("", initial, protocol.End("r", 0, &protocol.Result{}, "", false))
	check("interrupt", protocol.Status("other", 0, "queued"), protocol.Status("other", 1, "queued"))
	check("")
}
