package collaboration_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"loom/internal/server/collaboration"
	"loom/internal/server/knowledge"
)

func teamCatalog() collaboration.Catalog {
	return collaboration.Catalog{
		Agents: map[string]collaboration.Agent{
			"lead":  {Spawn: []string{"dev", "admin"}, Skills: []string{"go"}},
			"dev":   {Prompt: "profile-prompt", Skills: []string{"go"}, Model: "m2"},
			"admin": {Skills: []string{"private"}},
		},
		Resources: knowledge.Resources{Skills: map[string]string{"go": "go-rules", "private": "restricted"},
			Services: map[string]string{}}, Models: map[string][]string{"shared": {"fake", "other"}},
	}
}

func TestFiveAgentsShareProfileNotContext(t *testing.T) {
	arrived := make(chan struct{}, 5)
	release := make(chan struct{})
	p := &fakeProvider{name: "fake", respond: func(msg, model string) string {
		if msg == "start" {
			return "@spawn dev a task\n@spawn dev b task\n@spawn dev c task\n@spawn dev d task\n@spawn dev e task"
		}
		if strings.Contains(msg, "@spawn dev e task") {
			arrived <- struct{}{}
			<-release
		}
		return model
	}}
	h := newHarness(t, p)

	if err := h.eng.SaveCatalog(teamCatalog()); err != nil {
		t.Fatal(err)
	}
	s := h.newSession(t, p.name)
	if err := h.eng.SetTeam(s.ID, 7, []string{"work", "work"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := h.eng.SaveAgent(s.ID, "main", collaboration.AgentState{Profile: "lead", Cwd: dir}, false); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := h.eng.Ask(context.Background(), s.ID, "start", collaboration.AskOptions{})
		done <- err
	}()
	for i := 0; i < 5; i++ {
		select {
		case <-arrived:
		case err := <-done:
			close(release)
			t.Fatalf("unexpected completion: %v", err)
		case <-time.After(4 * time.Second):
			close(release)
			t.Fatal("expected five simultaneous turns")
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s, err := h.eng.GetSession(s.ID)
	if err != nil || len(s.Tags) != 1 || len(s.Agents) != 7 || len(s.Threads) != 6 {
		t.Fatal(s, err)
	}
	seen := map[string]bool{}
	for _, th := range s.Threads {
		if seen[th.NativeID] {
			t.Fatal("shared thread")
		}
		seen[th.NativeID] = true
	}
	for _, o := range p.tasks[1:] {
		if o.Model != "m2" || o.Cwd != dir || !strings.Contains(o.SystemPrompt, "go-rules") || !strings.Contains(o.SystemPrompt, "profile-prompt") {
			t.Fatal(o)
		}
	}
	if err := h.eng.SaveAgent(s.ID, "full", collaboration.AgentState{Cwd: ".", Profile: "dev"}, true); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatal(err)
	}
	a := s.Agents["a"]
	a.Prompt = "individual"
	a.Skills = []string{}
	a.Model = "m1"
	a.Tags = []string{"custom"}
	if err := h.eng.SaveAgent(s.ID, "a", a, false); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SetDefaultAgent(s.ID, "a"); err != nil {
		t.Fatal(err)
	}
	res, err := h.eng.Ask(context.Background(), s.ID, "continue", collaboration.AskOptions{})
	if err != nil || res.Text != "m1" {
		t.Fatal(err, res)
	}
	last := p.tasks[len(p.tasks)-1]
	if strings.Contains(last.SystemPrompt, "go-rules") || !strings.Contains(last.SystemPrompt, "individual") {
		t.Fatal(last)
	}
	s, _ = h.eng.GetSession(s.ID)
	resolved, err := h.eng.Ask(context.Background(), s.ID, "@b check model", collaboration.AskOptions{})
	if err != nil || resolved.Model != "m2" || s.Agents["b"].Model != "" || s.Agents["b"].Prompt != "" || s.Agents["a"].Creator != "main" {
		t.Fatal(s.Agents)
	}
	other := h.newSession(t, p.name)
	if _, err = h.eng.Ask(context.Background(), other.ID, "@a hello", collaboration.AskOptions{}); err == nil {
		t.Fatal("session membership leaked")
	}
}

func TestCreationGrantsAndConcurrentLimit(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(msg, _ string) string { return "@spawn admin root read\n@spawn lead other manage" }}
	h := newHarness(t, p)

	c := teamCatalog()
	if err := h.eng.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	s := h.newSession(t, p.name)
	if err := h.eng.SaveAgent(s.ID, "main", collaboration.AgentState{Cwd: ".", Profile: "lead"}, false); err != nil {
		t.Fatal(err)
	}
	_, err := h.eng.Ask(context.Background(), s.ID, "start", collaboration.AskOptions{})
	if err == nil || !strings.Contains(err.Error(), "admin") || !strings.Contains(err.Error(), "lead") {
		t.Fatal(err)
	}
	if err := h.eng.SetTeam(s.ID, 3, nil); err != nil {
		t.Fatal(err)
	}
	out := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			out <- h.eng.SaveAgent(s.ID, fmt.Sprintf("a%d", i), collaboration.AgentState{Cwd: ".", Profile: "dev"}, true)
		}(i)
	}
	count := 0
	for i := 0; i < 8; i++ {
		if <-out == nil {
			count++
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	c.Agents["dev"] = collaboration.Agent{Skills: []string{"missing"}}
	if err := h.eng.SaveCatalog(c); err == nil {
		t.Fatal("bad skill accepted")
	}
}

func TestToolGrantsAndModelCatalog(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(text, model string) string { return "@tool docs.read {}" }}
	h := newHarness(t, p)

	catalog := teamCatalog()
	catalog.Services["docs"] = "documentation"
	catalog.Agents["reader"] = collaboration.Agent{Tools: []string{"docs.read", "docs.write"}}
	catalog.Models["hidden"] = []string{"other"}
	if err := h.eng.SaveCatalog(catalog); err != nil {
		t.Fatal(err)
	}
	if models := h.eng.Providers(catalog)[0].Machine.Harnesses[0].Models; !slices.Contains(models, "shared") || slices.Contains(models, "hidden") {
		t.Fatal(models)
	}
	sess := h.newSession(t, p.name)
	if err := h.eng.SaveAgent(sess.ID, "reader", collaboration.AgentState{Cwd: ".", Profile: "reader"}, true); err != nil {
		t.Fatal(err)
	}
	res, err := h.eng.Ask(context.Background(), sess.ID, "@reader read", collaboration.AskOptions{})
	if err != nil || res.Text != "@tool docs.read {}" || len(p.tasks) != 1 || len(p.tasks[0].Tools) != 2 || strings.Contains(p.tasks[0].SystemPrompt, "@tool") {
		t.Fatal(err, res, p.tasks)
	}
	for _, tools := range [][]string{{"docs.read"}, {}} {
		catalog.Agents["reader"] = collaboration.Agent{Tools: tools}
		if err := h.eng.SaveCatalog(catalog); err != nil {
			t.Fatal(err)
		}

		if _, err := h.eng.Ask(context.Background(), sess.ID, "@reader read", collaboration.AskOptions{}); err != nil {
			t.Fatal(err)
		}
		last := p.tasks[len(p.tasks)-1]
		if last.ResumeID != "" || !strings.Contains(last.Prompt, "[loom handoff]") || !slices.Equal(last.Tools, tools) {
			t.Fatal(last)
		}
	}
}
