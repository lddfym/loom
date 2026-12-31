package collaboration_test

import (
	"context"
	"strings"
	"testing"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/interaction/standard"
)

// Hold the transport before queued, and again after started. Neither a
// delayed acknowledgement nor a long-running process should distort demand.
type delayed struct {
	*fakeProvider
	sent      chan protocol.ExecutionRequest
	callbacks chan protocol.Stream
}

func (d *delayed) Machine() resource.Machine {
	return resource.Machine{Online: true, Generation: 7, Harnesses: []resource.Harness{
		{Name: "review", Primary: true, QueueLimit: 4}, {Name: "build", QueueLimit: 1}, {Name: "invalid"},
	}}
}
func (d *delayed) Execute(ctx context.Context, t protocol.ExecutionRequest, st protocol.Stream) (*protocol.Result, error) {
	d.sent <- t
	d.callbacks <- st
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestInFlightAndRefillAcrossSessions(t *testing.T) {
	p := &fakeProvider{name: "dev"}
	h := newHarness(t, p)
	sc := h.eng
	defer sc.Close()
	d := &delayed{p, make(chan protocol.ExecutionRequest, 16), make(chan protocol.Stream, 16)}
	h.runners[p.name] = d
	var ids []string
	for i := 0; i < 7; i++ {
		id := h.newSession(t, p.name).ID
		ids = append(ids, id)
		if err := sc.Start(id, "main", "work"); err != nil {
			t.Fatal(err)
		}
		// Publication returns before asynchronous planning. Once admitted,
		// the first four submissions must be durable even without a Runtime ACK.
		if i < 4 {
			waitFor(t, func() bool { return len(d.callbacks) == i+1 })
		}
		xs := records(t, h, id)
		if i < 4 && (len(xs) != 1 || xs[0].State != "submitted") || i >= 4 && len(xs) != 0 {
			t.Fatal(i, xs)
		}
	}
	waitFor(t, func() bool { return len(d.callbacks) == 4 })
	for i := 0; i < 4; i++ {
		if req := <-d.sent; req.Generation != 7 || req.Harness != "review" {
			t.Fatal(req)
		}
	}
	first, second, third, fourth := <-d.callbacks, <-d.callbacks, <-d.callbacks, <-d.callbacks
	first.OnState("queued", false)
	fourth.OnState("queued", false)
	if x := records(t, h, ids[4]); len(x) != 0 {
		t.Fatal(x)
	}
	if err := third.OnStarted(); err != nil {
		t.Fatal(err)
	}
	if err := third.OnStarted(); err != nil {
		t.Fatal(err)
	}
	third.OnState("queued", false)
	waitFor(t, func() bool { return len(d.sent) > 0 })
	if x := <-d.sent; x.ID != records(t, h, ids[4])[0].ID {
		t.Fatal(x)
	}
	if x := records(t, h, ids[5]); len(x) != 0 {
		t.Fatal(x)
	}
	if err := h.eng.SwitchProvider(ids[6], "main", p.name, "build", "", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(d.sent) > 0 })
	if x := <-d.sent; x.Harness != "build" {
		t.Fatal(x)
	}
	if err := second.OnStarted(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(d.sent) > 0 })
	if x := <-d.sent; x.ID != records(t, h, ids[5])[0].ID {
		t.Fatal(x)
	}
}

func TestPendingDirectoryAndThreshold(t *testing.T) {
	p := &fakeProvider{name: "dev"}
	h := newHarness(t, p)
	sc := h.eng
	defer sc.Close()
	d := &delayed{p, make(chan protocol.ExecutionRequest, 2), make(chan protocol.Stream, 2)}
	h.runners[p.name] = d
	s, err := h.eng.NewSession(context.Background(), collaboration.NewSessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = sc.Start(s.ID, "main", "test"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sc.Snapshot(s.ID).Agents["main"].Error, "目录") {
		t.Fatal("missing directory was accepted")
	}
	if err = h.eng.SaveAgent(s.ID, "main", ai.Binding{Provider: p.name, Cwd: ".", Harness: "invalid"}, false); err != nil {
		t.Fatal(err)
	}
	if x := records(t, h, s.ID); len(x) != 0 {
		t.Fatal(x)
	}
	if err = h.eng.SwitchProvider(s.ID, "main", p.name, "build", "", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(d.sent) > 0 })
	if req := <-d.sent; req.Cwd != "." || req.Harness != "build" {
		t.Fatal(req)
	}
}

func TestDirectedContextAfterRestartAndSwitch(t *testing.T) {
	a := &fakeProvider{name: "dev", respond: func(q, _ string) string {
		if strings.HasSuffix(q, "private-B") {
			return "handoff\n@main pass-only-this"
		}
		return "ack"
	}}
	b := &fakeProvider{name: "other", respond: func(q, _ string) string { return "done" }}
	h := newHarness(t, a, b)
	s := h.newSession(t, a.name)
	ctx := context.Background()
	if _, err := h.eng.Ask(ctx, s.ID, "@reviewer private-B", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	h.eng.Scheduler.Close()
	h.eng = collaboration.New(ctx, h.cfg, h.store, h.runners, knowledge.NewWorkflows(""), recent.Policy{}, standard.Policy{})
	defer h.eng.Scheduler.Close()
	if err := h.eng.Scheduler.Restore(); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.SwitchProvider(s.ID, "main", b.name, "", "", ""); err != nil {
		t.Fatal(err)
	}
	confirmDir(t, h, s.ID, "main")
	if _, err := h.eng.Ask(ctx, s.ID, "continue", collaboration.AskOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{a.prompts()[1], b.prompts()[0]} {
		if strings.Contains(q, "private-B") || !strings.Contains(q, "handoff") || !strings.Contains(q, "pass-only-this") {
			t.Fatal(q)
		}
	}
}
