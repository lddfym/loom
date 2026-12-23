package worker

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"loom/internal/config"
)

type options struct {
	home, server, name, dir string
	parallel                int
	discover, list          bool
	names                   []string
}

func parse(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("loom-runtime", flag.ContinueOnError)
	fs.StringVar(&o.home, "home", config.HomeFromEnv(), "directory containing providers.json")
	fs.StringVar(&o.server, "server", "", "server's runtime API URL")
	fs.StringVar(&o.name, "name", "", "runtime identity authorized by the server")
	fs.StringVar(&o.dir, "cwd", ".", "root directory for local workspaces")
	fs.IntVar(&o.parallel, "parallel", 2, "maximum concurrent turns")
	fs.BoolVar(&o.list, "list", false, "list available local Harness names and exit without connecting")
	fs.BoolVar(&o.discover, "discover", false, "register all available local Harnesses configured at startup")
	seen := make(map[string]bool)
	fs.Func("harness", "register by configuration name (comma-separated or repeated, first is primary)", func(value string) error {
		for _, raw := range strings.Split(value, ",") {
			name := strings.TrimSpace(raw)
			if name == "" {
				return errors.New("empty Harness name")
			}
			if !seen[name] {
				o.names = append(o.names, name)
				seen[name] = true
			}
		}
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() != 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if o.discover && len(o.names) > 0 {
		return o, errors.New("choose either --harness or --discover")
	}
	if !o.list && !o.discover && len(o.names) == 0 {
		return o, errors.New("no Harness selected: use --list to inspect, --harness NAME to select, or --discover to register all available local Harnesses")
	}
	if o.parallel < 1 {
		return o, errors.New("--parallel must be positive")
	}
	return o, nil
}
