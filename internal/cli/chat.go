package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"

	"loom/internal/domain"
	"loom/internal/engine"
	"loom/internal/provider"
)

// cmdChat is the interactive REPL. A turn runs in its own goroutine while the
// main goroutine keeps reading input, so a line typed mid-turn becomes a steer.
func cmdChat(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("chat", flag.ContinueOnError)
	var (
		sessionID    string
		agent        string
		providerName string
		model        string
		wf           string
		cwd          string
		title        string
		resumeLast   bool
	)
	fs.StringVar(&sessionID, "s", "", "resume a session by id (or unique prefix)")
	fs.StringVar(&sessionID, "session", "", "resume a session by id (or unique prefix)")
	fs.BoolVar(&resumeLast, "last", false, "resume the most recently updated session")
	fs.StringVar(&agent, "a", "", "initial agent")
	fs.StringVar(&agent, "agent", "", "initial agent")
	fs.StringVar(&providerName, "p", "", "initial provider")
	fs.StringVar(&providerName, "provider", "", "initial provider")
	fs.StringVar(&model, "m", "", "initial model")
	fs.StringVar(&model, "model", "", "initial model")
	fs.StringVar(&wf, "w", "", "initial workflow")
	fs.StringVar(&wf, "workflow", "", "initial workflow")
	fs.StringVar(&cwd, "cwd", "", "working directory for a new session")
	fs.StringVar(&title, "title", "", "title for a new session")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos

	ctx := context.Background()
	var sess *domain.Session
	if sessionID != "" {
		sess, err = resolveSessionArg(eng, sessionID)
	} else if resumeLast {
		sess, err = resolveSessionArg(eng, "last")
	} else {
		sess, err = eng.NewSession(ctx, engine.NewSessionOptions{
			Agent: agent, Provider: providerName, Model: model,
			Cwd: cwd, Workflow: wf, Title: title,
		})
	}
	if err != nil {
		return fail(err)
	}

	c := &chatREPL{
		eng:      eng,
		sess:     sess,
		agent:    sess.DefaultAgent,
		lines:    make(chan string, 8),
		sig:      make(chan os.Signal, 4),
		turnDone: make(chan turnOutcome, 2),
		sup:      make(chan string, 32),
	}
	if c.agent == "" {
		c.agent = eng.DefaultAgent()
	}
	signal.Notify(c.sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(c.sig)

	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
	}()

	c.printWelcome()
	return c.loop()
}

type turnOutcome struct {
	res      *engine.TurnResult
	err      error
	streamed bool
	lastNL   bool
}

type chatREPL struct {
	eng   *engine.Engine
	sess  *domain.Session
	agent string

	busy     bool
	eof      bool
	lines    chan string
	sig      chan os.Signal
	turnDone chan turnOutcome
	sup      chan string

	idleInterrupts int
}

func (c *chatREPL) printWelcome() {
	fmt.Printf("loom %s · session %s\n", Version, shortID(c.sess.ID))
	c.printSessionLine()
	fmt.Println("Type /help for commands. Lines typed during a turn are sent as steer; /cancel stops it.")
	fmt.Println()
}

func (c *chatREPL) printSessionLine() {
	state := c.sess.Agents[c.agent]
	engineName := state.Provider
	if engineName == "" {
		engineName = c.eng.DefaultProvider()
	}
	if state.Model != "" {
		engineName += "/" + state.Model
	}
	fmt.Printf("agent %s · %s · workflow %s\ncwd   %s\n", c.agent, engineName, c.sess.Workflow, c.sess.Cwd)
}

func (c *chatREPL) prompt() string {
	if c.agent == "" {
		return "loom> "
	}
	return c.agent + "> "
}

