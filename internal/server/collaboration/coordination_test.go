package collaboration_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"loom/internal/server/collaboration"
)

func TestCoordinatorCreatesIndependentSessionsAndCollectsResults(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	wake := make(chan string, 2)
	p := &fakeProvider{name: "dev", respond: func(q, model string) string {
		switch {
		case q == "organize":
			return `@session {"goal":"collect","acceptance":"both answers","children":[{"owner":"reviewer","goal":"one","workflow":"none"},{"owner":"reviewer","goal":"two"}]}`
		case strings.Contains(q, "直接子会话"):
			wake <- q
			return "summary"
		default:
			started <- q
			<-release
			if strings.HasSuffix(q, "one") {
				return `@session {"status":"closed","result":"first delivery"}`
			}
			return `@session {"status":"closed","result":"second delivery"}`
		}
	}}
	h := newHarness(t, p)
	sc := h.eng.Scheduler
	defer sc.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	parent := h.newSession(t, p.name)
	if parent.Status != "active" || parent.Owner != "" || parent.Goal != "" {
		t.Fatal(parent)
	}
	if _, err := h.eng.Ask(context.Background(), parent.ID, "organize", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		select {
		case q := <-started:
			if strings.Contains(q, "organize") || strings.Contains(q, "both answers") {
				t.Fatal("parent leaked", q)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("children not dispatched in parallel")
		}
	}
	saved, err := h.eng.GetSession(parent.ID)
	if err != nil || saved.Status != "waiting" || saved.Owner != "main" || saved.Goal != "collect" || sc.Active(parent.ID) {
		t.Fatal(saved, err)
	}
	close(release)
	select {
	case q := <-wake:
		if strings.Count(q, "first delivery") != 1 || strings.Count(q, "second delivery") != 1 {
			t.Fatal(q)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("owner not woken")
	}
	waitFor(t, func() bool { return !sc.Active(parent.ID) })
	children, err := h.eng.Children(parent.ID)
	if err != nil || len(children) != 2 {
		t.Fatal(children, err)
	}
	for _, child := range children {
		if !child.Closed() || child.Accepted || child.PendingDelivery || len(child.Executions) != 1 || child.Executions[0].Agent != "reviewer" {
			t.Fatal(child)
		}
		if links := child.Executions[0].Links; len(links) != 1 || links[0].ExecutionID != saved.Executions[0].ID || links[0].SessionID != parent.ID {
			t.Fatal(links)
		}
		if err := h.eng.Publish(child.ID, collaboration.Review{Kind: "skill", Name: "x", Body: "y"}); err == nil {
			t.Fatal("unaccepted publication")
		}
		v := child.SessionSettings
		v.Accepted = true
		if err := sc.UpdateSession(child.ID, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := sc.Restore(); err != nil {
		t.Fatal(err)
	}
	saved, err = h.eng.GetSession(parent.ID)
	if err != nil || saved.Status != "active" || len(saved.Executions) != 2 || saved.Executions[1].Kind != "wake" || len(saved.Executions[1].Links) != 2 {
		t.Fatal(saved, err)
	}
	msgs, _ := h.eng.Messages(parent.ID)
	n := 0
	for _, m := range msgs {
		if m.Kind == "delivery" {
			n++
		}
	}
	if n != 2 {
		t.Fatal("duplicate delivery", n)
	}
}

func TestOnlyCoordinatorMayOrganizeAndCannotAccept(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return q }}
	h := newHarness(t, p)
	sc := h.eng.Scheduler
	defer sc.Close()
	session := h.newSession(t, p.name)
	for _, tc := range []struct{ agent, body string }{
		{"reviewer", `{"goal":"forbidden"}`},
		{"main", `{"accepted":true,"result":"fake","status":"closed"}`},
		{"main", `{"children":[{"goal":"ok"},{"goal":"missing","owner":"stranger"}]}`},
		{"main", `{"children":[{"goal":"ok"},{"goal":"missing","workflow":"absent"}]}`},
		{"main", `{"budget":50}`},
		{"main", `{"status":"waiting"}`},
		{"main", `{"status":"review"}`},
	} {
		p.respond = func(q, _ string) string { return "@session " + tc.body }
		_, err := h.eng.Ask(context.Background(), session.ID, "try", collaboration.AskOptions{Agent: tc.agent})
		if err == nil {
			t.Fatal("accepted", tc)
		}
	}
	if children, err := h.eng.Children(session.ID); err != nil || len(children) != 0 {
		t.Fatal(children, err)
	}
	saved, err := h.eng.GetSession(session.ID)
	if err != nil || saved.Status != "active" || saved.Accepted || saved.Goal != "" || saved.Budget != 0 {
		t.Fatal(saved, err)
	}
}

func TestOptionalSessionFieldsAndBranchLimit(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return `@session {"children":[{"goal":"extra"}]}` }}
	h := newHarness(t, p)
	sc := h.eng.Scheduler
	defer sc.Close()
	h.cfg.A2A.MaxTurns = 1
	s := h.newSession(t, p.name)
	v := collaboration.SessionSettings{Status: "active", Business: "billing", Budget: 2}
	if err := sc.UpdateSession(s.ID, v); err != nil {
		t.Fatal(err)
	}
	child, err := h.eng.NewChild(s.ID, collaboration.SessionSettings{}, "", "none")
	if err != nil || child.Owner != "" || child.Status != "active" || child.DefaultAgent != s.DefaultAgent {
		t.Fatal(child, err)
	}
	if _, err := h.eng.Ask(context.Background(), s.ID, "test", collaboration.AskOptions{}); err == nil {
		t.Fatal("branch limit ignored")
	}
	v.Status = "waiting"
	if err := sc.UpdateSession(s.ID, v); err != nil {
		t.Fatal(err)
	}
	saved, err := h.eng.GetSession(s.ID)
	if err != nil || saved.Owner != s.DefaultAgent {
		t.Fatal(saved, err)
	}
	v.Status = "active"
	if err := sc.UpdateSession(s.ID, v); err != nil {
		t.Fatal(err)
	}
	if err := sc.UpdateSession(child.ID, collaboration.SessionSettings{Status: "closed"}); err != nil {
		t.Fatal(err)
	}
	if sc.Active(s.ID) {
		t.Fatal("unexpected wake")
	}
}

func TestWakeAfterOwnerChange(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return "OK" }}
	h := newHarness(t, p)
	sc := h.eng.Scheduler
	defer sc.Close()
	s := h.newSession(t, p.name)
	if _, err := h.eng.Ask(context.Background(), s.ID, "owner-private", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	add := func() string {
		c, err := h.eng.NewChild(s.ID, collaboration.SessionSettings{}, "", "none")
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	a, b := add(), add()
	save := func(id string, v collaboration.SessionSettings) {
		if err := sc.UpdateSession(id, v); err != nil {
			t.Fatal(err)
		}
	}
	save(s.ID, collaboration.SessionSettings{Status: "waiting", Owner: "main"})
	for range 2 {
		save(a, collaboration.SessionSettings{Status: "closed", Result: "earlier receipt"})
	}
	save(s.ID, collaboration.SessionSettings{Status: "waiting", Owner: "reviewer"})
	save(b, collaboration.SessionSettings{Status: "closed", Result: "later receipt"})
	waitFor(t, func() bool { return !sc.Active(s.ID) })
	q := p.prompts()
	if len(q) != 2 || strings.Contains(q[1], "owner-private") || strings.Count(q[1], "earlier receipt") != 1 || strings.Count(q[1], "later receipt") != 1 {
		t.Fatal(q)
	}
}
