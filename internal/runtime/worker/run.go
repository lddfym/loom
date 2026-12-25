package worker

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"loom/internal/runtime/config"
	"loom/internal/runtime/harness"
	"loom/internal/runtime/harness/claude"
	"loom/internal/runtime/harness/codex"
)

func Main(args []string) int {
	o, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil {
		err = run(o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom-runtime:", err)
		return 1
	}
	return 0
}

// Resolve configuration names, not adapter types or executable paths.
// The same restricted map drives both the report and all later dispatches.
func selectLocals(cfg *config.Harnesses, o options) (map[string]harness.Local, string, error) {
	names := o.names
	explicit := len(names) > 0
	if !explicit {
		if !o.discover && !o.list {
			return nil, "", errors.New("missing Harness selection")
		}
		names = cfg.ProviderNames()
	}
	locals := make(map[string]harness.Local)
	primary := ""
	for _, name := range names {
		spec, ok := cfg.Providers[name]
		if !ok {
			return nil, "", fmt.Errorf("unknown Harness %q", name)
		}
		idle := 10 * time.Minute
		if spec.IdleTimeout != "" {
			var err error
			idle, err = time.ParseDuration(spec.IdleTimeout)
			if err != nil || idle <= 0 {
				return nil, "", fmt.Errorf("%s: invalid idle_timeout", name)
			}
		}
		if spec.QueueLimit < 0 || spec.QueueLimit > 65536 {
			return nil, "", fmt.Errorf("%s: invalid queue_limit", name)
		}
		if spec.MaxConcurrency < 0 {
			return nil, "", fmt.Errorf("%s: invalid max_concurrency", name)
		}
		if !o.list {
			harness.DiscoverModels(&spec)
		}
		adapter, err := localAdapter(spec)
		if err != nil {
			if explicit {
				return nil, "", fmt.Errorf("cannot register %q: %w", name, err)
			}
			continue
		}
		locals[name] = harness.Local{
			Adapter: adapter, Tools: harness.ToolNames(spec), Permission: spec.PermissionMode,
			MaxConcurrency: max(1, spec.MaxConcurrency), IdleTimeout: idle, QueueLimit: spec.QueueLimit,
			Profiles: spec.Profiles, DefaultModel: spec.DefaultModel,
		}
		if primary == "" || (!explicit && name == cfg.DefaultProvider) {
			primary = name
		}
	}
	if len(locals) == 0 && !o.list {
		return nil, "", errors.New("no available local Harnesses, check providers.json and PATH")
	}
	return locals, primary, nil
}

func localAdapter(spec harness.Spec) (harness.Runner, error) {
	switch spec.Type {
	case "claude":
		return claude.New(spec)
	case "codex":
		return codex.New(spec)
	default:
		return nil, fmt.Errorf("unsupported local Harness type %q", spec.Type)
	}
}

func run(o options) error {
	os.Unsetenv("LOOM_UPLOAD_GRANT")
	os.Unsetenv("LOOM_STORAGE_TOKEN")
	token := os.Getenv("LOOM_RUNTIME_TOKEN")
	os.Unsetenv("LOOM_RUNTIME_TOKEN")
	os.Unsetenv("LOOM_RUNTIME_TOKENS")
	cfg, err := config.LoadHarnesses(o.home)
	if err != nil {
		return err
	}
	locals, primary, err := selectLocals(cfg, o)
	if err != nil {
		return err
	}
	if o.list {
		for _, h := range inventory(locals, primary) {
			fmt.Println(h.Name)
		}
		return nil
	}
	cwd, err := filepath.Abs(o.dir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return fmt.Errorf("invalid workspace %q", o.dir)
	}
	c, err := New(o.server, o.name, token, cwd, primary, locals)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for _, h := range c.report {
		fmt.Fprintf(os.Stderr, "Loom runtime %s · Harness %s (primary=%t)\n", o.name, h.Name, h.Primary)
	}
	return c.Run(ctx)
}
