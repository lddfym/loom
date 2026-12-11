// Package cli is Loom's terminal surface: subcommands plus an interactive
// REPL. It contains no orchestration logic; everything goes through engine.
package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"loom/internal/config"
	"loom/internal/engine"
	"loom/internal/provider"
	"loom/internal/provider/claude"
	"loom/internal/provider/codex"
	"loom/internal/store"
	"loom/internal/workflow"
)

// Version is the user-visible version.
const Version = "0.1.0"

// Main dispatches a command and returns the process exit code.
func Main(args []string) int {
	home, rest, err := takeHome(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom:", err)
		return 2
	}

	cmd := ""
	if len(rest) > 0 {
		cmd = rest[0]
		rest = rest[1:]
	}
	switch cmd {
	case "help", "-h", "--help":
		usage()
		return 0
	case "version", "-v", "--version":
		fmt.Printf("loom %s\n", Version)
		return 0
	case "":
		if !stdinIsTerminal() {
			usage()
			return 2
		}
		cmd = "chat"
	}

	if home == "" {
		home = config.HomeFromEnv()
	}
	if err := config.EnsureDefaults(home); err != nil {
		fmt.Fprintln(os.Stderr, "loom: write config:", err)
		return 1
	}
	cfg, err := config.Load(home)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom: load config:", err)
		return 1
	}
	st, err := store.New(cfg.Home)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom: init store:", err)
		return 1
	}
	reg := provider.NewRegistry()
	reg.Register("claude", claude.New)
	reg.Register("codex", codex.New)
	providers, _ := reg.Build(cfg.Providers) // unavailable providers are reported on demand
	wf := workflow.New(cfg.Paths.Workflows)
	eng := engine.New(cfg, st, providers, wf)
	defer eng.Close()

	switch cmd {
	case "chat":
		return cmdChat(eng, rest)
	case "ask":
		return cmdAsk(eng, rest)
	case "sessions", "ls":
		return cmdSessions(eng, rest)
	case "history":
		return cmdHistory(eng, rest)
	case "show":
		return cmdShow(eng, rest)
	case "rm", "delete":
		return cmdRemove(eng, rest)
	case "rename":
		return cmdRename(eng, rest)
	case "agents":
		return cmdAgents(eng, rest)
	case "providers":
		return cmdProviders(eng, rest)
	case "models":
		return cmdModels(eng, rest)
	case "workflows":
		return cmdWorkflows(eng, rest)
	case "init":
		return cmdInit(eng, rest)
	case "status":
		return cmdStatus(eng, rest)
	case "rsi":
		return cmdRSI(eng, rest)
	default:
		fmt.Fprintf(os.Stderr, "loom: unknown command %q\n\n", cmd)
		usage()
		return 2
	}
}

// takeHome extracts --home/-H before the subcommand. It accepts both
// "--home DIR" and "--home=DIR".
func takeHome(args []string) (string, []string, error) {
	var home string
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--home" || a == "-H":
			if i+1 >= len(args) {
				return "", nil, errors.New("--home needs a directory")
			}
			home = args[i+1]
			i++
		case strings.HasPrefix(a, "--home="):
			home = strings.TrimPrefix(a, "--home=")
		default:
			out = append(out, a)
		}
	}
	return home, out, nil
}

func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func usage() {
	fmt.Fprint(os.Stderr, `loom `+Version+` — one conversation, many engines

USAGE:
  loom [--home DIR] <command> [flags]

COMMANDS:
  chat        interactive REPL (default on a terminal)
  ask         run one turn and print the reply
  sessions    list sessions (alias: ls)
  history     print a session transcript
  show        session metadata, threads and recent events
  rm          delete a session and its sandbox (alias: delete)
  rename      change a session title
  agents      list configured agents
  providers   list CLI providers, availability and capabilities
  models      list models of a provider
  workflows   list workflows visible from a directory
  init        scaffold WORKSPACE.md / .loom/journal.jsonl / notes/ ...
  status      live process and native-thread state
  rsi         architecture/task-workflow RSI (review, evolve, distill, status)
  version     print version
  help        this text

COMMON FLAGS (chat / ask):
  -s, --session <id>    resume a session
      --new             force a new session
  -a, --agent <name>    agent that speaks
  -p, --provider <name> provider for this turn/session
  -m, --model <name>    model for this turn/session
  -w, --workflow <name> workflow for this turn/session
      --cwd <dir>       working directory for a new session
      --timeout <sec>   per-turn timeout, 0 = none

REPL:
  /help /new /sessions /resume /history /agent /model /provider
  /workflow /status /cancel /steer /delete /title /export /init /quit
  @agent text   one turn by that agent
  Ctrl-C        interrupt the running turn; twice when idle exits

DATA:
  LOOM_HOME (default ./.loom) holds config.json, providers.json,
  agents.json, sessions/<id>/{meta.json,messages.jsonl,events.jsonl}.
  Workflow Markdown: <cwd>/.loom/workflows > <home>/workflows > built-in.
`)
}
