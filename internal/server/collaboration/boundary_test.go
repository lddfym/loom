package collaboration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/interaction/standard"
)

type gatedDecode struct {
	standard.Policy
	entered, release chan struct{}
}

func (g gatedDecode) Decode(text string, tool bool) ai.Final {
	if text == "recovered" {
		close(g.entered)
		<-g.release
	}
	return g.Policy.Decode(text, tool)
}

func TestRecoveryDecodeIsolation(t *testing.T) {
	p := &fakeProvider{name: "dev"}
	h := newHarness(t, p)
	id := h.newSession(t, p.name).ID
	h.eng.Close()
	r := &lostRuntime{fakeProvider: p}
	h.runners[p.name] = r
	policy := gatedDecode{entered: make(chan struct{}), release: make(chan struct{})}
	e := collaboration.New(t.Context(), h.cfg, h.store, h.runners, knowledge.NewWorkflows(""), recent.Policy{}, policy)
	defer e.Close()
	if _, err := e.Ask(t.Context(), id, "one", collaboration.AskOptions{}); !errors.Is(err, protocol.ErrUnknown) {
		t.Fatal(err)
	}
	e.Active(id) // Wait for the immediate receipt check to leave the scheduler.
	x := records(t, h, id)[0]
	f := protocol.End(x.ID, 0, &protocol.Result{Text: "recovered"}, "", false)
	r.receipt = &f
	done := make(chan error, 1)
	go func() { done <- e.Restore() }()
	select {
	case <-policy.entered:
	case <-time.After(3 * time.Second):
		close(policy.release)
		t.Fatal("no recovery")
	}
	independent := make(chan error, 1)
	go func() { independent <- e.Post(id, "independent") }()
	select {
	case err := <-independent:
		if err != nil {
			t.Error(err)
		}
		if e.Confirm(id, x.ID) == nil {
			t.Error("confirmed during recovery")
		}
	case <-time.After(time.Second):
		t.Error("decoder blocked other operations")
	}
	close(policy.release)
	reviewOK(t, <-done)
	reviewOK(t, e.Restore())
	state, err := e.GetSession(id)
	reviewOK(t, err)
	if len(state.History) != 3 || state.Executions[0].ReplyID == "" || r.receipt != nil {
		t.Fatal("incomplete recovery")
	}
}

func TestClosingTeamExpiresProjectDecision(t *testing.T) {
	var task string
	p := &fakeProvider{name: "dev", respond: func(string, string) string { return task }}
	h := newHarness(t, p)
	defer h.eng.Close()
	s := h.newSession(t, p.name)
	q, err := h.eng.NewChild(s.ID, session.Settings{Owner: "main"}, "", ".", "")
	reviewOK(t, err)
	reviewOK(t, h.eng.SetPolicy(s.ID, session.Policy{Limit: 1}))
	task = "@reviewer @群[" + q.ID + "] review"
	_, err = h.eng.Ask(context.Background(), s.ID, "work", collaboration.AskOptions{})
	reviewOK(t, err)
	s, err = h.eng.GetSession(s.ID)
	reviewOK(t, err)
	if len(s.Approvals) != 1 {
		t.Fatal(s.Approvals)
	}
	set := q.Settings
	set.Status = "closed"
	reviewOK(t, h.eng.UpdateSession(q.ID, set))
	set.Status = "active"
	reviewOK(t, h.eng.UpdateSession(q.ID, set))
	s, err = h.eng.GetSession(s.ID)
	reviewOK(t, err)
	if s.Approvals[0].State != "expired" {
		t.Fatal("approval survived team closure", s.Approvals)
	}
	if h.eng.Decide(s.ID, s.Approvals[0].MessageID, true) == nil {
		t.Fatal("revived approval")
	}
}

func TestPendingAskEndsWithDelivery(t *testing.T) {
	for _, action := range []string{"withdraw", "offline", "cancel"} {
		t.Run(action, func(t *testing.T) {
			p := &fakeProvider{name: "dev"}
			h := newHarness(t, p)
			defer h.eng.Close()
			gate := &gated{p, make(chan protocol.ExecutionRequest, 1), make(chan struct{}, 1)}
			h.runners[p.name] = gate
			s := h.newSession(t, p.name)
			reviewOK(t, h.eng.Start(s.ID, "main", "first"))
			select {
			case <-gate.queued:
			case <-time.After(time.Second):
				t.Fatal("not queued")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := h.eng.Ask(ctx, s.ID, "queued", collaboration.AskOptions{}); done <- err }()
			waitFor(t, func() bool { v, _ := h.eng.GetSession(s.ID); return len(v.History) == 2 })
			state, err := h.eng.GetSession(s.ID)
			reviewOK(t, err)
			switch action {
			case "withdraw":
				reviewOK(t, h.eng.Withdraw(s.ID, state.History[1].ID))
			case "offline":
				reviewOK(t, h.eng.Participation(s.ID, state.Agents["main"].ID, "offline"))
			case "cancel":
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Error("synchronous caller still waiting")
			}
			gate.grant <- struct{}{}
			waitFor(t, func() bool { return !h.eng.Active(s.ID) })
			if len(records(t, h, s.ID)) != 1 {
				t.Error("cancelled delivery was submitted")
			}
		})
	}
}

func TestRecoveryBatchIsolation(t *testing.T) {
	a, b := &fakeProvider{name: "a"}, &fakeProvider{name: "b"}
	h := newHarness(t, a, b)
	ids := []string{h.newSession(t, a.name).ID, h.newSession(t, b.name).ID}
	h.eng.Close()
	h.runners[a.name] = &lostRuntime{fakeProvider: a}
	h.runners[b.name] = &lostRuntime{fakeProvider: b}
	policy := gatedDecode{entered: make(chan struct{}), release: make(chan struct{})}
	e := collaboration.New(t.Context(), h.cfg, h.store, h.runners, knowledge.NewWorkflows(""), recent.Policy{}, policy)
	defer e.Close()
	for _, id := range ids {
		if _, err := e.Ask(t.Context(), id, "one", collaboration.AskOptions{}); !errors.Is(err, protocol.ErrUnknown) {
			t.Fatal(err)
		}
		e.Active(id)
	}
	sessions, err := h.store.ListSessions()
	reviewOK(t, err)
	for i, g := range sessions {
		x := g.Executions[0]
		text := []string{"recovered", "independent"}[i]
		f := protocol.End(x.ID, 0, &protocol.Result{Text: text}, "", false)
		h.runners[x.Config.Provider].(*lostRuntime).receipt = &f
	}
	done := make(chan error, 1)
	go func() { done <- e.Restore() }()
	defer func() { close(policy.release); reviewOK(t, <-done) }()
	select {
	case <-policy.entered:
	case <-time.After(time.Second):
		t.Fatal("no recovery")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		g, err := e.GetSession(sessions[1].ID)
		reviewOK(t, err)
		if len(g.History) == 2 && g.History[1].Text == "independent" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("one stalled decoder blocked the rest of the recovery batch")
}
