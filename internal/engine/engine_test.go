package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"loom/internal/config"
	"loom/internal/domain"
	"loom/internal/provider"
	"loom/internal/store"
	"loom/internal/workflow"
)

// fakeConv is a scripted native conversation. It records every prompt it is
// given so tests can assert on handoff/sync injections.
type fakeConv struct {
	p      *fakeProvider
	opts   provider.OpenOptions
	model  string
	native string
	mu     sync.Mutex
	turns  []string
	closed bool
}

func (c *fakeConv) Turn(ctx context.Context, req provider.TurnRequest) (*provider.TurnResult, error) {
	c.mu.Lock()
	c.turns = append(c.turns, req.Prompt)
	c.mu.Unlock()
	text := c.p.respond(req.Prompt, c.model)
	if req.OnText != nil {
		req.OnText(text)
	}
	return &provider.TurnResult{Text: text, NativeID: c.native, Usage: provider.Usage{InputTokens: 1, OutputTokens: 2}}, nil
}

func (c *fakeConv) Interrupt() error { return nil }

func (c *fakeConv) SetModel(_ context.Context, model string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.model = model
	return nil
}

func (c *fakeConv) NativeID() string { return c.native }
func (c *fakeConv) Model() string    { return c.model }

func (c *fakeConv) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

type fakeProvider struct {
	name    string
	caps    provider.Capabilities
	respond func(prompt, model string) string

	mu     sync.Mutex
	opened []provider.OpenOptions
	convs  []*fakeConv
}

func (p *fakeProvider) Name() string                        { return p.name }
func (p *fakeProvider) Capabilities() provider.Capabilities { return p.caps }
func (p *fakeProvider) Models() []string                    { return []string{"m1", "m2"} }

func (p *fakeProvider) Open(_ context.Context, opts provider.OpenOptions) (provider.Conversation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opened = append(p.opened, opts)
	c := &fakeConv{
		p: p, opts: opts, model: opts.Model,
		native: "native-" + p.name + "-" + itoa(len(p.convs)+1),
	}
	p.convs = append(p.convs, c)
	return c, nil
}

func (p *fakeProvider) prompts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.convs) == 0 {
		return nil
	}
	p.convs[0].mu.Lock()
	defer p.convs[0].mu.Unlock()
	return append([]string(nil), p.convs[0].turns...)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

type harness struct {
	eng   *Engine
	cfg   *config.Config
	store *store.Store
}

func newHarness(t *testing.T, ps ...*fakeProvider) *harness {
	t.Helper()
	home := t.TempDir()
	st, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[string]provider.Provider{}
	specs := map[string]domain.ProviderSpec{}
	for _, p := range ps {
		providers[p.name] = p
		specs[p.name] = domain.ProviderSpec{
			Name: p.name, Type: "fake", Command: "fake",
			DefaultModel: "m1", Models: []string{"m1", "m2"},
		}
	}
	cfg := &config.Config{
		Home:            home,
		Paths:           config.PathsFor(home),
		DefaultProvider: ps[0].name,
		DefaultAgent:    "main",
		DefaultWorkflow: "default",
		MaxFollowups:    4,
		A2A:             config.A2AConfig{Enabled: true, MaxDepth: 2, MaxTurns: 6},
		Agents: []domain.AgentSpec{
			{Name: "main", Provider: ps[0].name, Model: "m1"},
			{Name: "reviewer", Provider: ps[0].name, Model: "m1"},
		},
		Providers: specs,
	}
	wf := workflow.New(filepath.Join(home, "workflows"))
	return &harness{eng: New(cfg, st, providers, wf), cfg: cfg, store: st}
}

