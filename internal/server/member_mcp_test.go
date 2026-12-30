package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/config"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/interaction/hybrid"
	"loom/internal/server/store"
)

type toolRunner struct {
	ready  chan protocol.ExecutionRequest
	finish chan string
}

func (*toolRunner) ConfigureMachine(resource.Settings) {}
func (*toolRunner) Machine() resource.Machine {
	return resource.Machine{Online: true, Harnesses: []resource.Harness{{Name: "fake", Primary: true, QueueLimit: 5, Tools: []string{"loom.send_message"}}}}
}
func (p *toolRunner) Execute(ctx context.Context, q protocol.ExecutionRequest, s protocol.Stream) (*protocol.Result, error) {
	if err := s.OnStarted(); err != nil {
		return nil, err
	}
	if q.MemberGrant == "" {
		return &protocol.Result{Text: "received"}, nil
	}
	select {
	case p.ready <- q:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case answer := <-p.finish:
		return &protocol.Result{Text: answer, NativeID: "native"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(req)
}

// Use the real HTTP listener, streamable transport, policy, scheduler and
// file store. Only the process that would invoke the model is controlled.
func TestMemberMCP(t *testing.T) {
	t.Run("hybrid", func(t *testing.T) { checkMemberMCP(t, hybrid.Policy{}, "[[silent]]") })
	t.Run("alternate", func(t *testing.T) { checkMemberMCP(t, alternateInteraction{}, "DONE") })
}

// A second implementation with different instructions, tool help and
// response syntax must satisfy the exact same publication tests.
type alternateInteraction struct{ hybrid.Policy }

func (alternateInteraction) ID() string { return "alternate/test" }
func (alternateInteraction) Build(in ai.PromptInput) (ai.Prompt, error) {
	return ai.Prompt{System: "Use send_message. Finish with DONE.", Input: in.Input}, nil
}
func (alternateInteraction) SendDescription() string { return "Alternate sending instructions." }
func (alternateInteraction) Decode(s string, tool bool) ai.Final {
	if s == "DONE" {
		return ai.Final{}
	}
	return ai.Final{Text: s}
}

func checkMemberMCP(t *testing.T, policy ai.Interaction, silent string) {
	ctx, eng, group, runner := toolFixture(t, policy)
	a, b := group.Agents["a"], group.Agents["b"]
	var err error
	pol := session.DefaultPolicy()
	pol.Limit = 1
	if err = eng.SetPolicy(group.ID, pol); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewUnstartedServer(nil)
	defer host.Close()
	host.Config.Handler, err = newHandler(ctx, eng, host.Listener.Addr().(*net.TCPAddr), "")
	if err != nil {
		t.Fatal(err)
	}
	host.Start()
	post := func(path, body, token, origin string, code int) {
		t.Helper()
		r, _ := http.NewRequestWithContext(ctx, "POST", host.URL+path, strings.NewReader(body))
		r.Header.Set("X-Loom", "1")
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		res, err := host.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != code {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	post("/mcp", "{}", "", "", 401)
	post("/mcp", "{}", "invalid", "", 401)
	totalDeliveries := 0
	var previousGrant string
	for _, tc := range []struct {
		final    string
		active   bool
		messages int
	}{
		{silent, false, 0},
		{"@b literal answer", false, 1},
		{silent, true, 2},
		{"@b literal answer", true, 3},
	} {
		totalDeliveries++
		post("/api/ask", `{"ID":"`+group.ID+`","agent":"a","text":"hello"}`, "", "", 200)
		var task protocol.ExecutionRequest
		select {
		case task = <-runner.ready:
		case <-ctx.Done():
			t.Fatal("timeout waiting for member")
		}
		if previousGrant != "" {
			post("/mcp", "{}", previousGrant, "", 401)
		}
		previousGrant = task.MemberGrant
		if !strings.Contains(task.SystemPrompt, silent) || !strings.Contains(task.SystemPrompt, "send_message") || strings.Contains(task.SystemPrompt, task.MemberGrant) {
			t.Fatal("bad tool prompt")
		}
		post("/mcp", "{}", task.MemberGrant, "https://other.invalid", 403)
		client := mcp.NewClient(&mcp.Implementation{Name: "harness", Version: "test"}, nil)
		cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: host.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(task.MemberGrant)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		tools, err := cs.ListTools(ctx, nil)
		if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "send_message" || tools.Tools[0].Description != policy.SendDescription() {
			t.Fatal(tools, err)
		}
		send := func(op, text, to string, wantErr bool) string {
			t.Helper()
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "send_message", Arguments: map[string]any{"operation_id": op, "text": text, "to": []string{to, to}}})
			if err != nil || res.IsError != wantErr {
				t.Fatalf("send %s: %+v, %v", op, res, err)
			}
			data, _ := json.Marshal(res.StructuredContent)
			return string(data)
		}
		wantCount := 0
		if tc.active {
			totalDeliveries++
			wantCount = 1
			send("bad", "no", "not-a-member", true)
			got := send("1", "@a literal", b.ID, false)
			if !strings.Contains(got, "published") || send("1", "@a literal", b.ID, false) != got {
				t.Fatal(got)
			}
			send("1", "different", b.ID, true)
			if got = send("2", "@a literal", b.ID, false); !strings.Contains(got, "waiting") {
				t.Fatal(got)
			}
		}
		cs.Close()
		stale := eng.BindSender(task.MemberGrant)
		if stale == nil {
			t.Fatal("grant not active")
		}
		runner.finish <- tc.final
		for eng.Active(group.ID) {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
		post("/mcp", "{}", task.MemberGrant, "", 401)
		if _, err := stale(ctx, ai.Send{Operation: "late", Recipients: []string{b.ID}, Text: "late"}); err == nil {
			t.Fatal("accepted a stale sender")
		}
		state, err := eng.GetSession(group.ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(state)
		if strings.Contains(string(raw), task.MemberGrant) {
			t.Fatal("persisted member grant")
		}
		count := 0
		for _, m := range state.History {
			if m.ExecutionID == task.ID {
				count++
				if m.Sender != a.ID || m.Text == silent {
					t.Fatal(m)
				}
			}
		}
		if count != tc.messages || len(state.Deliveries) != totalDeliveries || state.AutoCount != wantCount {
			t.Fatalf("sent=%d deliveries=%d count=%d", count, len(state.Deliveries), state.AutoCount)
		}
	}
}

func toolFixture(t *testing.T, policy ai.Interaction) (context.Context, *collaboration.Engine, *collaboration.Session, *toolRunner) {
	t.Helper()
	t.Setenv("LOOM_STORAGE_URL", "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runner := &toolRunner{make(chan protocol.ExecutionRequest, 1), make(chan string, 1)}
	cfg := &config.Config{DefaultAgent: "a", DefaultProvider: "fake", DefaultWorkflow: "default", A2A: config.A2AConfig{Enabled: true}, Agents: []config.AgentSpec{{Name: "a", Provider: "fake"}, {Name: "b", Provider: "fake"}}}
	eng := collaboration.New(ctx, cfg, st, map[string]protocol.Executor{"fake": runner}, knowledge.NewWorkflows(""), recent.Policy{}, policy)
	t.Cleanup(eng.Close)
	cat, err := eng.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	cat.Services["loom"] = "Loom"
	if err = eng.SaveCatalog(cat); err != nil {
		t.Fatal(err)
	}
	group, err := eng.NewSession(ctx, collaboration.NewSessionOptions{Agent: "a", Cwd: ".", Provider: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	a := group.Agents["a"]
	a.Tools = []string{"loom.send_message"}
	if err = eng.SaveAgent(group.ID, "a", a, false); err != nil {
		t.Fatal(err)
	}
	b := group.Agents["b"]
	b.Cwd = "."
	if err = eng.SaveAgent(group.ID, "b", b, false); err != nil {
		t.Fatal(err)
	}

	group, err = eng.GetSession(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, eng, group, runner
}

func TestToolDeliveryFactsAndRebuild(t *testing.T) {
	ctx, e, p, r := toolFixture(t, hybrid.Policy{})
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	next := func() protocol.ExecutionRequest {
		t.Helper()
		select {
		case q := <-r.ready:
			return q
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return protocol.ExecutionRequest{}
		}
	}
	wait := func() {
		t.Helper()
		for e.Active(p.ID) {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	b := p.Agents["b"].ID
	ok(e.Post(p.ID, "public only"))
	ok(e.Participation(p.ID, b, "offline"))
	ok(e.Send(p.ID, "a", "hello", true))
	task := next()
	send := e.BindSender(task.MemberGrant)
	cmd := ai.Send{Operation: "op", Recipients: []string{b, p.HumanID, b}, Text: "test mobile"}
	got, err := send(ctx, cmd)
	ok(err)
	if len(got.Deliveries) != 2 || got.Deliveries[0].Reason != "offline" || got.Deliveries[1].State != "available" {
		t.Fatal(got)
	}
	ok(e.Participation(p.ID, b, "online"))
	again, err := send(ctx, cmd)
	ok(err)
	if again.MessageID != got.MessageID || again.Deliveries[0].State != "skipped" {
		t.Fatal(again)
	}
	_, err = send(ctx, ai.Send{Operation: "post", Recipients: []string{}, Text: "notice"})
	ok(err)
	r.finish <- "[[silent]]"
	wait()
	state, err := e.GetSession(p.ID)
	ok(err)
	if len(state.History) != 4 || len(state.Deliveries) != 3 || len(r.ready) != 0 {
		t.Fatal(state)
	}
	// A new model requires a fresh native thread.
	a := state.Agents["a"]
	a.Model = "other"
	ok(e.SaveAgent(p.ID, "a", a, false))
	ok(e.Send(p.ID, "a", "continue", true))
	task = next()
	if task.ResumeID != "" || !strings.Contains(task.Prompt, "@["+b+"] b (skipped)") || !strings.Contains(task.Prompt, "test mobile") || strings.Contains(task.Prompt, "public only") {
		t.Fatal(task.Prompt)
	}
	ok(e.Participation(p.ID, a.ID, "clear"))
	r.finish <- "STALE"
	wait()
	state, err = e.GetSession(p.ID)
	ok(err)
	if len(state.History) != 5 || state.Executions[1].ReplyID != "" || state.Executions[1].Error == "" {
		t.Fatal(state)
	}
}

func TestTeamUsesOneHistoryPerPost(t *testing.T) {
	ctx, e, p, r := toolFixture(t, hybrid.Policy{})
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	next := func() protocol.ExecutionRequest {
		t.Helper()
		select {
		case q := <-r.ready:
			return q
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return protocol.ExecutionRequest{}
		}
	}
	q, err := e.NewChild(p.ID, session.Settings{Owner: "a"}, ".", "")
	ok(err)
	ok(e.Send(p.ID, "a", "ask the team", true))
	first := next()
	if !strings.Contains(first.SystemPrompt, q.ID) {
		t.Fatal(first.SystemPrompt)
	}
	request, err := e.BindSender(first.MemberGrant)(ctx, ai.Send{Operation: "1", Recipients: []string{q.ID}, Text: "project only"})
	ok(err)
	// Both owners can run at once. They both finish silently in this test.
	second := next()
	if !strings.Contains(second.Prompt, "project only") || !strings.Contains(second.SystemPrompt, p.ID) {
		t.Fatal(second.Prompt, second.SystemPrompt)
	}
	v := q.Settings
	v.Owner = "b"
	if e.UpdateSession(q.ID, v) == nil {
		t.Fatal("owner changed in flight")
	}
	report, err := e.BindSender(second.MemberGrant)(ctx, ai.Send{Operation: "2", Recipients: []string{p.ID}, Text: "done"})
	ok(err)
	r.finish <- "[[silent]]"
	r.finish <- "[[silent]]"
	next()
	r.finish <- "[[silent]]"
	for e.Active(p.ID) || e.Active(q.ID) {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	parent, err := e.GetSession(p.ID)
	ok(err)
	team, err := e.GetSession(q.ID)
	ok(err)
	answer := parent.Message(report.MessageID)
	if len(team.History) != 0 || len(team.Deliveries) != 1 || team.Deliveries[0].MessageID != request.MessageID || answer == nil || answer.SenderSession != team.ID || answer.Sender != "" || answer.ExecutionID != "" || parent.AutoCount != 2 || team.AutoCount != 0 {
		t.Fatal(parent, team)
	}
}

func TestHumanDeliveryOutsideAutomaticBudget(t *testing.T) {
	ctx, e, p, r := toolFixture(t, hybrid.Policy{})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pol := session.DefaultPolicy()
	pol.Limit = 1
	check(e.SetPolicy(p.ID, pol))
	check(e.Send(p.ID, "a", "start", true))
	var send ai.Sender
	select {
	case task := <-r.ready:
		send = e.BindSender(task.MemberGrant)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	post := func(op string, ids ...string) ai.Receipt {
		t.Helper()
		got, err := send(ctx, ai.Send{Operation: op, Recipients: ids, Text: op})
		check(err)
		return got
	}
	get := func() *collaboration.Session { v, err := e.GetSession(p.ID); check(err); return v }
	b := p.Agents["b"].ID
	if got := post("human", p.HumanID); get().AutoCount != 0 || got.Deliveries[0].State != "available" {
		t.Errorf("human spent budget: %+v", got)
	}
	if got := post("agent", b); got.Status != "published" || get().AutoCount != 1 {
		t.Errorf("agent: %+v", got)
	}
	got := post("mixed", b, p.HumanID, b)
	s := get()
	if got.Status != "waiting" || got.Deliveries[1].State != "available" || s.Delivery(got.MessageID, b) != nil || len(s.Approvals) != 1 || len(s.Approvals[0].MemberIDs) != 1 || s.Approvals[0].MemberIDs[0] != b {
		t.Fatalf("mixed: %+v %+v", got, s.Approvals)
	}
	check(e.Decide(p.ID, got.MessageID, true))
	check(e.Decide(p.ID, got.MessageID, true))
	if e.Decide(p.ID, got.MessageID, false) == nil {
		t.Fatal("changed an approved decision")
	}
	cancelled := post("cancel", b)
	check(e.Decide(p.ID, cancelled.MessageID, false))
	check(e.Decide(p.ID, cancelled.MessageID, false))
	if e.Decide(p.ID, cancelled.MessageID, true) == nil {
		t.Fatal("revived a cancelled decision")
	}
	s = get()
	if s.AutoCount != 1 || s.Delivery(got.MessageID, b) == nil || len(s.Deliveries) != 5 {
		t.Fatalf("after approval: %+v", s.Deliveries)
	}
	r.finish <- "[[silent]]"
}

type countingInteraction struct {
	hybrid.Policy
	calls atomic.Int32
}

func (p *countingInteraction) Render(data ai.PromptData) string {
	p.calls.Add(1)
	return p.Policy.Render(data)
}

func TestNoPromptBeforeAdmission(t *testing.T) {
	policy := &countingInteraction{}
	_, e, g, _ := toolFixture(t, policy)
	a := g.Agents["a"]
	a.Cwd = ""
	if err := e.SaveAgent(g.ID, "a", a, false); err != nil {
		t.Fatal(err)
	}
	if err := e.Send(g.ID, "a", "draft", true); err != nil {
		t.Fatal(err)
	}
	s, err := e.GetSession(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Executions) != 0 || len(s.Deliveries) != 1 || s.Deliveries[0].State != "pending" {
		t.Fatal("expected one waiting message")
	}
	if err := e.Withdraw(g.ID, s.History[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := policy.calls.Load(); n != 0 {
		t.Fatalf("unsubmitted draft rendered %d times", n)
	}
}
