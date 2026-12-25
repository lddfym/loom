package collaboration_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"loom/internal/server/collaboration"
	"loom/internal/server/knowledge"
)

func TestSessionSettingsAndDelivery(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(q, m string) string { return "ok" }}
	h := newHarness(t, p)

	e := h.eng
	s := h.newSession(t, "fake")
	ask := func(id, q string) *collaboration.TurnResult {
		r, err := e.Ask(context.Background(), id, q, collaboration.AskOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := ask(s.ID, "PARENT-ONLY")
	task := collaboration.SessionSettings{Goal: "report", Status: "active", Owner: "nobody"}
	if e.Scheduler.UpdateSession(s.ID, task) == nil {
		t.Fatal("unknown owner")
	}
	task.Owner = "main"
	if err := e.Scheduler.UpdateSession(s.ID, task); err != nil {
		t.Fatal(err)
	}
	b := ask(s.ID, "next")
	if a.RequestID == b.RequestID || a.NativeID != b.NativeID || !strings.Contains(p.prompts()[1], "report") {
		t.Fatal(a, b)
	}
	child, err := e.NewChild(s.ID, collaboration.SessionSettings{Goal: "review", Owner: "reviewer", Acceptance: "specific criteria"}, "child", "review")
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentID != s.ID || child.Agents["reviewer"].Cwd != "child" || s.Agents["reviewer"].Cwd == "child" || len(child.Threads) != 0 || child.DefaultAgent != "reviewer" {
		t.Fatal(child)
	}
	ask(child.ID, "CHILD-ONLY")
	sent := p.tasks[2].Prompt
	if !strings.Contains(sent, "specific criteria") || strings.Contains(sent, "PARENT-ONLY") {
		t.Fatal(sent)
	}
	task.Status = "closed"
	task.Result = "end"
	if e.Scheduler.UpdateSession(s.ID, task) == nil || e.DeleteSession(s.ID) == nil {
		t.Fatal("unfinished child ignored")
	}
	child.Accepted = true
	child.Status = "closed"
	if e.Scheduler.UpdateSession(child.ID, child.SessionSettings) == nil {
		t.Fatal("missing result")
	}
	child.Result = "delivery-42"
	for i := 0; i < 2; i++ {
		if err := e.Scheduler.UpdateSession(child.ID, child.SessionSettings); err != nil {
			t.Fatal(err)
		}
	}
	// Simulate a crash after appending the receipt but before clearing the flag.
	if err := h.store.UpdateSession(child.ID, func(s *collaboration.Session) error { s.PendingDelivery = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.Deliver(child.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.Scheduler.UpdateSession(s.ID, task); err != nil {
		t.Fatal(err)
	}
	ask(s.ID, "explain")
	sent = p.prompts()[3]
	if strings.Contains(sent, "CHILD-ONLY") || strings.Count(sent, "delivery-42") != 1 {
		t.Fatal(sent)
	}
	if s2, err := e.GetSession(s.ID); err != nil || s2.Status != "closed" {
		t.Fatal(s2, err)
	}
}

func TestGlobalIdentityAndKnowledge(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(q, m string) string { return m }}
	h := newHarness(t, p)
	e := h.eng

	c := teamCatalog()
	c.Knowledge = knowledge.Index{"refund": {Scope: "A", Source: "rule-1", Terms: []string{"到账"}, Private: true, Description: "ETA"}}
	c.Agents["pay"] = collaboration.Agent{Prompt: "accountant", Model: "m2", Knowledge: []string{"refund"}}
	if err := e.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	s, err := e.NewSession(context.Background(), collaboration.NewSessionOptions{Cwd: ".", Agent: "pay"})
	if err != nil {
		t.Fatal(err)
	}
	second := h.newSession(t, p.name)
	if err := e.SaveAgent(second.ID, "pay", collaboration.AgentState{Cwd: ".", Profile: "pay"}, true); err != nil {
		t.Fatal(err)
	}
	ask := func(id, q string) *collaboration.TurnResult {
		r, err := e.Ask(context.Background(), id, q, collaboration.AskOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := ask(s.ID, "到账 first-only")
	b := ask(second.ID, "@pay 到账")
	if a.NativeID == b.NativeID || b.Model != "m2" || !strings.Contains(p.tasks[1].Prompt, "rule-1") || strings.Contains(p.tasks[1].Prompt, "first-only") {
		t.Fatal(a, b, p.tasks[1])
	}
	item := c.Knowledge["refund"]
	item.Source = "rule-2"
	c.Knowledge["refund"] = item
	global := c.Agents["pay"]
	global.Model = "m1"
	c.Agents["pay"] = global
	if err := e.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	r := ask(s.ID, "到账")
	last := p.tasks[len(p.tasks)-1]
	if r.Model != "m1" || !strings.Contains(last.Prompt, "rule-2") {
		t.Fatal(r, last.Prompt)
	}
	ask(second.ID, "@main 到账")
	if strings.Contains(p.tasks[len(p.tasks)-1].Prompt, "rule-") {
		t.Fatal("restricted source exposed in transcript")
	}
	global.Knowledge = nil
	c.Agents["pay"] = global
	if err := e.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	ask(s.ID, "到账")
	last = p.tasks[len(p.tasks)-1]
	if last.ResumeID != "" || strings.Contains(last.Prompt, "rule-") {
		t.Fatal("reused thread with revoked knowledge")
	}
	delete(c.Agents, "pay")
	if e.SaveCatalog(c) == nil {
		t.Fatal("removed active global agent")
	}
}

func TestInviteGlobalAgent(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(msg, _ string) string {
		if msg == "go" {
			return "@invite dev check"
		}
		return "checked"
	}}
	h := newHarness(t, p)

	if err := h.eng.SaveCatalog(teamCatalog()); err != nil {
		t.Fatal(err)
	}
	s, err := h.eng.NewSession(context.Background(), collaboration.NewSessionOptions{Cwd: ".", Agent: "lead"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.eng.Ask(context.Background(), s.ID, "go", collaboration.AskOptions{})
	if err != nil || len(res.Delegated) != 1 || res.Delegated[0].To != "dev" {
		t.Fatal(res, err)
	}
	fresh, _ := h.eng.GetSession(s.ID)
	if fresh.Agents["dev"].Profile != "dev" || fresh.Agents["dev"].Creator != "lead" {
		t.Fatal(fresh.Agents)
	}
}

func TestParallelSessionsShareIdentityOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entered := make(chan string, 2)
	release := make(chan struct{})
	p := &fakeProvider{name: "fake", respond: func(q, m string) string {
		entered <- q
		select {
		case <-ctx.Done():
		case <-release:
		}
		return "reply"
	}}
	h := newHarness(t, p)

	if err := h.eng.SaveCatalog(teamCatalog()); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for i := 0; i < 2; i++ {
		s, err := h.eng.NewSession(ctx, collaboration.NewSessionOptions{Cwd: ".", Agent: "dev", Workflow: "none"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
	}
	done := make(chan error, 2)
	for _, id := range ids {
		go func() { _, err := h.eng.Ask(ctx, id, id, collaboration.AskOptions{}); done <- err }()
	}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case q := <-entered:
			seen[q] = true
		case <-ctx.Done():
			t.Fatal("requests did not overlap")
		}
	}
	h.eng.Cancel(ids[0])
	close(release)
	for i := 0; i < 2; i++ {
		<-done
	}
	if !seen[ids[0]] || !seen[ids[1]] {
		t.Fatal(seen)
	}
	for _, o := range p.tasks {
		if strings.Contains(o.SystemPrompt, "## Active workflow") {
			t.Fatal(o)
		}
	}
	for i, id := range ids {
		messages, err := h.store.ListMessages(id, 0)
		if err != nil || len(messages) != 2 || messages[0].Text != id || messages[1].Kind != []string{"interrupted", "reply"}[i] {
			t.Fatal(err, messages)
		}
	}
}
