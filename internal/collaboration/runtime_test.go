package collaboration_test

import (
	"context"
	"strings"
	"testing"

	"loom/internal/collaboration"
	"loom/internal/runtime"
)

type testRuntime struct {
	*fakeProvider
	machine runtime.Machine
}

func (r *testRuntime) Machine() runtime.Machine { return r.machine }

func TestRuntimePrimaryChanged(t *testing.T) {
	p := &fakeProvider{name: "dev", respond: func(string, string) string { return "done" }}
	h := newHarness(t, p)

	r := &testRuntime{p, runtime.Machine{Online: true, Harnesses: []runtime.Harness{{Name: "review", Primary: true}}}}
	h.runners[p.name] = r
	s := h.newSession(t, p.name)
	ask := func(text string) error {
		_, err := h.eng.Ask(context.Background(), s.ID, text, collaboration.AskOptions{})
		return err
	}
	if err := ask("first"); err != nil {
		t.Fatal(err)
	}
	r.machine.Harnesses[0].Name = "build"
	if err := ask("second"); err != nil {
		t.Fatal(err)
	}
	if len(p.tasks) != 2 || p.tasks[0].Harness != "review" || p.tasks[1].Harness != "build" || p.tasks[1].ResumeID != "" || !strings.Contains(p.tasks[1].Prompt, "first") {
		t.Fatal(p.tasks)
	}
	if err := h.eng.SaveAgent(s.ID, "main", collaboration.AgentState{Provider: p.name, Harness: "review"}, false); err != nil {
		t.Fatal(err)
	}
	if err := ask("unregistered"); err == nil || !strings.Contains(err.Error(), "review") {
		t.Fatal(err)
	}
	r.machine.Online = false
	if err := ask("third"); err == nil || len(p.tasks) != 2 {
		t.Fatal("dispatched while offline")
	}
}
