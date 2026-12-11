package codex

import (
	"reflect"
	"testing"

	"loom/internal/domain"
	"loom/internal/provider"
)

func TestBuildArgs(t *testing.T) {
	c := &Conversation{
		spec: domain.ProviderSpec{
			Args:      []string{"--config", "x"},
			ExtraArgs: []string{"--extra"},
		},
		open: provider.OpenOptions{Cwd: "/work", PermissionMode: "read-only"},
	}
	got := c.buildArgs("m1", "thread-1", "fix it")
	want := []string{
		"--config", "x",
		"exec", "--json", "--skip-git-repo-check",
		"-C", "/work",
		"--model", "m1",
		"--sandbox", "read-only",
		"--extra",
		"resume", "thread-1",
		"fix it",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %v\nwant    %v", got, want)
	}

	dash := c.buildArgs("", "", "-not-a-flag")
	if dash[len(dash)-2] != "--" || dash[len(dash)-1] != "-not-a-flag" {
		t.Fatalf("dash prompt not guarded: %v", dash)
	}
}

func TestCapabilitiesAreHonest(t *testing.T) {
	p := &Provider{name: "codex"}
	caps := p.Capabilities()
	if caps.Steer || caps.LiveModelSwitch || caps.SoftInterrupt {
		t.Fatalf("codex advertises capabilities it lacks: %+v", caps)
	}
	if !caps.NativeResume {
		t.Fatalf("codex should advertise resume: %+v", caps)
	}
}