func (c *chatREPL) loop() int {
	promptShown := false
	for {
		if !c.busy && !promptShown {
			fmt.Print(c.prompt())
			promptShown = true
		}
		select {
		case line, ok := <-c.lines:
			promptShown = false
			if !ok {
				if c.busy {
					// stdin closed mid-turn: let the answer finish, then leave.
					fmt.Println("\n(stdin closed — finishing the running turn…)")
					c.eof = true
					c.lines = nil
					continue
				}
				fmt.Println()
				return 0
			}
			c.idleInterrupts = 0
			if quit := c.handleLine(line); quit {
				return 0
			}
		case <-c.sig:
			promptShown = false
			if c.busy {
				c.idleInterrupts = 0
				fmt.Print("\n^C cancelling…\n")
				c.eng.Cancel(c.sess.ID)
				continue
			}
			c.idleInterrupts++
			if c.idleInterrupts >= 2 {
				fmt.Println()
				return 0
			}
			fmt.Print("\n^C — press Ctrl-C again to exit\n")
		case out := <-c.turnDone:
			promptShown = false
			c.finishTurn(out)
			if c.eof && !c.busy {
				return 0
			}
		}
	}
}

// handleLine dispatches one input line. It returns true to leave the REPL.
func (c *chatREPL) handleLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	if strings.HasPrefix(line, "/") {
		if c.busy && !busySafeCommand(line) {
			fmt.Println("a turn is running — /cancel it first, or type text to steer")
			return false
		}
		return c.command(line)
	}
	if c.busy {
		c.enqueueSteer(line)
		return false
	}
	agent, text := c.parseAddress(line)
	if text == "" {
		return false
	}
	c.startTurn(agent, text)
	return false
}

func busySafeCommand(line string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(line, "/"), " ")
	switch name {
	case "cancel", "status", "steer", "help", "quit", "exit":
		return true
	}
	return false
}

// parseAddress implements "@agent text". Without it, the active agent speaks.
func (c *chatREPL) parseAddress(line string) (string, string) {
	if !strings.HasPrefix(line, "@") {
		return c.agent, line
	}
	rest := line[1:]
	name, text, _ := strings.Cut(rest, " ")
	name = strings.TrimSpace(name)
	if name == "" {
		return c.agent, strings.TrimSpace(text)
	}
	agent, err := c.eng.ResolveAgent(name)
	if err != nil {
		fmt.Printf("loom: %v\n", err)
		return c.agent, ""
	}
	c.setAgent(agent.Name)
	return agent.Name, strings.TrimSpace(text)
}

func (c *chatREPL) setAgent(name string) {
	if err := c.eng.SetDefaultAgent(c.sess.ID, name); err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	c.agent = name
	if c.sess != nil {
		c.sess.DefaultAgent = name
	}
}

func (c *chatREPL) startTurn(agentName, prompt string) {
	if c.sess == nil {
		fmt.Println("loom: no active session")
		return
	}
	c.busy = true
	sessionID := c.sess.ID
	go func() {
		var streamed, lastNL atomic.Bool
		onText := func(t string) {
			if t == "" {
				return
			}
			streamed.Store(true)
			lastNL.Store(strings.HasSuffix(t, "\n"))
			fmt.Print(t)
		}
		onTool := func(ev provider.ToolEvent) {
			if ev.Done || !stderrIsTerminal() {
				return
			}
			fmt.Fprintf(os.Stderr, "\n· %s %s\n", ev.Name, oneLine(ev.Detail, 140))
		}
		onTurnStart := func(name, kind string, depth int) {
			label := name
			if kind == "delegate" {
				label += " (delegated)"
			} else if kind == "steer" {
				label += " (steer)"
			}
			fmt.Printf("\n[%s]\n", label)
		}
		onSteer := func(text, hook string) {
			fmt.Printf("\n↳ steer delivered (%s)\n", hook)
		}
		res, err := c.eng.Ask(context.Background(), sessionID, prompt, engine.AskOptions{
			Agent:  agentName,
			OnText: onText, OnTool: onTool, OnTurnStart: onTurnStart,
			Supplement: c.sup, OnSupplementDelivered: onSteer,
		})
		c.turnDone <- turnOutcome{
			res: res, err: err, streamed: streamed.Load(), lastNL: lastNL.Load(),
		}
	}()
}

