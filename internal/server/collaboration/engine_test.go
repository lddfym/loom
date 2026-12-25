package collaboration_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration"
	"loom/internal/server/config"
	"loom/internal/server/knowledge"
	"loom/internal/server/store"
)

type fakeProvider struct {
	name    string
	respond func(string, string) string
	mu      sync.Mutex
	tasks   []protocol.ExecutionRequest
}

func (p *fakeProvider) Machine() resource.Machine {
	return resource.Machine{Online: true, Harnesses: []resource.Harness{{Name: "cli", QueueLimit: 256, Primary: true, Models: []string{"m1", "m2"}, Tools: []string{"docs.read", "docs.write"}}}}
}
func (*fakeProvider) ConfigureMachine(resource.Settings) {}
func (p *fakeProvider) Execute(ctx context.Context, task protocol.ExecutionRequest, stream protocol.Stream) (*protocol.Result, error) {
	if err := stream.OnStarted(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.tasks = append(p.tasks, task)
	native := task.ResumeID
	if native == "" {
		native = fmt.Sprintf("native-%s-%d", p.name, len(p.tasks))
	}
	p.mu.Unlock()
	text := p.respond(task.Prompt, task.Model)
	if stream.OnText != nil {
		stream.OnText(text)
	}
	return &protocol.Result{Text: text, NativeID: native, Usage: protocol.Usage{InputTokens: 1, OutputTokens: 2}}, ctx.Err()
}
func (p *fakeProvider) prompts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, task := range p.tasks {
		out = append(out, task.Prompt)
	}
	return out
}

type fixture struct {
	eng     *collaboration.Engine
	cfg     *config.Config
	store   *store.Store
	runners map[string]protocol.Executor
}

func newHarness(t *testing.T, ps ...*fakeProvider) *fixture {
	t.Helper()
	home := t.TempDir()
	st, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]protocol.Executor{}
	for _, p := range ps {
		providers[p.name] = p
	}
	cfg := &config.Config{
		Home:            home,
		Paths:           config.PathsFor(home),
		DefaultProvider: ps[0].name,
		DefaultAgent:    "main",
		DefaultWorkflow: "default",
		A2A:             config.A2AConfig{Enabled: true, MaxDepth: 2, MaxTurns: 6},
		Agents: []config.AgentSpec{
			{Name: "main", Provider: ps[0].name, Model: "m1"},
			{Name: "reviewer", Provider: ps[0].name, Model: "m1"},
		},
	}
	wf := knowledge.NewWorkflows(filepath.Join(home, "workflows"))
	return &fixture{eng: collaboration.New(context.Background(), cfg, st, providers, wf), cfg: cfg, store: st, runners: providers}
}

