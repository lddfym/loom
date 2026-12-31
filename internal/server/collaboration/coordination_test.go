package collaboration_test

import (
	"context"
	"strings"
	"testing"

	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/session"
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
	child, err := h.eng.NewChild(parent.ID, session.Settings{Owner: "main"}, "", ".", "")
	if err != nil || parent.Agents["main"].ID == child.Agents["main"].ID {
		t.Fatal(child, err)
	}
	v := child.Settings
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
	if len(before.Deliveries) != 1 || before.Deliveries[0].Agent != "reviewer" || len(before.Executions) != 1 || len(before.History) != 1 || before.History[0].Text != "received" || before.Deliveries[0].Origin != parent.ID {
		t.Fatal(before)
	}
	v.Owner = "main"
	if err = sc.UpdateSession(child.ID, v); err != nil {
		t.Fatal(err)
	}
	reply += " @reviewer [[#1]]"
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
		q, err := h.eng.NewChild(p.ID, session.Settings{}, "", ".", "")
		if (level == 4) != (err != nil) {
			t.Fatal(level, err)
		}
		p = q
	}
}

func TestOldTextResultCannotPublishAfterClear(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	p := &fakeProvider{name: "dev", respond: func(q, m string) string { close(started); <-finish; return "STALE" }}
	h := newHarness(t, p)
	defer h.eng.Close()
	s := h.newSession(t, p.name)
	reviewOK(t, h.eng.Send(s.ID, "main", "run", true))
	<-started
	err := h.eng.Participation(s.ID, s.Agents["main"].ID, "clear")
	close(finish)
	reviewOK(t, err)
	reviewDone(t, h, s.ID)
	s = reviewGet(t, h, s.ID)
	if len(s.History) != 1 || s.Executions[0].ReplyID != "" || s.Executions[0].Error == "" {
		t.Fatal(s)
	}
}

func TestOptInOwnerHistory(t *testing.T) {
	for _, transfer := range []bool{true, false} {
		p := &fakeProvider{name: "dev", respond: func(q, m string) string { return "ok" }}
		h := newHarness(t, p)
		s := h.newSession(t, p.name)
		reviewOK(t, h.eng.Post(s.ID, "reference body"))
		_, err := h.eng.Ask(t.Context(), s.ID, "old task [[#1]]", collaboration.AskOptions{})
		reviewOK(t, err)
		v := s.Settings
		v.Owner = "reviewer"
		reviewOK(t, h.eng.UpdateWithHandoff(s.ID, v, transfer))
		_, err = h.eng.Ask(t.Context(), s.ID, "new task", collaboration.AskOptions{Agent: "reviewer"})
		reviewOK(t, err)
		if prompt := p.prompts()[1]; strings.Contains(prompt, "old task") != transfer || strings.Contains(prompt, "reference body") != transfer {
			t.Fatal(prompt)
		}
		h.eng.Close()
	}
}

func TestHumanTeamDeliveryAndWithdrawal(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(string, string) string { return "ok" }}
	h := newHarness(t, p)
	e := h.eng
	defer e.Close()
	s := h.newSession(t, p.name)
	q, err := e.NewChild(s.ID, session.Settings{Owner: "main"}, "", ".", "")
	reviewOK(t, err)
	reviewOK(t, e.Participation(q.ID, q.Agents["main"].ID, "offline"))
	reviewOK(t, e.Participation(s.ID, s.Agents["reviewer"].ID, "offline"))
	text := "@reviewer @群[" + q.ID + "] 检查协议"
	reviewOK(t, e.Send(s.ID, "", text, true))
	parent, err := e.GetSession(s.ID)
	reviewOK(t, err)
	child, err := e.GetSession(q.ID)
	reviewOK(t, err)
	if len(parent.History) != 1 || len(child.History) != 0 || len(parent.Deliveries) != 1 || len(child.Deliveries) != 1 || parent.Deliveries[0].MessageID != child.Deliveries[0].MessageID || child.Deliveries[0].Origin != s.ID {
		t.Fatal(parent, child)
	}
	reviewOK(t, e.Withdraw(s.ID, parent.History[0].ID))
	parent, err = e.GetSession(s.ID)
	reviewOK(t, err)
	child, err = e.GetSession(q.ID)
	reviewOK(t, err)
	if len(parent.History)+len(parent.Deliveries)+len(child.Deliveries) != 0 {
		t.Fatal(parent, child)
	}
	reviewOK(t, e.Participation(q.ID, q.Agents["main"].ID, "online"))
	reviewOK(t, e.Send(s.ID, "", text, true))
	waitFor(t, func() bool { return !e.Active(q.ID) })
	parent, err = e.GetSession(s.ID)
	reviewOK(t, err)
	if e.Withdraw(s.ID, parent.History[0].ID) == nil {
		t.Fatal("removed committed team input")
	}
}