func (c *chatREPL) finishTurn(out turnOutcome) {
	c.busy = false
	c.reload()
	switch {
	case out.res != nil && out.res.Interrupted:
		if !out.lastNL {
			fmt.Println()
		}
		drainChan(c.sup)
		fmt.Println("^C interrupted")
	case out.err != nil:
		if !out.lastNL && out.streamed {
			fmt.Println()
		}
		fmt.Printf("loom: %v\n", out.err)
	case out.res != nil && !out.streamed && out.res.Text != "":
		fmt.Print(out.res.Text)
		if !strings.HasSuffix(out.res.Text, "\n") {
			fmt.Println()
		}
	case out.res != nil && out.res.IsError:
		if !out.lastNL {
			fmt.Println()
		}
		fmt.Println("loom: the engine reported an error")
	default:
		if !out.lastNL && out.streamed {
			fmt.Println()
		}
	}
}

func (c *chatREPL) enqueueSteer(text string) {
	select {
	case c.sup <- text:
		fmt.Printf("\n↳ steer queued: %s\n", oneLine(text, 80))
	default:
		fmt.Println("\nloom: steer queue is full")
	}
}

func (c *chatREPL) reload() {
	if c.sess == nil {
		return
	}
	fresh, err := c.eng.GetSession(c.sess.ID)
	if err == nil {
		c.sess = fresh
	}
}

func (c *chatREPL) command(line string) bool {
	body := strings.TrimPrefix(line, "/")
	name, rest, _ := strings.Cut(body, " ")
	rest = strings.TrimSpace(rest)
	switch name {
	case "help", "h", "?":
		c.printHelp()
	case "quit", "exit", "q":
		if c.busy {
			c.eng.Cancel(c.sess.ID)
		}
		return true
	case "new":
		c.newSession(rest)
	case "sessions", "ls":
		c.listSessions()
	case "resume":
		c.resume(rest)
	case "history", "log":
		c.history(rest)
	case "agent":
		if rest == "" {
			fmt.Printf("active agent: %s\n", c.agent)
			break
		}
		if _, err := c.eng.ResolveAgent(rest); err != nil {
			fmt.Printf("loom: %v\n", err)
			break
		}
		c.setAgent(rest)
		c.reload()
		fmt.Printf("agent → %s\n", c.agent)
	case "agents":
		c.listAgents()
	case "model":
		c.model(rest)
	case "provider", "engine":
		c.provider(rest)
	case "workflow", "wf":
		c.workflow(rest)
	case "status":
		c.status()
	case "cancel", "stop":
		if c.eng.Cancel(c.sess.ID) {
			fmt.Println("cancelling…")
		} else {
			fmt.Println("no turn is running")
		}
	case "steer":
		if rest == "" {
			fmt.Println("usage: /steer <text>")
			break
		}
		c.enqueueSteer(rest)
	case "title", "rename":
		if rest == "" {
			fmt.Println("usage: /title <text>")
			break
		}
		if err := c.eng.RenameSession(c.sess.ID, rest); err != nil {
			fmt.Printf("loom: %v\n", err)
			break
		}
		c.reload()
		fmt.Printf("title → %s\n", c.sess.Title)
	case "export":
		path, err := exportMarkdown(c.eng, c.sess, rest)
		if err != nil {
			fmt.Printf("loom: %v\n", err)
			break
		}
		fmt.Printf("exported → %s\n", path)
	case "init":
		dir := rest
		if dir == "" {
			dir = c.sess.Cwd
		}
		created, err := c.eng.InitWorkspace(dir)
		if err != nil {
			fmt.Printf("loom: %v\n", err)
			break
		}
		fmt.Printf("workspace ready: %s\n", dir)
		for _, p := range created {
			fmt.Printf("  + %s\n", p)
		}
	case "delete", "rm":
		c.deleteSession()
	case "cwd":
		fmt.Println(c.sess.Cwd)
	default:
		fmt.Printf("unknown command /%s — try /help\n", name)
	}
	return false
}

