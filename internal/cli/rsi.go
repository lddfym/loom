package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"loom/internal/engine"
	"loom/internal/provider"
	"loom/internal/rsi"
)

func cmdRSI(eng *engine.Engine, args []string) int {
	if len(args) == 0 {
		rsiUsage()
		return 2
	}
	switch args[0] {
	case "status":
		return rsiStatus(eng, args[1:])
	case "review":
		return rsiReview(eng, args[1:])
	case "evolve":
		return rsiEvolve(eng, args[1:])
	case "distill":
		return rsiDistill(eng, args[1:])
	case "help", "-h", "--help":
		rsiUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "loom rsi: unknown subcommand %q\n\n", args[0])
		rsiUsage()
		return 2
	}
}

func rsiUsage() {
	fmt.Fprint(os.Stderr, `loom rsi — recursive self-improvement, human-gated

USAGE:
  loom rsi status  [--repo DIR] [--json]
  loom rsi review  [--repo DIR] [-a AGENT] [-p PROVIDER] [-m MODEL] [--session ID]
  loom rsi evolve  [--repo DIR] --apply [--branch NAME] [-a AGENT] ...
  loom rsi distill <session-id|last> [--name NAME] [--out PATH] [--force] [--repo DIR]

NOTES:
  review   read-only phase (permission mode "plan"); writes
           docs/rsi/proposals/<timestamp>-architecture.md
  evolve   creates branch rsi/<timestamp>, implements the proposal, runs
           go build/test, appends docs/rsi/EVOLUTION.md. Never commits or merges.
           Requires a clean git tree; pass --apply to confirm the write phase.
  distill  turns a session transcript into a candidate workflow at
           <repo>/.loom/workflows/<name>.md or <home>/workflows/<name>.md.
           Existing files are never overwritten unless --force.
`)
}

type rsiFlags struct {
	repo     string
	agent    string
	provider string
	model    string
	session  string
	timeout  int
}

func addRSIFlags(fs *flag.FlagSet, f *rsiFlags) {
	fs.StringVar(&f.repo, "repo", ".", "Loom repository to improve")
	fs.StringVar(&f.agent, "a", "", "agent name")
	fs.StringVar(&f.agent, "agent", "", "agent name")
	fs.StringVar(&f.provider, "p", "", "provider name")
	fs.StringVar(&f.provider, "provider", "", "provider name")
	fs.StringVar(&f.model, "m", "", "model name")
	fs.StringVar(&f.model, "model", "", "model name")
	fs.StringVar(&f.session, "session", "", "reuse an existing RSI session")
	fs.IntVar(&f.timeout, "timeout", 0, "run timeout in seconds (0 = configured default)")
}

func (f rsiFlags) options() rsi.Options {
	return rsi.Options{
		Repo: f.repo, Agent: f.agent, Provider: f.provider, Model: f.model,
		Session: f.session,
		OnText: func(t string) {
			fmt.Print(t)
		},
		OnTool: func(ev provider.ToolEvent) {
			if ev.Done || !stderrIsTerminal() {
				return
			}
			fmt.Fprintf(os.Stderr, "\n· %s %s\n", ev.Name, oneLine(ev.Detail, 140))
		},
		OnTurnStart: func(agent, kind string, depth int) {
			label := agent
			if kind == "delegate" {
				label += " (delegated)"
			}
			fmt.Printf("\n[%s]\n", label)
		},
	}
}

func rsiContext(timeout int) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if timeout > 0 {
		tctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		return tctx, func() {
			cancel()
			stop()
		}
	}
	return ctx, stop
}

