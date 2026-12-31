package collaboration_test

import (
	"strings"
	"testing"
	"time"

	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/collaboration/trigger"
)

func TestClosingChildrenDoesNotWakeParent(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, m string) string { return "done" }}
	h := newHarness(t, p)
	root := h.newSession(t, p.name)
	s := h.eng
	defer s.Close()
	for i := 0; i < 2; i++ {
		c, err := h.eng.NewChild(root.ID, session.Settings{}, "", ".", "")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.UpdateSession(c.ID, session.Settings{Status: "closed", Result: "private"}); err != nil {
			t.Fatal(err)
		}
		if err = s.Restore(); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.prompts()) > 0 || s.Active(root.ID) {
		t.Fatal("unexpected automatic wake")
	}
	at := time.Now()
	if err := s.Schedule(root.ID, trigger.Schedule{Target: root.Agents["main"].ID, Text: "check", Next: at, Every: 30}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.Tick(at.Add(99 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return !s.Active(root.ID) })
	got, _ := h.eng.GetSession(root.ID)
	if len(got.Deliveries) != 1 || !got.Deliveries[0].NewTurn || !got.Triggers[0].Next.Equal(at.Add(120*time.Second)) || strings.Contains(p.prompts()[0], "private") {
		t.Fatal(got)
	}
}
func TestUnsubmittedDeliveryAndRecursiveRecall(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, m string) string { return "done" }}
	h := newHarness(t, p)
	s := h.eng
	defer s.Close()
	g, err := h.eng.NewSession(t.Context(), collaboration.NewSessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"origin", "[[#1]] detail", "[[#2]] next"} {
		if err = s.Start(g.ID, "main", text); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := h.eng.GetSession(g.ID)
	if len(got.Executions) != 0 || len(got.Deliveries) != 3 {
		t.Fatal(got)
	}
	if err = s.Withdraw(g.ID, got.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Start(g.ID, "main", "new"); err != nil {
		t.Fatal(err)
	}
	got, _ = h.eng.GetSession(g.ID)
	if len(got.History) != 1 || got.History[0].Seq != 4 || len(got.Deliveries) != 1 {
		t.Fatal(got)
	}
}
func TestIndependentStartsAndContinuousFollows(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, m string) string { return "done" }}
	h := newHarness(t, p)
	s := h.eng
	defer s.Close()
	g, _ := h.eng.NewSession(t.Context(), collaboration.NewSessionOptions{})
	for i, text := range []string{"first", "second", "[[#2]] supplement"} {
		if err := s.Send(g.ID, "main", text, i == 1); err != nil {
			t.Fatal(err)
		}
	}
	confirmDir(t, h, g.ID, "main")
	waitFor(t, func() bool { return !s.Active(g.ID) })
	got, _ := h.eng.GetSession(g.ID)
	if len(got.Executions) != 2 || len(got.Executions[1].Inputs[0].MessageIDs) != 2 || strings.Contains(p.prompts()[0], "supplement") {
		t.Fatal(got)
	}
}