func (h *fixture) newSession(t *testing.T, providerName string) *collaboration.Session {
	t.Helper()
	sess, err := h.eng.NewSession(context.Background(), collaboration.NewSessionOptions{Cwd: ".",
		Agent: "main", Provider: providerName,
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, member := range sess.Agents {
		if member.Cwd == "" && h.runners[member.Provider] != nil {
			confirmDir(t, h, sess.ID, name)
		}
	}
	sess, err = h.eng.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}
func confirmDir(t *testing.T, h *fixture, id, name string) {
	t.Helper()
	s, err := h.eng.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	a := s.Agents[name]
	a.Cwd = "."
	if err := h.eng.SaveAgent(id, name, a, false); err != nil {
		t.Fatal(err)
	}
}

func TestAskPersistsAndReusesNativeThread(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		respond: func(prompt, _ string) string {
			return "reply:" + prompt
		},
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")

	res, err := h.eng.Ask(context.Background(), sess.ID, "one", collaboration.AskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "reply:one" {
		t.Fatalf("text = %q", res.Text)
	}
	msgs, _ := h.store.ListMessages(sess.ID, 0)
	if len(msgs) != 2 || msgs[0].Seq != 1 || msgs[1].Seq != 2 {
		t.Fatalf("messages = %+v", msgs)
	}
	sess, _ = h.eng.GetSession(sess.ID)
	th := sess.Threads[collaboration.ThreadKey("main", "fake-a")]
	if th.NativeID != "native-fake-a-1" || th.LastSeq != 2 {
		t.Fatalf("thread = %+v", th)
	}

	if _, err := h.eng.Ask(context.Background(), sess.ID, "two", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	prompts := p.prompts()
	if len(prompts) != 2 {
		t.Fatalf("turns = %v", prompts)
	}
	if prompts[1] != "two" {
		t.Fatalf("second prompt should carry no handoff, got %q", prompts[1])
	}
	if len(p.tasks) != 2 || p.tasks[1].ResumeID != th.NativeID {
		t.Fatal(p.tasks)
	}
}

func TestInvalidWorkflowPreservesSelection(t *testing.T) {
	p := &fakeProvider{name: "fake", respond: func(_, _ string) string { return "ok" }}
	h := newHarness(t, p)

	sess := h.newSession(t, p.name)

	if err := h.eng.SetWorkflow(sess.ID, "review"); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SetWorkflow(sess.ID, "missing"); err == nil {
		t.Fatal("accepted an unknown workflow")
	}
	res, err := h.eng.Ask(context.Background(), sess.ID, "check", collaboration.AskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Workflow != "review" || !strings.Contains(p.tasks[0].SystemPrompt, "## Active workflow: review") {
		t.Fatal("failed switch did not preserve the review workflow")
	}
}

func TestModelSwitchResumesNativeThread(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		respond: func(prompt, model string) string {
			return model + ":" + prompt
		},
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")
	if _, err := h.eng.Ask(context.Background(), sess.ID, "one", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SwitchProvider(sess.ID, "main", p.name, "", "m2", ""); err != nil {
		t.Fatal(err)
	}
	res, err := h.eng.Ask(context.Background(), sess.ID, "two", collaboration.AskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "m2:two" {
		t.Fatalf("text = %q", res.Text)
	}
	if len(p.tasks) != 2 || p.tasks[1].Model != "m2" || p.tasks[1].ResumeID != "native-fake-a-1" {
		t.Fatal(p.tasks)
	}
	sess, _ = h.eng.GetSession(sess.ID)
	if sess.Agents["main"].Model != "m2" {
		t.Fatalf("agent state = %+v", sess.Agents["main"])
	}
}

func TestProviderSwitchReplaysContextBothWays(t *testing.T) {
	pa := &fakeProvider{
		name: "fake-a",
		respond: func(prompt, _ string) string {
			return "A:" + prompt
		},
	}
	pb := &fakeProvider{
		name: "fake-b",
		respond: func(prompt, _ string) string {
			return "B:" + prompt
		},
	}
	h := newHarness(t, pa, pb)
	sess := h.newSession(t, "fake-a")

	if _, err := h.eng.Ask(context.Background(), sess.ID, "one", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SwitchProvider(sess.ID, "main", "fake-b", "", "", ""); err != nil {
		t.Fatal(err)
	}
	confirmDir(t, h, sess.ID, "main")
	if _, err := h.eng.Ask(context.Background(), sess.ID, "two", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	bPrompts := pb.prompts()
	if len(bPrompts) != 1 {
		t.Fatalf("fake-b turns = %v", bPrompts)
	}
	if !strings.Contains(bPrompts[0], "[loom handoff]") || !strings.Contains(bPrompts[0], "A:one") {
		t.Fatalf("fake-b did not receive the handoff:\n%s", bPrompts[0])
	}

	if err := h.eng.SwitchProvider(sess.ID, "main", "fake-a", "", "", ""); err != nil {
		t.Fatal(err)
	}
	confirmDir(t, h, sess.ID, "main")
	if _, err := h.eng.Ask(context.Background(), sess.ID, "three", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	aPrompts := pa.prompts()
	if len(aPrompts) != 2 {
		t.Fatalf("fake-a turns = %v", aPrompts)
	}
	if !strings.Contains(aPrompts[1], "[loom context sync]") || !strings.Contains(aPrompts[1], "user(main) [seq 3]: two") {
		t.Fatalf("fake-a did not receive the delta sync:\n%s", aPrompts[1])
	}
	if len(pa.tasks) != 2 || pa.tasks[1].ResumeID != "native-fake-a-1" {
		t.Fatal(pa.tasks)
	}
}

func TestA2ADelegationRunsInSameSession(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		respond: func(prompt, _ string) string {
			if strings.HasPrefix(strings.TrimSpace(prompt), "delegate now") {
				return "ok\n@reviewer: check this"
			}
			return "reviewed"
		},
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")

	res, err := h.eng.Ask(context.Background(), sess.ID, "delegate now", collaboration.AskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Delegated) != 1 || res.Delegated[0].To != "reviewer" {
		t.Fatalf("delegated = %+v", res.Delegated)
	}
	msgs, _ := h.store.ListMessages(sess.ID, 0)
	if len(msgs) != 4 {
		t.Fatalf("messages = %d: %+v", len(msgs), msgs)
	}
	if msgs[2].Kind != "delegate" || msgs[2].Agent != "reviewer" || msgs[2].From != "main" {
		t.Fatalf("delegate message = %+v", msgs[2])
	}
	if msgs[3].Text != "reviewed" {
		t.Fatalf("reviewer reply = %q", msgs[3].Text)
	}
	events, _ := h.store.ListEvents(sess.ID, 0)
	if !hasEvent(events, "a2a.delegate") {
		t.Fatalf("no a2a.delegate event: %+v", events)
	}
}

func TestA2ADepthLimitStopsRecursion(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		respond: func(prompt, _ string) string {
			if strings.HasPrefix(strings.TrimSpace(prompt), "start") {
				return "@reviewer: look"
			}
			return "@main: back at you"
		},
	}
	h := newHarness(t, p)
	h.cfg.A2A.MaxDepth = 1
	sess := h.newSession(t, "fake-a")

	if _, err := h.eng.Ask(context.Background(), sess.ID, "start", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	msgs, _ := h.store.ListMessages(sess.ID, 0)
	if len(msgs) != 4 {
		t.Fatalf("delegation exceeded depth limit: %d messages", len(msgs))
	}
	events, _ := h.store.ListEvents(sess.ID, 0)
	if !hasEvent(events, "a2a.limit") {
		t.Fatalf("no a2a.limit event")
	}
}

func TestDeleteSessionPreservesAgentDirectory(t *testing.T) {
	p := &fakeProvider{name: "fake-a", respond: func(string, string) string { return "x" }}
	h := newHarness(t, p)
	dir := t.TempDir()
	sess, err := h.eng.NewSession(context.Background(), collaboration.NewSessionOptions{Cwd: dir, Provider: p.name})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.eng.DeleteSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("agent directory lost: %v", err)
	}
	if _, err := h.eng.GetSession(sess.ID); err == nil {
		t.Fatal("session still readable")
	}
}

func hasEvent(events []collaboration.TurnEvent, typ string) bool {
	for _, e := range events {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func TestModelInheritanceAfterRestart(t *testing.T) {
	ctx := context.Background()
	p := &fakeProvider{name: "devbox", respond: func(_, model string) string { return model }}
	h := newHarness(t, p)
	c := teamCatalog()
	c.Agents["pay"] = collaboration.Agent{Provider: p.name, Model: "m2"}
	if err := h.eng.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	s, err := h.eng.NewSession(ctx, collaboration.NewSessionOptions{Cwd: ".", Agent: "pay"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(model, resume string) {
		t.Helper()
		saved, err := h.eng.GetSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		var shown collaboration.Member
		for _, member := range h.eng.Members(saved, c) {
			if member.Name == "pay" {
				shown = member
			}
		}
		if shown.Model != model || shown.Provider != p.name {
			t.Fatalf("displayed binding = %+v, want %s on %s", shown, model, p.name)
		}
		if _, err := h.eng.Ask(ctx, s.ID, "hello", collaboration.AskOptions{}); err != nil {
			t.Fatal(err)
		}
		task := p.tasks[len(p.tasks)-1]
		if task.Model != shown.Model || task.ResumeID != resume {
			t.Fatalf("executed model %q, resume %q", task.Model, task.ResumeID)
		}
	}
	check("m2", "")
	if err := h.eng.SwitchProvider(s.ID, "pay", p.name, "", "m1", ""); err != nil {
		t.Fatal(err)
	}
	check("m1", "native-devbox-1")
	if err := h.eng.SwitchProvider(s.ID, "pay", p.name, "", "", ""); err != nil {
		t.Fatal(err)
	}
	saved, err := h.eng.GetSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a := saved.Agents["pay"]; a.Provider != p.name || a.Cwd != "." || a.Model != "" {
		t.Fatalf("expected bound directory and inherited model: %+v", a)
	}
	c.Agents["pay"] = collaboration.Agent{Provider: p.name, Model: "new-default"}
	if err := h.eng.SaveCatalog(c); err != nil {
		t.Fatal(err)
	}
	h.eng = collaboration.New(context.Background(), h.cfg, h.store, h.runners, knowledge.NewWorkflows(filepath.Join(h.cfg.Home, "workflows")))
	check("new-default", "native-devbox-1")
}

type interrupted struct{ *fakeProvider }

func (p interrupted) Execute(context.Context, protocol.ExecutionRequest, protocol.Stream) (*protocol.Result, error) {
	return nil, context.Canceled
}
func TestInterruptKeepsPriorResumeID(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, m string) string { return "ok" }}
	h := newHarness(t, p)
	s := h.newSession(t, p.name)
	ask := func() error {
		_, err := h.eng.Ask(context.Background(), s.ID, "work", collaboration.AskOptions{})
		return err
	}
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	h.runners[p.name] = interrupted{p}
	if err := ask(); err == nil {
		t.Fatal("expected cancellation")
	}
	h.runners[p.name] = p
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	if p.tasks[1].ResumeID != "native-dev-1" {
		t.Fatal("lost native session")
	}
}
