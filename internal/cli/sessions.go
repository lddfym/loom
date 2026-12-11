package cli

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"loom/internal/engine"
)

func cmdSessions(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("sessions", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
	limit := fs.Int("limit", 0, "show at most N sessions (0 = all)")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	rows, err := collectSessionRows(eng)
	if err != nil {
		return fail(err)
	}
	if *limit > 0 && len(rows) > *limit {
		rows = rows[:*limit]
	}
	if *asJSON {
		type row struct {
			ID           string    `json:"id"`
			Title        string    `json:"title"`
			Cwd          string    `json:"cwd"`
			DefaultAgent string    `json:"default_agent"`
			Workflow     string    `json:"workflow"`
			Provider     string    `json:"provider"`
			Model        string    `json:"model"`
			Messages     int       `json:"messages"`
			Last         string    `json:"last_message"`
			CreatedAt    time.Time `json:"created_at"`
			UpdatedAt    time.Time `json:"updated_at"`
		}
		out := make([]row, 0, len(rows))
		for _, r := range rows {
			out = append(out, row{
				ID: r.Session.ID, Title: r.Session.Title, Cwd: r.Session.Cwd,
				DefaultAgent: r.Session.DefaultAgent, Workflow: r.Session.Workflow,
				Provider: r.Provider, Model: r.Model, Messages: r.Messages,
				Last: r.Last, CreatedAt: r.Session.CreatedAt, UpdatedAt: r.Session.UpdatedAt,
			})
		}
		return jsonOut(out)
	}
	if len(rows) == 0 {
		fmt.Println("no sessions yet — run `loom ask \"...\"` or `loom chat`")
		return 0
	}
	printSessionTable(os.Stdout, rows)
	return 0
}

func cmdHistory(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
	limit := fs.Int("limit", 0, "show the last N messages")
	preview := fs.Int("preview", 0, "truncate each message to N characters (0 = full)")
	events := fs.Bool("events", false, "show audit events instead of messages")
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
	if *events {
		evs, err := eng.Store().ListEvents(sess.ID, *limit)
		if err != nil {
			return fail(err)
		}
		if *asJSON {
			return jsonOut(evs)
		}
		for _, e := range evs {
			fmt.Fprintf(os.Stdout, "%s %-16s %-10s %-10s %s\n",
				e.Ts.Local().Format("15:04:05"), e.Type, e.Agent, e.Provider, e.Detail)
			if e.Error != "" {
				fmt.Fprintf(os.Stdout, "  error: %s\n", e.Error)
			}
		}
		return 0
	}
	msgs, err := eng.Store().ListMessages(sess.ID, *limit)
	if err != nil {
		return fail(err)
	}
	if *asJSON {
		return jsonOut(msgs)
	}
	fmt.Fprintf(os.Stdout, "%s  %s  (%d messages)\n\n", shortID(sess.ID), oneLine(sess.Title, 60), len(msgs))
	printMessages(os.Stdout, msgs, *preview)
	return 0
}

func cmdShow(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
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
	st, err := eng.GetStatus(sess.ID)
	if err != nil {
		return fail(err)
	}
	msgs, _ := eng.Store().ListMessages(sess.ID, 0)
	evs, _ := eng.Store().ListEvents(sess.ID, 10)
	if *asJSON {
		return jsonOut(map[string]any{"session": sess, "status": st, "events": evs})
	}
	printStatus(os.Stdout, st, len(msgs))
	if len(evs) > 0 {
		fmt.Println("\nrecent events:")
		for _, e := range evs {
			fmt.Fprintf(os.Stdout, "  %s %-16s %s\n", e.Ts.Local().Format("15:04:05"), e.Type, oneLine(e.Detail, 80))
		}
	}
	return 0
}

func cmdRemove(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	force := fs.Bool("force", false, "delete without confirmation")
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
	if !*force {
		if !stdinIsTerminal() {
			return fail(fmt.Errorf("refusing to delete %s without --force on a non-interactive stdin", shortID(sess.ID)))
		}
		fmt.Fprintf(os.Stderr, "Delete session %s (%s) and its sandbox? [y/N] ", shortID(sess.ID), oneLine(sess.Title, 40))
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y") {
			fmt.Println("cancelled")
			return 0
		}
	}
	if err := eng.DeleteSession(sess.ID); err != nil {
		return fail(err)
	}
	fmt.Printf("deleted %s\n", sess.ID)
	return 0
}