func (c *chatREPL) printHelp() {
	fmt.Print(`commands:
  /new [title]          start a new session
  /sessions             list sessions
  /resume <id|last>     switch to a session
  /history [n]          show the last n messages
  /agent <name>         switch the active agent
  /agents               list agents
  /model [name]         show or switch the model
  /provider [name] [m]  show or switch the CLI provider
  /workflow [name]      show or switch the workflow
  /status               session, threads and live processes
  /cancel               interrupt the running turn
  /steer <text>         inject text into the running turn
  /title <text>         rename the session
  /export [path]        write the transcript as Markdown
  /init [dir]           scaffold WORKSPACE.md / notes / journal
  /delete               delete the current session
  /quit                 leave

input:
  text                  the active agent answers
  @agent text           that agent answers (and becomes active)
`)
}

func (c *chatREPL) newSession(title string) {
	if c.busy {
		fmt.Println("a turn is running")
		return
	}
	opts := engine.NewSessionOptions{Agent: c.agent, Title: title}
	if st, ok := c.sess.Agents[c.agent]; ok {
		opts.Provider = st.Provider
		opts.Model = st.Model
	}
	if c.sess.Workflow != "" && c.sess.Workflow != "default" {
		opts.Workflow = c.sess.Workflow
	}
	sess, err := c.eng.NewSession(context.Background(), opts)
	if err != nil && opts.Workflow != "" {
		opts.Workflow = ""
		sess, err = c.eng.NewSession(context.Background(), opts)
	}
	if err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	c.sess = sess
	c.agent = sess.DefaultAgent
	fmt.Printf("new session %s\n", shortID(sess.ID))
	c.printSessionLine()
}

func (c *chatREPL) listSessions() {
	rows, err := collectSessionRows(c.eng)
	if err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	if len(rows) == 0 {
		fmt.Println("no sessions")
		return
	}
	if len(rows) > 20 {
		rows = rows[:20]
	}
	printSessionTable(os.Stdout, rows)
}

func (c *chatREPL) resume(arg string) {
	if arg == "" {
		fmt.Println("usage: /resume <id|last>")
		return
	}
	sess, err := resolveSessionArg(c.eng, arg)
	if err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	c.sess = sess
	c.agent = sess.DefaultAgent
	if c.agent == "" {
		c.agent = c.eng.DefaultAgent()
	}
	fmt.Printf("resumed %s\n", shortID(sess.ID))
	c.printSessionLine()
}

func (c *chatREPL) history(arg string) {
	n := 20
	if arg != "" {
		if _, err := fmt.Sscanf(arg, "%d", &n); err != nil {
			fmt.Println("usage: /history [n]")
			return
		}
	}
	msgs, err := c.eng.Store().ListMessages(c.sess.ID, n)
	if err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	printMessages(os.Stdout, msgs, 400)
}

func (c *chatREPL) listAgents() {
	fmt.Printf("%-14s %-10s %-24s %s\n", "NAME", "PROVIDER", "MODEL", "DESCRIPTION")
	for _, a := range c.eng.Agents() {
		mark := " "
		if a.Name == c.agent {
			mark = "*"
		}
		providerName, model := a.Provider, a.Model
		if st, ok := c.sess.Agents[a.Name]; ok && st.Provider != "" {
			providerName, model = st.Provider, st.Model
		}
		fmt.Printf("%s%-13s %-10s %-24s %s\n", mark, a.Name, providerName, oneLine(model, 24), oneLine(a.Description, 50))
	}
}

