package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerIgnoresLocalHarnesses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOOM_CODEX_BIN", "local-only")
	for _, raw := range []string{"{", "{}", "", `{"providers":{}}`} {
		if err := os.WriteFile(filepath.Join(dir, "providers.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadServer(dir, nil)
		if err != nil || cfg.DefaultProvider != "" {
			t.Fatal(cfg, err)
		}
	}
	cfg, err := LoadServer(dir, []string{"codex"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultProvider != "codex" {
		t.Fatal(cfg)
	}
}
