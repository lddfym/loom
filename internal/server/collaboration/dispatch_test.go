package collaboration_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/config"
)

// Neither peer can finish before both have started. A sequential scheduler
// must time out, regardless of the relative speeds of the two providers.
func TestParallelAssignmentsAndContext(t *testing.T) {
	arrived := make(chan string, 2)
	release := make(chan struct{})
	p := &fakeProvider{name: "fake", respond: func(prompt, _ string) string {
		for _, token := range []string{"first", "second"} {
			if strings.HasSuffix(prompt, token) {
				arrived <- token
				<-release
				return "result-" + token
			}
		}
		return "finished"
	}}
	h := newHarness(t, p)

	sess := h.newSession(t, p.name)
	done := make(chan error, 1)
	go func() {
		_, err := h.eng.Ask(context.Background(), sess.ID, "@main first\n@reviewer second", collaboration.AskOptions{})
		done <- err
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-arrived:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("agents did not overlap")
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sess, err := h.eng.GetSession(sess.ID)
	if err != nil || len(sess.Threads) != 2 || sess.DefaultAgent != "main" {
		t.Fatalf("lost thread or changed default: %+v %v", sess, err)
	}
	if _, err = h.eng.Ask(context.Background(), sess.ID, "@main continue\n@reviewer continue", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(p.tasks) != 4 {
		t.Fatal(p.tasks)
	}
	for _, task := range p.tasks[2:] {
		peer := "result-second"
		if strings.Contains(task.SystemPrompt, "\"reviewer\"") {
			peer = "result-first"
		}
		if task.ResumeID == "" || strings.Contains(task.Prompt, peer) || task.Prompt != "@main continue\n@reviewer continue" {
			t.Fatalf("unexpected peer context: %+v", task)
		}
	}
	msgs, _ := h.store.ListMessages(sess.ID, 0)
	if len(msgs) != 6 {
		t.Fatal(msgs)
	}
	for i, m := range msgs {
		if int(m.Seq) != i+1 {
			t.Fatal(msgs)
		}
	}
}

func TestParallelDelegationAndReturn(t *testing.T) {
	started := make(chan string, 2)
	ready := make(chan struct{})
	p := &fakeProvider{name: "fake", respond: func(prompt, _ string) string {
		if prompt == "start" {
			return "@reviewer inspect\n@writer draft"
		}
		if strings.Contains(prompt, "@reviewer inspect") && strings.Contains(prompt, "@writer draft") {
			started <- prompt
			<-ready
			return "@main report"
		}
		return "received"
	}}
	h := newHarness(t, p)
	h.cfg.Agents = append(h.cfg.Agents, config.AgentSpec{Name: "writer", Provider: p.name, SystemPrompt: "write code"})
	sess := h.newSession(t, p.name)
	done := make(chan error, 1)
	go func() {
		_, err := h.eng.Ask(context.Background(), sess.ID, "start", collaboration.AskOptions{})
		done <- err
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			close(ready)
			t.Fatal("delegates were not parallel")
		}
	}
	close(ready)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	msgs, _ := h.store.ListMessages(sess.ID, 0)
	saved, _ := h.eng.GetSession(sess.ID)
	if len(saved.Deliveries) != 5 || len(p.tasks) != 5 || len(msgs) != 6 {
		t.Fatal(saved)
	}
	for _, d := range saved.Deliveries[3:] {
		if d.Agent != "main" {
			t.Fatal(d)
		}
	}
	for _, opts := range p.tasks {
		if strings.Contains(opts.SystemPrompt, "write code") {
			return
		}
	}
	t.Fatal("agent system prompt missing")
}

func TestDispatchFailureAndFIFO(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(_, _ string) string { return "ok" }}
	h := newHarness(t, p)
	defer h.eng.Close()
	h.cfg.Agents[1].Provider = "buildbox"
	sess := h.newSession(t, p.name)
	_, err := h.eng.Ask(context.Background(), sess.ID, "@reviewer test\n@main one\n@main two", collaboration.AskOptions{})
	if err == nil || !strings.Contains(err.Error(), "buildbox") {
		t.Fatalf("missing host error: %v", err)
	}
	got := p.prompts()
	if len(got) != 1 || got[0] != "@reviewer test\n@main one\n@main two" {
		t.Fatal(got)
	}
	if _, err = h.eng.Ask(context.Background(), sess.ID, "@main three\n@unknown test", collaboration.AskOptions{}); err == nil || len(p.prompts()) != 1 {
		t.Fatal("invalid batch partially ran")
	}
	if err = h.eng.Send(sess.ID, "main", "@main @unknown check", true); err == nil {
		t.Fatal("unknown inline target accepted")
	}
	if err = h.eng.Send(sess.ID, "main", "email name@example.org and `@unknown`", true); err != nil {
		t.Fatal(err)
	}
	reviewDone(t, h, sess.ID)
}

func TestRemoteBindingDoesNotInheritLocalModel(t *testing.T) {
	local := &fakeProvider{name: "local"}
	remote := &fakeProvider{name: "remote", respond: func(_, _ string) string { return "remote result" }}
	h := newHarness(t, local, remote)
	r := &testRuntime{remote, remote.Machine()}

	h.runners[remote.name] = r
	ctx := context.Background()
	fresh, err := h.eng.NewSession(ctx, collaboration.NewSessionOptions{Cwd: ".", Provider: remote.name})
	if err != nil {
		t.Fatal(err)
	}
	switched := h.newSession(t, local.name)
	if err = h.eng.SwitchProvider(switched.ID, "main", remote.name, "", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*collaboration.Session{fresh, switched} {
		member := s.Agents["main"]
		member.Provider, member.Cwd, member.Model = remote.name, "/srv/project", ""
		if err = h.eng.SaveAgent(s.ID, "main", member, false); err != nil {
			t.Fatal(err)
		}
		if _, err = h.eng.Ask(ctx, s.ID, "run", collaboration.AskOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range remote.tasks {
		if o.Model != "" || o.Cwd != "/srv/project" || !strings.Contains(o.SystemPrompt, "/srv/project") {
			t.Fatalf("unexpected remote options %+v", o)
		}
	}
}

func TestBatchSharesDelegationLimit(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(prompt, _ string) string {
		if strings.HasSuffix(prompt, "left") {
			return "@reviewer next"
		}
		return "@main next"
	}}
	h := newHarness(t, p)
	h.cfg.A2A.MaxTurns = 1
	sess := h.newSession(t, p.name)
	if err := h.eng.SetPolicy(sess.ID, session.Policy{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	result, err := h.eng.Ask(context.Background(), sess.ID, "@main left\n@reviewer right", collaboration.AskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := h.eng.GetSession(sess.ID)
	if len(result.Delegated) != 2 || saved.AutoCount != 1 {
		t.Fatal(saved)
	}
}
