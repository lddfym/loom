package server

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/policies/coordination/owner"
	"loom/internal/server/policies/interaction/hybrid"
)

type probeContext struct{}

func (probeContext) ID() string { return "first/test" }
func (probeContext) Select(_, history []ai.Candidate, _ int) []string {
	if len(history) < 1 {
		return nil
	}
	return []string{"invalid", history[0].ID, history[0].ID}
}

type probeInteraction struct {
	armed         atomic.Bool
	gate, release chan struct{}
}

func (p *probeInteraction) ID() string {
	if p.gate != nil && p.armed.CompareAndSwap(true, false) {
		close(p.gate)
		<-p.release
	}
	return "independent/test"
}
func (*probeInteraction) SendTool() *ai.SendTool {
	return &ai.SendTool{Description: "Publish via send_message", NewArguments: func() ai.SendArguments { return &alternateArgs{} }}
}
func (*probeInteraction) Render(d ai.PromptData) []protocol.Block {
	var text []string
	for _, m := range append(d.Recent, d.Messages...) {
		text = append(text, m.Text)
	}
	return []protocol.Block{{Type: "text", Text: strings.Join(text, "|")}}
}
func (p *probeInteraction) Build(i ai.PromptInput) (ai.Prompt, error) {
	p.armed.Store(true)
	return ai.Prompt{System: "probe", Input: i.Input}, nil
}
func (*probeInteraction) Decode(s string, _ bool) ai.Final {
	if s == "STOP" || s == "" {
		return ai.Final{}
	}
	if group, ok := strings.CutPrefix(s, "REPORT "); ok {
		draft := member.Literal("report")
		draft.Group = group
		draft.Recipients = []member.Address{{Name: "b"}}
		return ai.Final{Draft: draft}
	}
	if s == "SEND b check" {
		draft := member.Literal("check")
		draft.Recipients = []member.Address{{Name: "b"}}
		return ai.Final{Draft: draft}
	}
	return ai.Final{Draft: member.Literal(s)}
}

