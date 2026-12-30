package collaboration_test

import (
	"context"
	"strings"
	"testing"

	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/knowledge"
)

func TestReviewEvidenceAndReuse(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(q, m string) string { return "verified" }}
	h := newHarness(t, p)
	e := h.eng

	c := teamCatalog()
	c.Knowledge = knowledge.Index{"policy": {Scope: "甲", Description: "到账", When: "渠道=甲", Topic: "时限", Source: "policy-vendor", Private: true}}
	c.Rules = map[string]string{"policy-vendor": "3 days"}
	c.Agents["pay"] = collaboration.Agent{Knowledge: []string{"policy"}}
	if err := e.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	task := session.Settings{Business: "pay-A", Conditions: "渠道=甲", Goal: "verify", Status: "active", Owner: "pay"}
	create := func(business, wf string) *collaboration.Session {
		s, err := e.NewSession(context.Background(), collaboration.NewSessionOptions{Cwd: ".", Agent: "pay", Workflow: wf})
		if err != nil {
			t.Fatal(err)
		}
		next := task
		next.Business = business
		if err := e.Scheduler.UpdateSession(s.ID, next); err != nil {
			t.Fatal(err)
		}
		return s
	}
	ask := func(id, q string) string {
		if _, err := e.Ask(context.Background(), id, q, collaboration.AskOptions{}); err != nil {
			t.Fatal(err)
		}
		return p.tasks[len(p.tasks)-1].Prompt
	}
	s := create("pay-A", "none")
	exp := collaboration.Review{Kind: "experience", Body: "check receipt first"}
	if e.Publish(s.ID, exp) == nil {
		t.Fatal("unverified publication")
	}
	if !strings.Contains(ask(s.ID, "policy ORDER-77"), "3 days") {
		t.Fatal(p.prompts())
	}
	finished := task
	finished.Accepted = true
	finished.Status = "closed"
	finished.Result = "ORDER-77 delivered"
	if err := e.Scheduler.UpdateSession(s.ID, finished); err != nil {
		t.Fatal(err)
	}
	for _, review := range []collaboration.Review{exp, {Kind: "workflow", Name: "audit", Body: "check [[policy]]"}, {Kind: "skill", Name: "method", Body: "check [[policy]]"}} {
		if err := e.Publish(s.ID, review); err != nil {
			t.Fatal(err)
		}
		if e.Publish(s.ID, review) == nil {
			t.Fatal("silent overwrite")
		}
		review.Replace = true
		review.Body += " revised"
		if err := e.Publish(s.ID, review); err != nil {
			t.Fatal(err)
		}
	}
	c, _ = e.Catalog()
	c.Rules["policy-vendor"] = "4 days"
	c.Agents["second"] = collaboration.Agent{Skills: []string{"method"}, Knowledge: []string{"policy"}}
	if err := e.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	b := create("pay-A", "audit")
	got := ask(b.ID, "verify")
	if strings.Contains(got, "ORDER-77") || !strings.Contains(got, "check receipt first revised") || !strings.Contains(got, "4 days") {
		t.Fatal(got)
	}
	task.Conditions = "渠道=乙"
	otherChannel := create("pay-A", "none")
	if got := ask(otherChannel.ID, "verify"); strings.Contains(got, "check receipt") {
		t.Fatal(got)
	}
	task.Conditions = "渠道=甲"
	different := create("pay-B", "none")
	if got := ask(different.ID, "verify"); strings.Contains(got, "check receipt") {
		t.Fatal(got)
	}
	if err := e.SaveAgent(different.ID, "second", ai.Binding{Cwd: ".", Profile: "second"}, true); err != nil {
		t.Fatal(err)
	}
	if got := ask(different.ID, "@second verify"); !strings.Contains(got, "4 days") || strings.Contains(got, "check receipt") {
		t.Fatal(got)
	}
	session, _ := e.GetSession(s.ID)
	log := session.Executions
	if len(log[0].Evidence) != 1 || log[0].Evidence[0].Value != "3 days" {
		t.Fatal(log)
	}
}

func TestBudgetAndTemporaryGrants(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(q, m string) string {
		if strings.HasSuffix(q, "bad") {
			return `@use {"tools":["docs.write"],"task":"deny"}`
		}
		if strings.HasSuffix(q, "choose") {
			return `@use {"skills":["go"],"tools":["docs.read"],"model":"m2","task":"work"}`
		}
		return m
	}}
	h := newHarness(t, p)
	e := h.eng

	c := teamCatalog()
	c.Services["docs"] = "Docs"
	c.Agents["pay"] = collaboration.Agent{Optional: collaboration.Options{Skills: []string{"go"}, Tools: []string{"docs.read"}, Models: []string{"m2"}}}
	if err := e.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	s := h.newSession(t, p.name)
	if err := e.SaveAgent(s.ID, "main", ai.Binding{Cwd: ".", Profile: "pay"}, false); err != nil {
		t.Fatal(err)
	}
	if err := e.Scheduler.UpdateSession(s.ID, session.Settings{Goal: "goal", Budget: 1, Owner: "main", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	ask := func(q string) (*collaboration.TurnResult, error) {
		return e.Ask(context.Background(), s.ID, q, collaboration.AskOptions{})
	}
	if _, err := ask("bad"); err == nil {
		t.Fatal("unauthorized")
	}
	res, err := ask("choose")
	if err != nil || res.Text != "m2" {
		t.Fatal(res, err)
	}
	selected := p.tasks[len(p.tasks)-1]
	if len(selected.Tools) != 1 || !strings.Contains(selected.SystemPrompt, "go-rules") {
		t.Fatal(selected)
	}
	if _, err := ask("choose"); err == nil || !strings.Contains(err.Error(), "预算") {
		t.Fatal(err)
	}
	last := p.tasks[len(p.tasks)-1]
	if last.ResumeID != "" || len(last.Tools) != 0 || strings.Contains(last.SystemPrompt, "go-rules") {
		t.Fatal(last)
	}
	stored, _ := e.GetSession(s.ID)
	if stored.Used != 1 {
		t.Fatal(stored)
	}
}