func (h *harness) newSession(t *testing.T, providerName string) *domain.Session {
	t.Helper()
	sess, err := h.eng.NewSession(context.Background(), NewSessionOptions{
		Agent: "main", Provider: providerName,
	})
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func TestAskPersistsAndReusesNativeThread(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		caps: provider.Capabilities{Streaming: true, NativeResume: true},
		respond: func(prompt, _ string) string {
			return "reply:" + prompt
		},
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")

	res, err := h.eng.Ask(context.Background(), sess.ID, "one", AskOptions{})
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
	th := sess.Threads[domain.ThreadKey("main", "fake-a")]
	if th.NativeID != "native-fake-a-1" || th.LastSeq != 2 {
		t.Fatalf("thread = %+v", th)
	}

	if _, err := h.eng.Ask(context.Background(), sess.ID, "two", AskOptions{}); err != nil {
		t.Fatal(err)
	}
	prompts := p.prompts()
	if len(prompts) != 2 {
		t.Fatalf("turns = %v", prompts)
	}
	if prompts[1] != "two" {
		t.Fatalf("second prompt should carry no handoff, got %q", prompts[1])
	}
	if len(p.opened) != 1 {
		t.Fatalf("opened %d times, want 1", len(p.opened))
	}
}

func TestLiveModelSwitchKeepsProcess(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		caps: provider.Capabilities{Streaming: true, NativeResume: true, LiveModelSwitch: true},
		respond: func(prompt, model string) string {
			return model + ":" + prompt
		},
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")
	if _, err := h.eng.Ask(context.Background(), sess.ID, "one", AskOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SwitchModel(sess.ID, "main", "m2"); err != nil {
		t.Fatal(err)
	}
	res, err := h.eng.Ask(context.Background(), sess.ID, "two", AskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "m2:two" {
		t.Fatalf("text = %q", res.Text)
	}
	if len(p.opened) != 1 {
		t.Fatalf("process reopened: opened=%d, want 1", len(p.opened))
	}
	if p.convs[0].model != "m2" {
		t.Fatalf("conversation model = %q", p.convs[0].model)
	}
	sess, _ = h.eng.GetSession(sess.ID)
	if sess.Agents["main"].Model != "m2" {
		t.Fatalf("agent state = %+v", sess.Agents["main"])
	}
}

func TestProviderSwitchReplaysContextBothWays(t *testing.T) {
	pa := &fakeProvider{
		name: "fake-a",
		caps: provider.Capabilities{Streaming: true, NativeResume: true},
		respond: func(prompt, _ string) string {
			return "A:" + prompt
		},
	}
	pb := &fakeProvider{
		name: "fake-b",
		caps: provider.Capabilities{Streaming: true, NativeResume: true},
		respond: func(prompt, _ string) string {
			return "B:" + prompt
		},
	}
	h := newHarness(t, pa, pb)
	sess := h.newSession(t, "fake-a")

	if _, err := h.eng.Ask(context.Background(), sess.ID, "one", AskOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SwitchProvider(sess.ID, "main", "fake-b", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Ask(context.Background(), sess.ID, "two", AskOptions{}); err != nil {
		t.Fatal(err)
	}
	bPrompts := pb.prompts()
	if len(bPrompts) != 1 {
		t.Fatalf("fake-b turns = %v", bPrompts)
	}
	if !strings.Contains(bPrompts[0], "[loom handoff]") || !strings.Contains(bPrompts[0], "A:one") {
		t.Fatalf("fake-b did not receive the handoff:\n%s", bPrompts[0])
	}

	if err := h.eng.SwitchProvider(sess.ID, "main", "fake-a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Ask(context.Background(), sess.ID, "three", AskOptions{}); err != nil {
		t.Fatal(err)
	}
	aPrompts := pa.prompts()
	if len(aPrompts) != 2 {
		t.Fatalf("fake-a turns = %v", aPrompts)
	}
	if !strings.Contains(aPrompts[1], "[loom context sync]") || !strings.Contains(aPrompts[1], "user(main) [seq 3]: two") {
		t.Fatalf("fake-a did not receive the delta sync:\n%s", aPrompts[1])
	}
	if len(pa.opened) != 1 {
		t.Fatalf("fake-a process reopened: opened=%d, want 1", len(pa.opened))
	}
}

func TestA2ADelegationRunsInSameSession(t *testing.T) {
	p := &fakeProvider{
		name: "fake-a",
		caps: provider.Capabilities{Streaming: true, NativeResume: true},
		respond: func(prompt, _ string) string {
			if strings.HasPrefix(strings.TrimSpace(prompt), "delegate now") {
				return "ok\n@@reviewer: check this"
			}
			return "reviewed"
		},
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")

	res, err := h.eng.Ask(context.Background(), sess.ID, "delegate now", AskOptions{})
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
		caps: provider.Capabilities{Streaming: true, NativeResume: true},
		respond: func(prompt, _ string) string {
			if strings.HasPrefix(strings.TrimSpace(prompt), "start") {
				return "@@reviewer: look"
			}
			return "@@main: back at you"
		},
	}
	h := newHarness(t, p)
	h.cfg.A2A.MaxDepth = 1
	sess := h.newSession(t, "fake-a")

	if _, err := h.eng.Ask(context.Background(), sess.ID, "start", AskOptions{}); err != nil {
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

func TestSteerDegradesToFollowupTurn(t *testing.T) {
	p := &fakeProvider{
		name:    "fake-a",
		caps:    provider.Capabilities{Streaming: true, NativeResume: true, Steer: false},
		respond: func(prompt, _ string) string { return "r:" + prompt },
	}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")

	sup := make(chan string, 2)
	sup <- "extra"
	res, err := h.eng.Ask(context.Background(), sess.ID, "one", AskOptions{Supplement: sup})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "r:extra" {
		t.Fatalf("final text = %q", res.Text)
	}
	msgs, _ := h.store.ListMessages(sess.ID, 0)
	if len(msgs) != 4 {
		t.Fatalf("messages = %+v", msgs)
	}
	if msgs[2].Kind != "steer" || msgs[2].Text != "extra" {
		t.Fatalf("steer message = %+v", msgs[2])
	}
}

func TestDeleteSessionRemovesSandbox(t *testing.T) {
	p := &fakeProvider{name: "fake-a", caps: provider.Capabilities{}, respond: func(string, string) string { return "x" }}
	h := newHarness(t, p)
	sess := h.newSession(t, "fake-a")
	if _, err := os.Stat(sess.Cwd); err != nil {
		t.Fatalf("sandbox missing: %v", err)
	}
	if err := h.eng.DeleteSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sess.Cwd); !os.IsNotExist(err) {
		t.Fatalf("sandbox still exists: %v", err)
	}
	if _, err := h.eng.GetSession(sess.ID); err == nil {
		t.Fatal("session still readable")
	}
}

func hasEvent(events []domain.TurnEvent, typ string) bool {
	for _, e := range events {
		if e.Type == typ {
			return true
		}
	}
	return false
}