func rsiStatus(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("rsi status", flag.ContinueOnError)
	var f rsiFlags
	addRSIFlags(fs, &f)
	asJSON := fs.Bool("json", false, "machine-readable output")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	ctx, cancel := rsiContext(f.timeout)
	defer cancel()
	st, err := rsi.New(eng).Status(ctx, f.repo)
	if err != nil {
		return fail(err)
	}
	if *asJSON {
		return jsonOut(st)
	}
	tree := "clean"
	if st.Dirty {
		tree = "dirty"
	}
	fmt.Printf("repo        %s\n", st.Repo)
	fmt.Printf("branch      %s\n", st.Branch)
	fmt.Printf("tree        %s\n", tree)
	fmt.Printf("proposals   %d\n", len(st.Proposals))
	for _, p := range st.Proposals {
		fmt.Printf("  - %s\n", p)
	}
	fmt.Printf("drafts      %d\n", len(st.Drafts))
	for _, p := range st.Drafts {
		fmt.Printf("  - %s\n", p)
	}
	fmt.Printf("evolutions  %d", st.Evolution)
	if st.LastEvolution != "" {
		fmt.Printf(" (last: %s)", st.LastEvolution)
	}
	fmt.Println()
	return 0
}

func rsiReview(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("rsi review", flag.ContinueOnError)
	var f rsiFlags
	addRSIFlags(fs, &f)
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	ctx, cancel := rsiContext(f.timeout)
	defer cancel()
	res, err := rsi.New(eng).Review(ctx, f.options())
	if err != nil {
		return fail(err)
	}
	printRSITail(res)
	fmt.Fprintf(os.Stderr, "\nproposal → %s\nsession  → %s\n", res.Path, shortID(res.SessionID))
	return 0
}

func rsiEvolve(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("rsi evolve", flag.ContinueOnError)
	var f rsiFlags
	addRSIFlags(fs, &f)
	apply := fs.Bool("apply", false, "confirm the write phase (creates a branch, edits code)")
	branch := fs.String("branch", "", "branch name (default rsi/<timestamp>)")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	opts := f.options()
	opts.Apply = *apply
	opts.Branch = *branch
	ctx, cancel := rsiContext(f.timeout)
	defer cancel()
	res, err := rsi.New(eng).Evolve(ctx, opts)
	if res != nil {
		printRSITail(res)
		fmt.Fprintf(os.Stderr, "\nbranch  → %s\nsession → %s\nbuild   → %v\ntests   → %v\n",
			res.Branch, shortID(res.SessionID), res.BuildOK, res.TestOK)
		if !res.BuildOK || !res.TestOK {
			fmt.Fprintln(os.Stderr, "verification failed; branch kept for inspection")
		} else {
			fmt.Fprintln(os.Stderr, "not committed, not merged — review the diff, then commit/merge yourself")
		}
	}
	if err != nil {
		return fail(err)
	}
	return 0
}

func rsiDistill(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("rsi distill", flag.ContinueOnError)
	var f rsiFlags
	addRSIFlags(fs, &f)
	name := fs.String("name", "", "workflow name (default: from the model's frontmatter)")
	out := fs.String("out", "", "explicit output path")
	force := fs.Bool("force", false, "overwrite an existing workflow file")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	arg := "last"
	if len(pos) > 0 {
		arg = pos[0]
	}
	sess, err := resolveSessionArg(eng, arg)
	if err != nil {
		return fail(err)
	}
	opts := f.options()
	opts.Name = *name
	opts.Out = *out
	opts.Force = *force
	ctx, cancel := rsiContext(f.timeout)
	defer cancel()
	res, err := rsi.New(eng).Distill(ctx, sess.ID, opts)
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(os.Stderr, "\nworkflow → %s\nsession  → %s\n", res.Path, shortID(res.SessionID))
	fmt.Fprintln(os.Stderr, "not active — review it, then start a session with -w <name>")
	return 0
}

func printRSITail(res *rsi.Result) {
	if res == nil {
		return
	}
	if res.TestTail != "" && (!res.BuildOK || !res.TestOK) {
		fmt.Fprintln(os.Stderr, "\n"+lastLinesText(res.TestTail, 20))
	}
}

func lastLinesText(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
