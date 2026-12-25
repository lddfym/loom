package scheduler

import (
	"strings"
	"testing"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
)

type stub struct{ harness.Conversation }

func (*stub) NativeID() string { return "native" }
func TestAffinityAndBypass(t *testing.T) {
	now := time.Now()
	target := protocol.ExecutionRequest{ResumeID: "native", Cwd: "app", SystemPrompt: "role", Tools: []string{"doc.read"}}
	hot := harness.Bind(&stub{}, target)
	cold := &execution{task: protocol.ExecutionRequest{}, queued: now.Add(-3 * time.Second)}
	recent := &execution{task: target, queued: now.Add(-time.Second)}
	p := NewPool("dev", "", harness.Local{}, func(Event) {})
	p.queue = []*execution{cold, recent}
	p.idle = []*harness.Resource{hot}
	p.startup = 8 * time.Second
	if i, k := p.next(now); i != 1 || k != 0 || cold.bypassed != 1 {
		t.Fatal(i, k, cold)
	}
	cold.bypassed = 4
	if i, _ := p.next(now); i != 0 {
		t.Fatal("a hot task bypassed an older, compensated task")
	}
	p.startup = time.Hour
	cold.bypassed = 0
	cold.queued = now.Add(-40 * time.Second)
	if i, _ := p.next(now); i != 0 {
		t.Fatal("outlier dominated the queue")
	}
	for _, change := range []func(*protocol.ExecutionRequest){
		func(t *protocol.ExecutionRequest) { t.ResumeID = "other" }, func(t *protocol.ExecutionRequest) { t.Tools = nil }, func(t *protocol.ExecutionRequest) { t.Cwd = "other" },
		func(t *protocol.ExecutionRequest) { t.SystemPrompt = "new" }, func(t *protocol.ExecutionRequest) { t.ResumeID = "" }, func(t *protocol.ExecutionRequest) { t.Effort = "high" },
	} {
		v := target
		change(&v)
		if hot.Matches(v) {
			t.Fatal("unsafe reuse", v)
		}
	}
	p.finish(harness.Completion{Startup: time.Second})
	if p.startup != time.Hour+(time.Second-time.Hour)/5 {
		t.Fatal(p.startup)
	}
}

func TestBoundedQueueAndCancel(t *testing.T) {
	var last Event
	p := NewPool("dev", "", harness.Local{}, func(f Event) { last = f })
	for i := 0; i <= 1024; i++ {
		if i == p.local.Limit()+1 && len(p.queue) != i {
			t.Fatal("soft limit rejected in-flight work")
		}
		id := string(rune('A' + i))
		p.handle(Event{Kind: "execute", ID: id, Request: &protocol.ExecutionRequest{ID: id}})
	}
	if len(p.queue) != 1024 || !strings.Contains(last.Error, "full") {
		t.Fatal(last)
	}
	p.handle(Event{Kind: "interrupt", ID: "A"})
	if len(p.queue) != 1024-1 || last.ID != "A" || last.Kind != "finished" {
		t.Fatal(last)
	}
	p.configure(resource.Settings{Limits: map[string]int{"dev": 3, "other": 9}, IdleTimeout: "5m"})
	if p.limit != 3 || p.timeout != 5*time.Minute {
		t.Fatal(p.limit, p.timeout)
	}
}

func TestDuplicateSteerAndInterrupt(t *testing.T) {
	cancelled := false
	x := &execution{cancel: func() { cancelled = true }, steer: make(chan protocol.Supplement, 4), inserts: map[string]bool{}}
	p := Pool{active: map[string]*execution{"one": x}}
	for _, id := range []string{"a", "b", "a"} {
		p.handle(Event{Kind: "steer", ID: "one", InputID: id, Text: "same text"})
	}
	if cancelled || len(x.steer) != 2 {
		t.Fatal(cancelled, len(x.steer))
	}
	p.handle(Event{Kind: "interrupt", ID: "one"})
	if !cancelled {
		t.Fatal("stop ignored")
	}
}
