package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member"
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

type alternateArgs struct {
	Key      string   `json:"key"`
	Audience []string `json:"audience"`
	Body     string   `json:"body"`
}

func (a *alternateArgs) Command() (ai.Send, error) {
	return ai.Send{Operation: a.Key, Text: a.Body, Recipients: a.Audience}, nil
}
func (alternateInteraction) SendTool() *ai.SendTool {
	return &ai.SendTool{Description: "Alternate sending instructions.", NewArguments: func() ai.SendArguments { return &alternateArgs{} }}
}
func (alternateInteraction) Decode(s string, tool bool) ai.Final {
	if s == "DONE" {
		return ai.Final{}
	}
	return ai.Final{Draft: member.Literal(s)}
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
		if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "send_message" || tools.Tools[0].Description != policy.SendTool().Description {
			t.Fatal(tools, err)
		}
		send := func(op, text, to string, wantErr bool) string {
			t.Helper()
			args := map[string]any{"operation_id": op, "text": text, "to": []string{to, to}}
			if _, alt := policy.(alternateInteraction); alt {
				args = map[string]any{"key": op, "body": text, "audience": []string{to, to}}
			}
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "send_message", Arguments: args})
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
		stale := eng.BindSender(task.MemberGrant).Send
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

func toolFixture(t *testing.T, policy ai.Interaction, options ...collaboration.PolicyOption) (context.Context, *collaboration.Engine, *collaboration.Session, *toolRunner) {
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
	eng := collaboration.New(ctx, cfg, st, map[string]protocol.Executor{"fake": runner}, knowledge.NewWorkflows(""), recent.Policy{}, policy, options...)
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
	send := e.BindSender(task.MemberGrant).Send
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
	q, err := e.NewChild(p.ID, session.Settings{Owner: "a"}, "", ".", "")
	ok(err)
	ok(e.Send(p.ID, "a", "ask the team", true))
	first := next()
	if !strings.Contains(first.SystemPrompt, q.ID) {
		t.Fatal(first.SystemPrompt)
	}
	request, err := e.BindSender(first.MemberGrant).Send(ctx, ai.Send{Operation: "1", Recipients: []string{q.ID}, Text: "project only"})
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
	report, err := e.BindSender(second.MemberGrant).Send(ctx, ai.Send{Operation: "2", Recipients: []string{p.ID}, Text: "done"})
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
		send = e.BindSender(task.MemberGrant).Send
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

func (p *countingInteraction) Render(data ai.PromptData) []protocol.Block {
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

type pausedInteraction struct {
	hybrid.Policy
	entered, release chan struct{}
	once             sync.Once
}

func (p *pausedInteraction) Render(in ai.PromptData) []protocol.Block {
	if in.Messages[0].Text == "pause" {
		p.once.Do(func() { close(p.entered); <-p.release })
	}
	return p.Policy.Render(in)
}

func TestAdmissionDoesNotLockOtherMembers(t *testing.T) {
	policy := &pausedInteraction{entered: make(chan struct{}), release: make(chan struct{})}
	ctx, e, g, r := toolFixture(t, policy)
	var resume sync.Once
	unblock := func() { resume.Do(func() { close(policy.release) }) }
	defer unblock()
	first := make(chan error, 1)
	go func() { first <- e.Send(g.ID, "a", "pause", true) }()
	select {
	case <-policy.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	independent := make(chan error, 1)
	go func() {
		if _, err := e.Ask(ctx, g.ID, "second", collaboration.AskOptions{Agent: "b"}); err != nil {
			independent <- err
			return
		}
		s, err := e.GetSession(g.ID)
		if err == nil {
			err = e.Withdraw(g.ID, s.History[0].ID)
		}
		independent <- err
	}()
	select {
	case err := <-independent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked a different member or withdrawal while rendering")
	}
	unblock()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	e.Close()
	s, err := e.GetSession(g.ID)
	if err != nil || len(s.Executions) != 1 || s.Executions[0].Agent != "b" || len(r.ready) != 0 {
		t.Fatal("withdrawn input reached runtime", err)
	}
}

func TestPolicySelectionFrozenPerAttempt(t *testing.T) {
	ctx, e, g, r := toolFixture(t, hybrid.Policy{}, collaboration.WithInteraction(alternateInteraction{}))
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	next := func() protocol.ExecutionRequest {
		check(e.Send(g.ID, "a", "ask", true))
		select {
		case req := <-r.ready:
			return req
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return protocol.ExecutionRequest{}
		}
	}
	wait := func() {
		for e.Active(g.ID) {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	first := next()
	host := httptest.NewUnstartedServer(nil)
	defer host.Close()
	handler, err := newHandler(ctx, e, host.Listener.Addr().(*net.TCPAddr), "")
	check(err)
	host.Config.Handler = handler
	host.Start()
	assertTool := func(grant, want string) {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		connection, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: host.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(grant)}}, nil)
		check(err)
		defer connection.Close()
		list, err := connection.ListTools(ctx, nil)
		check(err)
		if len(list.Tools) != 1 || list.Tools[0].Description != want {
			t.Fatalf("wrong tool description for attempt, want %q", want)
		}
		schema, err := json.Marshal(list.Tools[0].InputSchema)
		check(err)
		alternate := want == (alternateInteraction{}).SendTool().Description
		if strings.Contains(string(schema), `"audience"`) != alternate || strings.Contains(string(schema), `"operation_id"`) == alternate {
			t.Fatalf("schema does not match attempt: %s", schema)
		}
	}
	policy := session.DefaultPolicy()
	policy.Interaction = "missing"
	if e.SetPolicy(g.ID, policy) == nil {
		t.Fatal("unknown policy accepted")
	}
	policy.Interaction = "alternate/test"
	check(e.SetPolicy(g.ID, policy))
	assertTool(first.MemberGrant, hybrid.Policy{}.SendTool().Description)
	r.finish <- "[[silent]]"
	wait()
	task := next()
	assertTool(task.MemberGrant, alternateInteraction{}.SendTool().Description)
	if task.ResumeID != "" || !strings.Contains(task.SystemPrompt, "DONE") {
		t.Fatal(task)
	}
	r.finish <- "DONE"
	wait()
	s, err := e.GetSession(g.ID)
	check(err)
	if len(s.History) != 2 || s.Executions[0].Config.Interaction != "hybrid/v2" || s.Executions[1].Config.Interaction != "alternate/test" {
		t.Fatal(s.History)
	}
}

func TestTeamAndLocalApproval(t *testing.T) {
	ctx, e, p, r := toolFixture(t, hybrid.Policy{})
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	q, err := e.NewChild(p.ID, session.Settings{Owner: "a"}, "", ".", "")
	ok(err)
	ok(e.SetPolicy(p.ID, session.Policy{Limit: 1}))
	ok(e.Send(p.ID, "a", "request", true))
	var runner protocol.ExecutionRequest
	select {
	case runner = <-r.ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	b := p.Agents["b"].ID
	cmd := ai.Send{Operation: "mixed", Recipients: []string{q.ID, b, q.ID, p.HumanID}, Text: "check"}
	receipt, err := e.BindSender(runner.MemberGrant).Send(ctx, cmd)
	ok(err)
	if receipt.Status != "waiting" || len(receipt.Deliveries) != 3 {
		t.Fatal(receipt)
	}
	current, err := e.GetSession(p.ID)
	ok(err)
	team, err := e.GetSession(q.ID)
	ok(err)
	if current.Delivery(receipt.MessageID, p.HumanID) == nil || current.Delivery(receipt.MessageID, b) != nil || len(team.Deliveries) != 0 {
		t.Fatal("partial delivery")
	}
	ok(e.Decide(p.ID, receipt.MessageID, true))
	ok(e.Decide(p.ID, receipt.MessageID, true))
	current, err = e.GetSession(p.ID)
	ok(err)
	team, err = e.GetSession(q.ID)
	ok(err)
	if current.AutoCount != 2 || current.Delivery(receipt.MessageID, b) == nil || len(team.Deliveries) != 1 || team.Deliveries[0].MessageID != receipt.MessageID {
		t.Fatal(current, team)
	}
}

type slowDecoder struct{ *pausedInteraction }

func (p slowDecoder) Decode(text string, tool bool) ai.Final {
	if text == "delayed" {
		close(p.entered)
		<-p.release
	}
	return p.Policy.Decode(text, tool)
}

func TestDecodeDoesNotBlockOtherMembers(t *testing.T) {
	policy := slowDecoder{&pausedInteraction{entered: make(chan struct{}), release: make(chan struct{})}}
	ctx, e, g, r := toolFixture(t, policy)
	defer close(policy.release)
	if err := e.Send(g.ID, "a", "work", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.finish <- "delayed"
	select {
	case <-policy.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	done := make(chan error, 1)
	go func() { _, err := e.Ask(ctx, g.ID, "other", collaboration.AskOptions{Agent: "b"}); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("decoding blocked another member")
	}
}

func TestPolicyChangeDuringPreparation(t *testing.T) {
	policy := &pausedInteraction{entered: make(chan struct{}), release: make(chan struct{})}
	ctx, e, g, r := toolFixture(t, policy, collaboration.WithInteraction(alternateInteraction{}))
	defer func() {
		select {
		case <-policy.release:
		default:
			close(policy.release)
		}
	}()
	if err := e.Send(g.ID, "a", "pause", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-policy.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	v := g.Policy
	v.Interaction = alternateInteraction{}.ID()
	if err := e.SetPolicy(g.ID, v); err != nil {
		t.Fatal(err)
	}
	close(policy.release)
	select {
	case first := <-r.ready:
		if !strings.Contains(first.SystemPrompt, "Finish with DONE") {
			t.Fatal("stale plan submitted", first.SystemPrompt)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.finish <- "DONE"
}

type alteredFiles struct{ hybrid.Policy }

func (p alteredFiles) Build(in ai.PromptInput) (ai.Prompt, error) {
	v, err := p.Policy.Build(in)
	v.Input = append(v.Input, protocol.Block{Type: "artifact", Artifact: "unrequested"})
	return v, err
}
func TestPolicyCannotAddFiles(t *testing.T) {
	ctx, e, g, r := toolFixture(t, alteredFiles{})
	_, err := e.Ask(ctx, g.ID, "fake file", collaboration.AskOptions{Agent: "a"})
	if err == nil || !strings.Contains(err.Error(), "附件") || len(r.ready) > 0 {
		t.Fatal(err)
	}
}
