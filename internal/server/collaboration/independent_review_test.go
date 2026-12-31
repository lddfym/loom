// Regression probes for the released snapshot. They assert the target architecture.
package collaboration_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/collaboration/trigger"
	"loom/internal/server/knowledge"
	"loom/internal/server/runtimemanager"
)

func reviewOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func reviewGet(t *testing.T, h *fixture, id string) *collaboration.Session {
	t.Helper()
	p, err := h.eng.GetSession(id)
	reviewOK(t, err)
	return p
}
func reviewDone(t *testing.T, h *fixture, id string) {
	t.Helper()
	waitFor(t, func() bool { return !h.eng.Active(id) })
}

func TestIndependentReviewReconnectDelivered(t *testing.T) { reviewReconnect(t, false) }

func TestIndependentReviewReconnectCapacity(t *testing.T) { reviewReconnect(t, true) }
func reviewReconnect(t *testing.T, gap bool) {
	t.Helper()
	h := newHarness(t, &fakeProvider{name: "dev"})
	defer h.eng.Close()
	g := h.newSession(t, "dev")
	ep := runtimemanager.New("dev", "test-only")
	h.runners["dev"] = ep
	ep.Reconcile = func(fs []protocol.Frame) ([]protocol.Frame, error) { return h.eng.Reconcile("dev", fs) }
	ready := make(chan error, 12)

	srv := httptest.NewServer(ep)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	release := make(chan struct{})
	paused := make(chan struct{})
	var once sync.Once
	ep.OnRecoveryChange(func() {
		if gap && ep.Machine().Generation > 1 {
			once.Do(func() { close(paused) })
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		ready <- h.eng.Restore()
	})
	connect := func(rs []protocol.Frame) *protocol.Socket {
		c, _, err := websocket.Dial(ctx, srv.URL+"/v1/runtime", &websocket.DialOptions{HTTPHeader: map[string][]string{"Authorization": {"Bearer test-only"}}})
		reviewOK(t, err)
		s := protocol.Connect(ctx, c)
		reviewOK(t, s.Send(protocol.Frame{Kind: "register", Runtime: "dev", Instance: "same-boot", Harnesses: []protocol.HarnessInfo{{Name: "cli", Primary: true, Limit: 1, QueueLimit: 1}}}))
		reviewOK(t, s.SendReports("dev", "same-boot", rs))
		sync, err := s.Receive()
		reviewOK(t, err)
		if !sync.Ready {
			t.Fatal("no ready")
		}
		select {
		case <-paused:
			return s
		case err := <-ready:
			reviewOK(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return s
	}
	s := connect(nil)
	defer s.Shutdown()
	reviewOK(t, h.eng.Send(g.ID, "main", "do once", true))
	f, err := s.Receive()
	reviewOK(t, err)
	if f.Kind != "message" {
		t.Fatal(f)
	}
	s.Shutdown()
	waitFor(t, func() bool { return !ep.Machine().Online && !h.eng.Active(g.ID) })
	state := "delivered"
	if gap {
		state = "queued"
	}
	s2 := connect([]protocol.Frame{protocol.Status(f.ID, 0, state)})
	defer s2.Shutdown()
	if gap {
		if !ep.AwaitingStart(f.ID) {
			t.Fatal("missing queued report")
		}
		reviewOK(t, h.eng.Send(g.ID, "reviewer", "other lane", true))
		got := reviewGet(t, h, g.ID)
		close(release)
		select {
		case err := <-ready:
			reviewOK(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if len(got.Executions) != 1 || len(reviewGet(t, h, g.ID).Executions) != 1 {
			t.Fatal("queue_limit=1, outstanding recovered work lost its slot")
		}
		reviewOK(t, s2.Send(protocol.Status(f.ID, 0, "running")))
		next, err := s2.Receive()
		reviewOK(t, err)
		if next.Kind != "message" || next.ID == f.ID || next.Content[0].Text != "other lane" {
			t.Fatal(next)
		}
		return
	}
	got := reviewGet(t, h, g.ID)
	d := got.Deliveries[0]
	if d.State != "delivered" || got.Executions[0].State != "running" {
		t.Fatal("live delivery lost", d.State, got.Executions[0].State)
	}
	if h.eng.Confirm(g.ID, f.ID) == nil || h.eng.DeliveryAction(g.ID, d.MessageID, d.MemberID, "redeliver", true) == nil {
		t.Fatal("operator allowed to resubmit a live turn")
	}
	s2.Shutdown()
	waitFor(t, func() bool { return reviewGet(t, h, g.ID).Executions[0].State == "unknown" })
	if reviewGet(t, h, g.ID).Deliveries[0].State != "delivered" {
		t.Fatal("second disconnect erased delivery")
	}
	s3 := connect([]protocol.Frame{protocol.Status(f.ID, 0, "delivered"), protocol.End(f.ID, 0, &protocol.Result{Text: "done"}, "", false)})
	defer s3.Shutdown()
	ack, err := s3.Receive()
	reviewOK(t, err)
	got = reviewGet(t, h, g.ID)
	if ack.Kind != "ack" || ack.ID != f.ID || len(got.Executions) != 1 || len(got.History) != 2 || got.History[1].Text != "done" {
		t.Fatal(ack, got.History)
	}

}

func TestIndependentReviewInvalidCrossGroupReference(t *testing.T) {
	var addr string
	h := newHarness(t, &fakeProvider{name: "dev", respond: func(q, _ string) string {
		if q == "go" {
			return addr + " use [[#999]]"
		}
		return "ok"
	}})
	defer h.eng.Close()
	g := h.newSession(t, "dev")
	child, err := h.eng.NewChild(g.ID, session.Settings{Owner: "main"}, "", ".", "")
	reviewOK(t, err)
	addr = "@群[" + child.ID + "]"
	reviewOK(t, h.eng.Start(g.ID, "main", "go"))
	reviewDone(t, h, g.ID)
	reviewDone(t, h, child.ID)
	p, q := reviewGet(t, h, g.ID), reviewGet(t, h, child.ID)
	if len(q.Deliveries) != 0 || len(q.History) != 0 || p.AutoCount != 0 || len(p.Approvals) != 0 || len(p.History) != 2 || !strings.Contains(p.Executions[0].Error, "引用不存在") {
		t.Errorf("source error=%q, target deliveries=%d, quota charged=%d", p.Executions[0].Error, len(q.Deliveries), p.AutoCount)
	}
}

func TestIndependentReviewIdleBetweenTicks(t *testing.T) {
	h := newHarness(t, &fakeProvider{name: "dev", respond: func(q, _ string) string { return "ok" }})
	defer h.eng.Close()
	g := h.newSession(t, "dev")
	reviewOK(t, h.eng.Schedule(g.ID, trigger.Schedule{Target: g.Agents["main"].ID, Text: "idle", Idle: 1}))
	now := time.Now()
	reviewOK(t, h.eng.Tick(now))

	reviewOK(t, h.eng.Start(g.ID, "main", "intervening work"))
	reviewDone(t, h, g.ID)
	// Advance the clock to the original deadline. The intervening job
	// invalidated it even though no tick observed that job running.
	reviewOK(t, h.eng.Tick(now.Add(time.Second)))
	reviewDone(t, h, g.ID)
	if p := reviewGet(t, h, g.ID); len(p.Deliveries) != 1 {
		t.Fatal("stale idle deadline fired")
	}
	reviewOK(t, h.eng.Tick(now.Add(2*time.Second)))
	reviewDone(t, h, g.ID)
	if p := reviewGet(t, h, g.ID); len(p.Deliveries) != 2 || p.History[2].TriggerID == "" {
		t.Fatal("new idle deadline did not fire")
	}
}

func TestIndependentReviewRecentRecall(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return "ok" }}
	h := newHarness(t, p)
	defer h.eng.Close()
	g := h.newSession(t, "dev")
	policy := session.DefaultPolicy()
	policy.Recent = 1
	reviewOK(t, h.eng.SetPolicy(g.ID, policy))
	reviewOK(t, h.eng.Participation(g.ID, g.Agents["reviewer"].ID, "offline"))
	reviewOK(t, h.eng.Start(g.ID, "reviewer", "included as background"))
	reviewOK(t, h.eng.Start(g.ID, "main", "other"))
	reviewDone(t, h, g.ID)
	if !strings.Contains(p.prompts()[0], "included as background") {
		t.Fatal("fixture did not include background")
	}
	got := reviewGet(t, h, g.ID)
	if h.eng.Withdraw(g.ID, got.History[0].ID) == nil {
		t.Errorf("removed #1 despite its inclusion in a submitted prompt: %q", p.prompts()[0])
	}
}

type artifactProvider struct{ *fakeProvider }

func (a artifactProvider) Execute(ctx context.Context, t protocol.ExecutionRequest, s protocol.Stream) (*protocol.Result, error) {
	r, err := a.fakeProvider.Execute(ctx, t, s)
	if err == nil && t.Prompt == "draw" {
		r.Artifacts = []string{strings.Repeat("a", 32)}
	}
	return r, err
}

func TestIndependentReviewArtifactDelegation(t *testing.T) {
	var recipient string
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string {
		if q == "draw" {
			return "@[" + recipient + "] check the image"
		}
		return "ok"
	}}
	h := newHarness(t, p)
	defer h.eng.Close()
	h.runners[p.name] = artifactProvider{p}
	g := h.newSession(t, "dev")
	recipient = g.Agents["reviewer"].ID
	reviewOK(t, h.eng.Start(g.ID, "main", "draw"))
	reviewDone(t, h, g.ID)
	got := reviewGet(t, h, g.ID)
	if len(got.Executions) != 2 {
		t.Fatal("expected delegation")
	}
	if len(p.tasks[1].Artifacts) != 1 || p.tasks[1].Artifacts[0] != strings.Repeat("a", 32) {
		t.Errorf("published outputs=%d, received artifacts=%d, task=%q", len(got.Executions[0].Outputs), len(p.tasks[1].Artifacts), p.tasks[1].Prompt)
	}
}

func TestIndependentReviewLateMember(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	h := newHarness(t, &fakeProvider{name: "dev", respond: func(q, _ string) string {
		if q == "start" {
			close(started)
			<-release
			return "@late please verify"
		}
		return "ok"
	}})
	defer h.eng.Close()
	g := h.newSession(t, "dev")
	reviewOK(t, h.eng.Start(g.ID, "main", "start"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first turn not running")
	}
	err := h.eng.SaveAgent(g.ID, "late", ai.Binding{Provider: "dev", Cwd: "."}, true)
	close(release)
	reviewOK(t, err)
	reviewDone(t, h, g.ID)
	got := reviewGet(t, h, g.ID)
	if len(got.Deliveries) > 1 {
		t.Errorf("output routed to member absent at submission: deliveries=%d, late recipient=%t", len(got.Deliveries), got.Deliveries[1].MemberID == got.Agents["late"].ID)
	}
}

func TestIndependentReviewApprovalSelection(t *testing.T) {
	t.Run("direct", func(t *testing.T) { reviewSelection(t, false) })
	t.Run("approval", func(t *testing.T) { reviewSelection(t, true) })
}
func reviewSelection(t *testing.T, approval bool) {
	p := &fakeProvider{name: "dev", respond: func(q, m string) string {
		if strings.HasSuffix(q, "go") {
			return "@reviewer check"
		}
		if strings.HasSuffix(q, "@reviewer check") {
			return `@use {"model":"m2","task":"selected"}`
		}
		return "ok"
	}}
	h := newHarness(t, p)
	defer h.eng.Close()
	c := teamCatalog()
	c.Agents["pay"] = collaboration.Agent{Optional: collaboration.Options{Models: []string{"m2"}}}
	reviewOK(t, h.eng.SaveCatalog(c))
	g := h.newSession(t, p.name)
	reviewOK(t, h.eng.SaveAgent(g.ID, "reviewer", ai.Binding{Profile: "pay", Cwd: "."}, false))
	reviewOK(t, h.eng.Scheduler.UpdateSession(g.ID, session.Settings{Budget: 1, Owner: "main", Status: "active"}))
	policy := session.DefaultPolicy()
	if approval {
		policy.Limit = 1
	}
	reviewOK(t, h.eng.SetPolicy(g.ID, policy))
	reviewOK(t, h.eng.Start(g.ID, "main", "go"))
	reviewDone(t, h, g.ID)
	got := reviewGet(t, h, g.ID)
	if approval {
		if len(got.Approvals) != 1 {
			t.Fatalf("setup approvals=%d prompts=%q", len(got.Approvals), p.prompts())
		}
		reviewOK(t, h.eng.Decide(g.ID, got.Approvals[0].MessageID, true))
		reviewDone(t, h, g.ID)
	}
	if len(p.tasks) != 3 {
		t.Fatal(p.prompts())
	}
	if p.tasks[2].Model != "m2" {
		t.Errorf("approved selection m2 became model=%q task=%q", p.tasks[2].Model, p.tasks[2].Prompt)
	}
}

func TestInvalidRouteKeepsAnswerWithoutPartialEffects(t *testing.T) {
	for _, answer := range []string{"@unknown @reviewer check", "@reviewer @unknown check", "@reviewer check\n@spawn dev helper task\n@spawn admin invalid task", "@reviewer check\n@invite dev"} {
		t.Run(answer, func(t *testing.T) {
			h := newHarness(t, &fakeProvider{name: "dev", respond: func(msg, _ string) string {
				if msg == "start" {
					return answer
				}
				return "done"
			}})
			defer h.eng.Close()
			reviewOK(t, h.eng.SaveCatalog(teamCatalog()))
			g := h.newSession(t, "dev")
			reviewOK(t, h.eng.SetTeam(g.ID, 8, nil))
			reviewOK(t, h.eng.SaveAgent(g.ID, "main", ai.Binding{Cwd: ".", Profile: "lead"}, false))
			reviewOK(t, h.eng.Send(g.ID, "main", "start", true))
			reviewDone(t, h, g.ID)
			s := reviewGet(t, h, g.ID)
			if len(s.Deliveries) != 1 || len(s.Agents) != len(g.Agents) || s.AutoCount != 0 || len(s.History) != 2 || s.History[1].Text != answer || s.Executions[0].Error == "" {
				t.Fatalf("members=%d history=%d deliveries=%d auto=%d error=%q", len(s.Agents), len(s.History), len(s.Deliveries), s.AutoCount, s.Executions[0].Error)
			}
		})
	}
}

func TestContextSelectionAfterClear(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(q, _ string) string { return "ok" }}
	h := newHarness(t, p)
	defer h.eng.Close()
	g := h.newSession(t, "dev")
	policy := session.DefaultPolicy()
	policy.Recent = 4
	reviewOK(t, h.eng.SetPolicy(g.ID, policy))
	reviewOK(t, h.eng.Post(g.ID, "before-clear"))
	reviewOK(t, h.eng.Participation(g.ID, g.Agents["main"].ID, "clear"))
	s := reviewGet(t, h, g.ID)
	reviewOK(t, h.eng.SaveAgent(g.ID, "main", s.Agents["main"], false))
	reviewOK(t, h.eng.Post(g.ID, "after-clear"))
	reviewOK(t, h.eng.Send(g.ID, "main", "check", true))
	reviewDone(t, h, g.ID)
	if got := p.prompts()[0]; strings.Contains(got, "before-clear") || !strings.Contains(got, "after-clear") {
		t.Fatal(got)
	}
}

func TestBindingTracksInstructions(t *testing.T) {
	provider := &fakeProvider{name: "fake", respond: func(msg, _ string) string { return "ok" }}
	h := newHarness(t, provider)
	defer h.eng.Close()
	c := teamCatalog()
	reviewOK(t, h.eng.SaveCatalog(c))
	g := h.newSession(t, "fake")
	a := ai.Binding{Profile: "lead", Cwd: "."}
	reviewOK(t, h.eng.SaveAgent(g.ID, "main", a, false))
	ask := func(s string) protocol.ExecutionRequest {
		t.Helper()
		_, err := h.eng.Ask(t.Context(), g.ID, s, collaboration.AskOptions{})
		reviewOK(t, err)
		provider.mu.Lock()
		defer provider.mu.Unlock()
		return provider.tasks[len(provider.tasks)-1]
	}
	ask("first-task")
	if ask("second-task").ResumeID == "" {
		t.Fatal("unchanged instructions should resume")
	}
	c.Skills["go"] = "revised-skill"
	reviewOK(t, h.eng.SaveCatalog(c))
	if req := ask("third-task"); req.ResumeID != "" || !strings.Contains(req.SystemPrompt, "revised-skill") || !strings.Contains(req.Prompt, "first-task") || strings.Count(req.Prompt, "third-task") != 1 {
		t.Errorf("skill change: resume=%q input=%q", req.ResumeID, req.Prompt)
	}
	a.Prompt = "new-member-instructions"
	reviewOK(t, h.eng.SaveAgent(g.ID, "main", a, false))
	if req := ask("fourth-task"); req.ResumeID != "" || !strings.Contains(req.SystemPrompt, a.Prompt) || !strings.Contains(req.Prompt, "third-task") {
		t.Errorf("prompt change: resume=%q input=%q", req.ResumeID, req.Prompt)
	}
	if ask("fifth-task").ResumeID == "" {
		t.Fatal("new binding not reused")
	}
	c.Knowledge = knowledge.Index{"returns": {Description: "initial-policy", Source: "manual", Scope: "support"}}
	reviewOK(t, h.eng.SaveCatalog(c))
	if req := ask("returns"); req.ResumeID == "" || !strings.Contains(req.Prompt, "initial-policy") {
		t.Fatal(req.Prompt)
	}
	c.Knowledge["other"] = knowledge.Entry{Description: "unrelated", Source: "manual", Scope: "billing"}
	reviewOK(t, h.eng.SaveCatalog(c))
	if ask("unrelated-change").ResumeID == "" {
		t.Fatal("unrelated edit invalidated binding")
	}
	entry := c.Knowledge["returns"]
	entry.Description = "current-policy"
	c.Knowledge["returns"] = entry
	reviewOK(t, h.eng.SaveCatalog(c))
	if req := ask("returns"); req.ResumeID != "" || !strings.Contains(req.Prompt, "current-policy") || strings.Contains(req.Prompt, "initial-policy") {
		t.Errorf("stale knowledge: %s %s", req.ResumeID, req.Prompt)
	}
}