func (c *chatREPL) model(arg string) {
	state := c.sess.Agents[c.agent]
	providerName := state.Provider
	if providerName == "" {
		providerName = c.eng.DefaultProvider()
	}
	if arg == "" {
		fmt.Printf("active model: %s (provider %s)\n", state.Model, providerName)
		for _, p := range c.eng.Providers() {
			if p.Name != providerName || !p.Available {
				continue
			}
			for _, m := range p.Models {
				mark := " "
				if m == state.Model {
					mark = "*"
				}
				fmt.Printf("%s %s\n", mark, m)
			}
		}
		return
	}
	if err := c.eng.SwitchModel(c.sess.ID, c.agent, arg); err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	c.reload()
	fmt.Printf("model → %s (context preserved)\n", arg)
}

func (c *chatREPL) provider(arg string) {
	name, model, _ := strings.Cut(arg, " ")
	name = strings.TrimSpace(name)
	model = strings.TrimSpace(model)
	if name == "" {
		fmt.Printf("%-10s %-10s %-28s %s\n", "NAME", "STATUS", "MODELS", "CAPABILITIES")
		for _, p := range c.eng.Providers() {
			status := "ok"
			if !p.Available {
				status = "missing"
			}
			caps := capabilityNames(p.Capabilities)
			fmt.Printf("%-10s %-10s %-28s %s\n", p.Name, status, oneLine(strings.Join(p.Models, ","), 28), caps)
		}
		return
	}
	if err := c.eng.SwitchProvider(c.sess.ID, c.agent, name, model); err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	c.reload()
	state := c.sess.Agents[c.agent]
	fmt.Printf("provider → %s/%s (native thread kept; context is replayed on switch-back)\n", state.Provider, state.Model)
}

func capabilityNames(c provider.Capabilities) string {
	var out []string
	if c.Streaming {
		out = append(out, "stream")
	}
	if c.SoftInterrupt {
		out = append(out, "interrupt")
	}
	if c.Steer {
		out = append(out, "steer")
	}
	if c.LiveModelSwitch {
		out = append(out, "model-live")
	}
	if c.NativeResume {
		out = append(out, "resume")
	}
	return strings.Join(out, ",")
}

func (c *chatREPL) workflow(arg string) {
	if arg == "" {
		wfs, issues := c.eng.WorkflowList(c.sess.Cwd)
		for _, w := range wfs {
			mark := " "
			if w.Name == c.sess.Workflow {
				mark = "*"
			}
			fmt.Printf("%s %-20s %-8s %s\n", mark, w.Name, w.Source, oneLine(w.Description, 60))
		}
		for _, e := range issues {
			fmt.Printf("warning: %v\n", e)
		}
		return
	}
	if err := c.eng.SetWorkflow(c.sess.ID, arg); err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	c.reload()
	fmt.Printf("workflow → %s\n", c.sess.Workflow)
}

func (c *chatREPL) status() {
	st, err := c.eng.GetStatus(c.sess.ID)
	if err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	msgs, _ := c.eng.Store().ListMessages(c.sess.ID, 0)
	printStatus(os.Stdout, st, len(msgs))
}

func (c *chatREPL) deleteSession() {
	if c.busy {
		fmt.Println("a turn is running")
		return
	}
	if !c.confirm(fmt.Sprintf("Delete session %s (%s)? [y/N] ", shortID(c.sess.ID), oneLine(c.sess.Title, 40))) {
		fmt.Println("cancelled")
		return
	}
	if err := c.eng.DeleteSession(c.sess.ID); err != nil {
		fmt.Printf("loom: %v\n", err)
		return
	}
	fmt.Printf("deleted %s\n", shortID(c.sess.ID))
	c.sess = nil
	sessions, err := c.eng.ListSessions()
	if err == nil && len(sessions) > 0 {
		c.sess = sessions[0]
		c.agent = sessions[0].DefaultAgent
		if c.agent == "" {
			c.agent = c.eng.DefaultAgent()
		}
		c.printSessionLine()
		return
	}
	c.newSession("")
	if c.sess == nil {
		fmt.Println("no session remains — /quit and start a new one")
	}
}

func (c *chatREPL) confirm(msg string) bool {
	fmt.Print(msg)
	line, ok := <-c.lines
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func drainChan(ch chan string) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}
