package worker

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

type options struct {
	home, server, name, dir string
	discover, list          bool
	names                   []string
}

func parse(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("loom-runtime", flag.ContinueOnError)
	fs.StringVar(&o.home, "home", home(), "directory containing providers.json")
	fs.StringVar(&o.server, "server", "", "server's runtime API URL")
	fs.StringVar(&o.name, "name", "", "runtime identity authorized by the server")
	fs.StringVar(&o.dir, "root", ".", "allowed filesystem root for Agent directories")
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
	return o, nil
}

func home() string {
	if dir := os.Getenv("LOOM_HOME"); dir != "" {
		return dir
	}
	return ".loom"
}