func TestReviewIndependentPolicy(t *testing.T) {
	for _, out := range []string{"STOP", "", "SEND b check"} {
		t.Run("terminal_"+out, func(t *testing.T) {
			ctx, e, g, r := toolFixture(t, hybrid.Policy{}, collaboration.WithContextSelection(probeContext{}), collaboration.WithInteraction(&probeInteraction{}))
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			v := session.DefaultPolicy()
			v.Recent = 1
			v.Selection = "first/test"
			v.Interaction = "independent/test"
			must(e.SetPolicy(g.ID, v))
			must(e.Post(g.ID, "first"))
			must(e.Post(g.ID, "second"))
			must(e.Send(g.ID, "a", "question", true))
			select {
			case q := <-r.ready:
				if q.Prompt != "first|question" || q.SystemPrompt != "probe" {
					t.Fatal(q.Prompt, q.SystemPrompt)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			r.finish <- out
			for e.Active(g.ID) {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(time.Millisecond):
				}
			}
			state, err := e.GetSession(g.ID)
			must(err)
			x := state.Executions[0]
			t.Logf("state=%q error=%q reply=%t", x.State, x.Error, x.ReplyID != "")
			if x.Error != "" {
				t.Error("policy chose silence but engine recorded an error")
			}
			if out == "SEND b check" {
				m := state.Message(x.ReplyID)
				if m == nil || state.Delivery(x.ReplyID, g.Agents["b"].ID) == nil {
					t.Fatal("missing delivery")
				}
				var text string
				for _, b := range m.Content {
					text += b.Text
				}
				t.Logf("published text=%q block source=%q", m.Text, text)
				if text != m.Text || m.Text != "check" {
					t.Error("text and ordered blocks diverged")
				}
			} else if x.ReplyID != "" {
				t.Error("unexpected publication")
			}
		})
	}
}

func TestReviewMetadataLock(t *testing.T) {
	p := &probeInteraction{gate: make(chan struct{}), release: make(chan struct{})}
	ctx, e, g, r := toolFixture(t, p)
	defer close(p.release)
	if err := e.Send(g.ID, "a", "question", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-r.ready:
		return // metadata was already frozen at registration
	case <-p.gate:
	}
	done := make(chan error, 1)
	go func() { done <- e.Post(g.ID, "unrelated") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Error("policy ID blocked publication")
	}
}

func TestReviewConcurrentEditors(t *testing.T) {
	_, e, g, _ := toolFixture(t, hybrid.Policy{})
	left, right := g.Policy, g.Policy
	left.Limit = 7
	right.Recent = 3
	if err := e.SetPolicy(g.ID, left); err != nil {
		t.Fatal(err)
	}
	if err := e.SetPolicy(g.ID, right); err != session.ErrConflict {
		t.Fatalf("expected conflict, got %v", err)
	}
	v, err := e.GetSession(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Policy.Limit != 7 {
		t.Errorf("stale write accepted, limit changed back to %d", v.Policy.Limit)
	}
}

// An explicit tool delivery consumes the last slot. An unaddressed answer
// proposed by the old coordination policy must then wait for approval,
// even though the operator disabled that policy during execution.
func TestCoordinationUsesFrozenVersionAndBudget(t *testing.T) {
	ctx, e, g, r := toolFixture(t, hybrid.Policy{}, collaboration.WithCoordination(owner.Policy{}))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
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
	settings := g.Settings
	settings.Owner = "b"
	must(e.UpdateSession(g.ID, settings))
	v := g.Policy
	v.Limit = 1
	v.Coordination = "owner/v1"
	must(e.SetPolicy(g.ID, v))
	must(e.Send(g.ID, "a", "first", true))
	var task protocol.ExecutionRequest
	select {
	case task = <-r.ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	current, err := e.GetSession(g.ID)
	must(err)
	v = current.Policy
	v.Coordination = ""
	must(e.SetPolicy(g.ID, v))
	b := g.Agents["b"].ID
	_, err = e.BindSender(task.MemberGrant).Send(ctx, ai.Send{Operation: "op", Text: "explicit", Recipients: []string{b}})
	must(err)
	r.finish <- "report"
	wait()
	state, err := e.GetSession(g.ID)
	must(err)
	if len(state.Approvals) != 1 || state.AutoCount != 1 || state.Approvals[0].State != "waiting" {
		t.Fatal(state.Approvals, state.AutoCount)
	}
	mid := state.Approvals[0].MessageID
	if state.Message(mid).Text != "report" || state.Delivery(mid, b) != nil {
		t.Fatal("wrong pending publication")
	}
	must(e.Decide(g.ID, mid, true))
	wait()
	must(e.Decide(g.ID, mid, true))
	state, err = e.GetSession(g.ID)
	must(err)
	if state.Delivery(mid, b) == nil || state.AutoCount != 1 {
		t.Fatal("approved report was not delivered once")
	}
	must(e.Send(g.ID, "a", "next", true))
	select {
	case <-r.ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.finish <- "ordinary"
	wait()
	state, err = e.GetSession(g.ID)
	must(err)
	if state.AutoCount != 0 || state.History[len(state.History)-1].Text != "ordinary" {
		t.Fatal("disabled policy still routed")
	}
}

func TestReviewMixedReportStaysLocal(t *testing.T) {
	ctx, e, parent, r := toolFixture(t, hybrid.Policy{}, collaboration.WithInteraction(&probeInteraction{}))
	child, err := e.NewChild(parent.ID, session.Settings{Owner: "a"}, "", ".", "")
	if err != nil {
		t.Fatal(err)
	}
	v := session.DefaultPolicy()
	v.Interaction = "independent/test"
	if err = e.SetPolicy(child.ID, v); err != nil {
		t.Fatal(err)
	}
	if err = e.Send(child.ID, "a", "question", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.finish <- "REPORT " + parent.ID
	for e.Active(child.ID) {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	child, err = e.GetSession(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	parent, err = e.GetSession(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parent.History) != 0 || len(child.History) != 2 || child.History[1].Text != "report" || len(child.Deliveries) != 1 || !strings.Contains(child.Executions[0].Error, "内部收件人") {
		t.Fatalf("project posts=%d, local posts=%d, local deliveries=%d, error=%q", len(parent.History), len(child.History), len(child.Deliveries), child.Executions[0].Error)
	}
}
