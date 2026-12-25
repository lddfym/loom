package worker

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"loom/internal/api/execution"
	"loom/internal/runtime/config"
	"loom/internal/runtime/harness"
)

func TestSelectionRequired(t *testing.T) {
	for _, args := range [][]string{nil, {"--harness", "a,"}, {"--harness", " "}, {"--discover", "--harness", "a"}, {"--discover", "--parallel", "0"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if err := run(options{home: t.TempDir(), list: true}); err != nil {
		t.Fatal(err)
	}
}

func TestSelectLocalHarnesses(t *testing.T) {
	exe, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Harnesses{DefaultProvider: "private", Providers: map[string]harness.Spec{
		"build":   {Name: "build", Type: "codex", Command: exe},
		"review":  {Name: "review", Type: "codex", Command: exe},
		"private": {Name: "private", Type: "claude", Command: exe},
		"absent":  {Name: "absent", Type: "claude", Command: t.TempDir() + "/missing"},
		"remote":  {Name: "remote", Type: "unsupported", Command: exe},
	}}
	o, err := parse([]string{"--harness", "review, build", "--harness", "review"})
	if err != nil || !slices.Equal(o.names, []string{"review", "build"}) {
		t.Fatal(o, err)
	}
	locals, primary, err := selectLocals(cfg, o)
	if err != nil || primary != "review" || len(locals) != 2 {
		t.Fatal(locals, primary, err)
	}
	report := inventory(locals, primary)
	if report[0].Name != "build" || report[0].Primary || report[1].Name != "review" || !report[1].Primary {
		t.Fatal(report)
	}
	for _, name := range []string{"typo", "absent", "remote"} {
		if partial, _, err := selectLocals(cfg, options{names: []string{"build", name}}); err == nil || partial != nil {
			t.Errorf("partial registration for %s", name)
		}
	}
	all, primary, err := selectLocals(cfg, options{discover: true})
	if err != nil || len(all) != 3 || primary != "private" || all["build"].Adapter == nil || all["review"].Adapter == nil {
		t.Fatal(all, primary, err)
	}
}

func TestUnregisteredHarnessCannotRun(t *testing.T) {
	e, c, f := pair(t)
	ctx := runClient(t, e, c)
	_, err := e.Execute(ctx, protocol.ExecutionRequest{Cwd: ".", ID: "denied", Harness: "private", Prompt: "denied"}, protocol.Stream{})
	if err == nil || !strings.Contains(err.Error(), "unavailable") || len(f.opened) != 0 {
		t.Fatal(err)
	}
	m := e.Machine()
	if !m.Online || len(m.Harnesses) != 1 || m.Harnesses[0].Name != "local" {
		t.Fatal(m)
	}
}

func TestRegistrationSnapshot(t *testing.T) {
	locals := map[string]harness.Local{"build": {Adapter: &fake{}}}
	c, err := New("https://example.org", "dev", "secret", t.TempDir(), "build", locals)
	if err != nil {
		t.Fatal(err)
	}
	locals["private"] = locals["build"]
	if _, ok := c.locals["private"]; ok {
		t.Fatal("registration changed after startup")
	}
}
