package collaboration_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration"
)

type expiredSession struct{ *fakeProvider }

func (e expiredSession) Execute(ctx context.Context, t protocol.ExecutionRequest, s protocol.Stream) (*protocol.Result, error) {
	if t.ResumeID != "" {
		if s.OnState != nil {
			s.OnState("running", false)
		}
		return nil, protocol.ErrNativeSessionUnavailable
	}
	return e.fakeProvider.Execute(ctx, t, s)
}

func TestRebuildMissingNativeSessionBeforeConsumption(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return "answer" }}
	h := newHarness(t, p)
	h.runners[p.name] = expiredSession{p}
	defer h.eng.Close()
	g := h.newSession(t, p.name)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for _, q := range []string{"initial question", "next question"} {
		if _, err := h.eng.Ask(ctx, g.ID, q, collaboration.AskOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := h.eng.GetSession(g.ID)
	if len(got.Executions) != 3 || len(got.History) != 4 || len(got.Deliveries) != 2 {
		t.Fatal(got)
	}
	prev, next := got.Executions[1], got.Executions[2]
	if prev.State != "failed" || prev.ID == next.ID || prev.MessageID != next.MessageID || next.Resumed || next.State != "completed" || !strings.Contains(p.prompts()[1], "initial question") {
		t.Fatal(prev, next, p.prompts())
	}
}

func TestOfflineRedeliveryIsOneDeliveryAndClearIsLocal(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return "done" }}
	h := newHarness(t, p)
	defer h.eng.Close()
	g := h.newSession(t, p.name)
	rid := g.Agents["reviewer"].ID
	if err := h.eng.Participation(g.ID, rid, "offline"); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.Send(g.ID, "", "@main check @["+rid+"] @reviewer @reviewer", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !h.eng.Active(g.ID) })
	got, _ := h.eng.GetSession(g.ID)
	if len(got.Deliveries) != 2 || len(got.Executions) != 1 || got.Deliveries[1].Reason != "offline" {
		t.Fatal(got)
	}
	if err := h.eng.Participation(g.ID, rid, "online"); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.Participation(g.ID, rid, "clear"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		err := h.eng.DeliveryAction(g.ID, got.History[0].ID, rid, "redeliver", false)
		if (i == 0) != (err == nil) {
			t.Fatal(i, err)
		}
	}
	waitFor(t, func() bool { return !h.eng.Active(g.ID) })
	got, _ = h.eng.GetSession(g.ID)
	if len(got.History) != 3 || len(got.Executions) != 2 || len(got.Deliveries) != 2 || got.Agents["main"].Epoch != 1 || got.Agents["reviewer"].Epoch != 2 || got.Deliveries[1].Position <= got.Deliveries[1].Order {
		t.Fatal(got)
	}
}

type appendProvider struct {
	*fakeProvider
	ready chan struct{}
	state string
}

func (p appendProvider) Execute(ctx context.Context, t protocol.ExecutionRequest, s protocol.Stream) (*protocol.Result, error) {
	if t.Prompt != "first" {
		return p.fakeProvider.Execute(ctx, t, s)
	}
	if err := s.OnStarted(); err != nil {
		return nil, err
	}
	s.OnState("running", true)
	close(p.ready)
	select {
	case m := <-s.Steer:
		if p.state == "unknown" {
			s.OnUnknown(m.ID)
		} else {
			s.OnRejected(m.ID, "steer_unavailable")
		}
		return &protocol.Result{Text: "first reply"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestAppendDispositionAndManualRecovery(t *testing.T) {
	for _, state := range []string{"rejected", "unknown"} {
		t.Run(state, func(t *testing.T) {
			p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return "ok" }}
			h := newHarness(t, p)
			ready := make(chan struct{})
			h.runners[p.name] = appendProvider{p, ready, state}
			defer h.eng.Close()
			g := h.newSession(t, p.name)
			if err := h.eng.Start(g.ID, "main", "first"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				t.Fatal("not ready")
			}
			if err := h.eng.Start(g.ID, "main", "supplement"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return !h.eng.Active(g.ID) })
			got, _ := h.eng.GetSession(g.ID)
			if state == "unknown" {
				if len(got.Executions) != 1 || got.Deliveries[1].State != "unknown" {
					t.Fatal(got)
				}
				if err := h.eng.Send(g.ID, "main", "later", true); err != nil {
					t.Fatal(err)
				}
				d := got.Deliveries[1]
				for _, risk := range []bool{false, true} {
					if err := h.eng.DeliveryAction(g.ID, d.MessageID, d.MemberID, "redeliver", risk); (err == nil) != risk {
						t.Fatal(err)
					}
				}
				waitFor(t, func() bool { return !h.eng.Active(g.ID) })
				if len(p.prompts()) != 2 || !strings.HasSuffix(p.prompts()[0], "later") {
					t.Fatal(p.prompts())
				}
			}
			if last := p.prompts(); len(last) == 0 || !strings.HasSuffix(last[len(last)-1], "supplement") || strings.Count(last[len(last)-1], "supplement") != 1 {
				t.Fatal(last)
			}
		})
	}
}