func cmdRename(eng *engine.Engine, args []string) int {
	if len(args) < 2 {
		return fail(fmt.Errorf("usage: loom rename <session-id> <title>"))
	}
	if err := eng.RenameSession(args[0], strings.Join(args[1:], " ")); err != nil {
		return fail(err)
	}
	fmt.Println("renamed")
	return 0
}

func cmdAgents(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("agents", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	agents := eng.Agents()
	if *asJSON {
		return jsonOut(agents)
	}
	fmt.Printf("%-14s %-10s %-24s %s\n", "NAME", "PROVIDER", "MODEL", "DESCRIPTION")
	for _, a := range agents {
		fmt.Printf("%-14s %-10s %-24s %s\n", a.Name, a.Provider, a.Model, oneLine(a.Description, 60))
	}
	return 0
}

func cmdProviders(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("providers", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	infos := eng.Providers()
	if *asJSON {
		return jsonOut(infos)
	}
	fmt.Printf("%-10s %-8s %-10s %-28s %s\n", "NAME", "TYPE", "STATUS", "MODELS", "CAPABILITIES")
	for _, p := range infos {
		status := "ok"
		if !p.Available {
			status = "missing"
		}
		caps := ""
		if p.Available {
			var c []string
			if p.Capabilities.Streaming {
				c = append(c, "stream")
			}
			if p.Capabilities.SoftInterrupt {
				c = append(c, "interrupt")
			}
			if p.Capabilities.Steer {
				c = append(c, "steer")
			}
			if p.Capabilities.LiveModelSwitch {
				c = append(c, "model-live")
			}
			if p.Capabilities.NativeResume {
				c = append(c, "resume")
			}
			caps = strings.Join(c, ",")
		}
		fmt.Printf("%-10s %-8s %-10s %-28s %s\n", p.Name, p.Type, status, oneLine(strings.Join(p.Models, ","), 28), caps)
		if p.Error != "" {
			fmt.Printf("  %s\n", oneLine(p.Error, 120))
		}
	}
	return 0
}

func cmdModels(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	provider := fs.String("p", "", "provider name (default: configured default)")
	fs.StringVar(provider, "provider", "", "provider name")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	name := *provider
	if name == "" {
		name = eng.DefaultProvider()
	}
	infos := eng.Providers()
	for _, p := range infos {
		if p.Name != name {
			continue
		}
		if !p.Available {
			return fail(fmt.Errorf("provider %q unavailable: %s", p.Name, p.Error))
		}
		for _, m := range p.Models {
			mark := " "
			if m == p.DefaultModel {
				mark = "*"
			}
			fmt.Printf("%s %s\n", mark, m)
		}
		if len(p.Models) == 0 {
			fmt.Println("(provider exposes no model list; pass -m explicitly)")
		}
		return 0
	}
	return fail(fmt.Errorf("unknown provider %q", name))
}

func cmdWorkflows(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("workflows", flag.ContinueOnError)
	cwd := fs.String("cwd", ".", "project directory to resolve project workflows")
	asJSON := fs.Bool("json", false, "machine-readable output")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos
	wfs, issues := eng.WorkflowList(*cwd)
	if *asJSON {
		return jsonOut(map[string]any{"workflows": wfs, "issues": issues})
	}
	fmt.Printf("%-20s %-10s %-8s %s\n", "NAME", "SOURCE", "VERSION", "DESCRIPTION")
	for _, w := range wfs {
		fmt.Printf("%-20s %-10s %-8s %s\n", w.Name, w.Source, w.Version, oneLine(w.Description, 60))
	}
	for _, e := range issues {
		fmt.Fprintf(os.Stderr, "warning: %v\n", e)
	}
	return 0
}

func cmdInit(eng *engine.Engine, args []string) int {
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	created, err := eng.InitWorkspace(dir)
	if err != nil {
		return fail(err)
	}
	fmt.Printf("workspace ready: %s\n", dir)
	for _, p := range created {
		fmt.Printf("  + %s\n", p)
	}
	if len(created) == 0 {
		fmt.Println("  (already initialized)")
	}
	return 0
}

func cmdStatus(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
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
	st, err := eng.GetStatus(sess.ID)
	if err != nil {
		return fail(err)
	}
	msgs, _ := eng.Store().ListMessages(sess.ID, 0)
	if *asJSON {
		return jsonOut(st)
	}
	printStatus(os.Stdout, st, len(msgs))
	return 0
}

func jsonOut(v any) int {
	if err := writeJSON(os.Stdout, v); err != nil {
		return fail(err)
	}
	return 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "loom:", err)
	return 1
}
