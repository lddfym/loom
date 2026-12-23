package worker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProviderDefaults(t *testing.T) {
	for _, key := range []string{"LOOM_PROVIDER", "LOOM_MODEL", "LOOM_AGENT", "LOOM_WORKFLOW", "LOOM_CLAUDE_BIN", "LOOM_CODEX_BIN"} {
		t.Setenv(key, "")
	}
	home := t.TempDir()
	cfg, err := LoadHarnesses(home)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["claude"].DefaultModel != "" {
		t.Fatal("expected CLI model selection")
	}
	for name, want := range map[string]string{"claude": "", "ducc": "", "codex": "workspace-write"} {
		spec, ok := cfg.Providers[name]
		if !ok || spec.PermissionMode != want {
			t.Errorf("%s found=%v mode=%q, want %q", name, ok, spec.PermissionMode, want)
		}
	}
}

func TestInvalidLocalConfigCannotFallBackToDiscovery(t *testing.T) {
	dir := t.TempDir()
	for _, raw := range []string{"{", "{}", "", `{"providers":{}}`, `{"providers":{"codex":{"ssh_host":"box","command":"codex"}}}`} {
		if err := os.WriteFile(filepath.Join(dir, "providers.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadHarnesses(dir); err == nil {
			t.Fatal(raw)
		}
	}
}
