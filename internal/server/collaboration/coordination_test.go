package collaboration_test

import (
	"context"
	"loom/internal/server/collaboration"
	"strings"
	"testing"
)

func TestOwnerHandoffAndGroupIsolation(t *testing.T) {
	var reply string
	p := &fakeProvider{name: "dev", respond: func(q, m string) string {
		if q == "send" || q == "bad" {
			return reply
		}
		return "received"
	}}
	h := newHarness(t, p)
	sc := h.eng
	defer sc.Close()
	parent := h.newSession(t, p.name)
	child, err := h.eng.NewChild(parent.ID, collaboration.SessionSettings{Owner: "main"}, ".", "")
	if err != nil || parent.Agents["main"].ID == child.Agents["main"].ID {
		t.Fatal(child, err)
	}
	v := child.SessionSettings
	v.Owner = "reviewer"
	if err = sc.UpdateSession(child.ID, v); err != nil {
		t.Fatal(err)
	}
	reply = "@群[" + child.ID + "] test mobile"
	if _, err = h.eng.Ask(context.Background(), parent.ID, "send", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !sc.Active(child.ID) })
	before, _ := h.eng.GetSession(child.ID)
	if len(before.Deliveries) != 1 || before.Deliveries[0].Agent != "reviewer" || len(before.Executions) != 1 || before.History[0].Sender != "" {
		t.Fatal(before)
	}
	v.Owner = "main"
	if err = sc.UpdateSession(child.ID, v); err != nil {
		t.Fatal(err)
	}
	reply += " [[#1]]"
	if _, err = h.eng.Ask(context.Background(), parent.ID, "bad", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	after, _ := h.eng.GetSession(child.ID)
	if len(after.Deliveries) != 1 || after.Deliveries[0].Agent != "reviewer" {
		t.Fatal(after)
	}
	parent, _ = h.eng.GetSession(parent.ID)
	if !strings.Contains(parent.Executions[1].Error, "跨群") {
		t.Fatal(parent)
	}
}
func TestOnlyCoordinatorMayOrganizeAndCannotAccept(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, m string) string { return `@session {"accepted":true,"children":[{"goal":"no"}]}` }}
	h := newHarness(t, p)
	s := h.newSession(t, p.name)
	defer h.eng.Scheduler.Close()
	if _, err := h.eng.Ask(context.Background(), s.ID, "check", collaboration.AskOptions{Agent: "reviewer"}); err != nil {
		t.Fatal(err)
	}
	got, _ := h.eng.GetSession(s.ID)
	children, _ := h.eng.Children(s.ID)
	if got.Accepted || got.Closed() || len(children) != 0 {
		t.Fatal(got)
	}
}
func TestGroupDepthLimit(t *testing.T) {
	h := newHarness(t, &fakeProvider{name: "dev"})
	p := h.newSession(t, "dev")
	defer h.eng.Scheduler.Close()
	for level := 2; level <= 4; level++ {
		q, err := h.eng.NewChild(p.ID, collaboration.SessionSettings{}, ".", "")
		if (level == 4) != (err != nil) {
			t.Fatal(level, err)
		}
		p = q
	}
}
