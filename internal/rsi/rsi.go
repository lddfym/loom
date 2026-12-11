// Package rsi implements Loom's recursive-self-improvement loops.
//
// Two loops, both human-gated:
//
//   - architecture RSI: a read-only review produces a proposal; a separate
//     write run implements it on a branch, runs the tests, and appends to
//     docs/rsi/EVOLUTION.md. Nothing is merged automatically.
//   - task-workflow RSI: a finished session is distilled into a candidate
//     workflow Markdown file, never activated without review.
//
// The runner contains no prompts about Loom's internals; those live in
// REQUIREMENTS.md, docs/rsi/CONSTITUTION.md and workflows/*.md so the model,
// not the binary, owns the method.
package rsi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"loom/internal/domain"
	"loom/internal/engine"
	"loom/internal/provider"
)

// Options configures one RSI run.
type Options struct {
	Repo  string
	Agent string
	// Provider/Model optionally override the agent binding for this run.
	Provider string
	Model    string

	// Apply is required for the write phase.
	Apply  bool
	Branch string

	Name  string // distill: target workflow name
	Out   string // distill: explicit output path
	Force bool   // distill: overwrite an existing file

	// Session reuses an existing RSI session instead of creating one.
	Session string

	OnText      func(string)
	OnTool      func(provider.ToolEvent)
	OnTurnStart func(agent, kind string, depth int)
	OnEvent     func(provider.Event)
}

// Runner drives RSI sessions through the normal engine, so every RSI run is
// inspectable with `loom history <session>` like any other conversation.
type Runner struct {
	eng *engine.Engine
}

// New returns a runner.
func New(eng *engine.Engine) *Runner { return &Runner{eng: eng} }

// Result summarizes a run.
type Result struct {
	SessionID string
	Branch    string
	Path      string
	Text      string
	BuildOK   bool
	TestOK    bool
	TestTail  string
}

const reviewPrompt = `You are performing an architecture review of Loom itself, in this repository.

Read docs/rsi/CONSTITUTION.md, REQUIREMENTS.md and docs/ARCHITECTURE.md first, then
follow the architecture-rsi workflow (workflows/architecture-rsi.md).

This is the READ-ONLY proposal phase: do not edit any file. Permissions are set to
plan. Judge from first principles — requirement fit, boundary soundness, simplicity,
readability, testability. Backward compatibility is explicitly out of scope.

Return ONE complete Markdown document as your final answer, using the sections the
workflow requires (diagnosis, target structure, deletion list, migration steps,
risk, out of scope). Every finding must cite path:line and the concrete cost.
Do not pad. If the architecture is already sound, say so and propose deletion-only
cleanups.`

func evolvePrompt(branch, proposal string) string {
	proposalLine := "No proposal file was found; perform a short read-only review first, then implement its single highest-value change."
	if proposal != "" {
		proposalLine = "Implement the highest-value change from " + proposal + ". If it is unsound, say why and stop."
	}
	return fmt.Sprintf(`You are in the WRITE phase of architecture RSI.

The git branch %q is already checked out. Do not switch branches and do not commit;
the human reviews and merges.

Read docs/rsi/CONSTITUTION.md and workflows/architecture-rsi.md, then:
1. %s
2. Work in small, independently verifiable steps.
3. After each step run `+"`GOTOOLCHAIN=local go build ./...`"+` and `+"`GOTOOLCHAIN=local go test ./...`"+`.
4. Update docs/ARCHITECTURE.md if module boundaries changed, and append one entry to
   docs/rsi/EVOLUTION.md (append-only; never rewrite earlier entries) with: date,
   branch, what changed, build/test result.
5. Stop and report honestly if tests fail. Keep the branch; do not claim success.

No new runtime dependencies. No behaviour change hidden inside a refactor.
Every claim must cite a file or command output.`, branch, proposalLine)
}

// Review runs the read-only phase and persists the returned proposal.
func (r *Runner) Review(ctx context.Context, opts Options) (*Result, error) {
	repo, err := r.repo(opts.Repo)
	if err != nil {
		return nil, err
	}
	sess, err := r.session(ctx, opts, repo, "architecture-rsi", "RSI review "+time.Now().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	text, err := r.ask(ctx, sess.ID, reviewPrompt, opts, "plan")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("review produced no text")
	}
	path, err := writeProposal(repo, text)
	if err != nil {
		return nil, err
	}
	return &Result{SessionID: sess.ID, Path: path, Text: text}, nil
}

// Evolve runs the write phase on a fresh branch and verifies the tree.
func (r *Runner) Evolve(ctx context.Context, opts Options) (*Result, error) {
	if !opts.Apply {
		return nil, errors.New("evolve is the write phase and changes code; pass --apply to run it")
	}
	repo, err := r.repo(opts.Repo)
	if err != nil {
		return nil, err
	}
	dirty, err := gitDirty(ctx, repo)
	if err != nil {
		return nil, err
	}
	if dirty {
		return nil, errors.New("working tree is dirty; commit or stash before an RSI write run")
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "rsi/" + time.Now().Format("20060102-150405")
	}
	if err := gitCreateBranch(ctx, repo, branch); err != nil {
		return nil, err
	}
	proposal := latestProposal(repo)

	sess, err := r.session(ctx, opts, repo, "architecture-rsi", "RSI evolve "+time.Now().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	text, err := r.ask(ctx, sess.ID, evolvePrompt(branch, proposal), opts, "")
	if err != nil {
		return nil, err
	}

	buildOK, buildTail := runCmd(ctx, repo, 5*time.Minute, "go", "build", "./...")
	testOK, testTail := runCmd(ctx, repo, 10*time.Minute, "go", "test", "./...")
	tail := strings.TrimSpace(buildTail + "\n" + testTail)
	if err := appendEvolution(repo, evolutionEntry{
		Time: time.Now(), Branch: branch, SessionID: sess.ID, Proposal: proposal,
		BuildOK: buildOK, TestOK: testOK, Tail: tail,
	}); err != nil {
		return nil, fmt.Errorf("implementation finished but writing EVOLUTION.md failed: %w", err)
	}
	res := &Result{
		SessionID: sess.ID, Branch: branch, Path: proposal, Text: text,
		BuildOK: buildOK, TestOK: testOK, TestTail: tail,
	}
	if !buildOK || !testOK {
		return res, fmt.Errorf("verification failed: build=%v test=%v\n%s", buildOK, testOK, lastLines(tail, 20))
	}
	return res, nil
}

const distillPrompt = `You are distilling a finished Loom session into a reusable workflow.

Read the session transcript below. Extract the METHOD, not the story: what the
agent had to discover, which order worked, which reads were wasted, and what
working-directory layout kept context small (append-only journals, task files,
handoff notes, etc.).

Return ONE complete Markdown workflow document and nothing else. It must start
with YAML frontmatter:

---
name: <kebab-case>
description: <one line>
when_to_use: <one line>
version: 1
---

Then: when to use it, ordered steps with the observable check for each step, the
working-directory layout it assumes, failure modes, and a definition of done.
Keep it under 120 lines. Do not mention the transcript or the tool that produced it.

SESSION TRANSCRIPT:
`

// Distill turns one session into a candidate workflow file.
func (r *Runner) Distill(ctx context.Context, sessionID string, opts Options) (*Result, error) {
	repo, err := r.repo(opts.Repo)
	if err != nil {
		return nil, err
	}
	msgs, err := r.eng.Store().ListMessages(sessionID, 0)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("session %s has no messages", sessionID)
	}
	sess, err := r.session(ctx, opts, repo, "task-rsi", "Workflow distillation "+time.Now().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	prompt := distillPrompt + renderTranscript(msgs, 24000)
	text, err := r.ask(ctx, sess.ID, prompt, opts, "plan")
	if err != nil {
		return nil, err
	}
	body, name := normalizeWorkflow(text, opts.Name, sessionID)
	path, err := writeWorkflow(repo, r.eng.Config().Home, body, name, opts.Out, opts.Force)
	if err != nil {
		return nil, err
	}
	return &Result{SessionID: sess.ID, Path: path, Text: text}, nil
}

func (r *Runner) session(ctx context.Context, opts Options, repo, workflow, title string) (*domain.Session, error) {
	if opts.Session != "" {
		return r.eng.GetSession(opts.Session)
	}
	return r.eng.NewSession(ctx, engine.NewSessionOptions{
		Agent: opts.Agent, Provider: opts.Provider, Model: opts.Model,
		Cwd: repo, Workflow: workflow, Title: title,
	})
}

func (r *Runner) ask(ctx context.Context, sessionID, prompt string, opts Options, permission string) (string, error) {
	res, err := r.eng.Ask(ctx, sessionID, prompt, engine.AskOptions{
		Agent: opts.Agent, Provider: opts.Provider, Model: opts.Model,
		PermissionMode: permission,
		OnText:         opts.OnText,
		OnTool:         opts.OnTool,
		OnTurnStart:    opts.OnTurnStart,
		OnEvent:        opts.OnEvent,
	})
	if err != nil {
		if res != nil && res.Text != "" {
			return res.Text, err
		}
		return "", err
	}
	return res.Text, nil
}

func (r *Runner) repo(dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(abs, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("%s does not look like the Loom repository: %w", abs, err)
	}
	if !strings.Contains(string(b), "module loom") {
		return "", fmt.Errorf("%s is not the Loom repository (go.mod has no `module loom`)", abs)
	}
	return abs, nil
}

// Status is the observable state of the RSI loops.
type Status struct {
	Repo          string   `json:"repo"`
	Branch        string   `json:"branch"`
	Dirty         bool     `json:"dirty"`
	Proposals     []string `json:"proposals"`
	Drafts        []string `json:"drafts"`
	Evolution     int      `json:"evolution_entries"`
	LastEvolution string   `json:"last_evolution,omitempty"`
}

// Status inspects the repository without running a model.
func (r *Runner) Status(ctx context.Context, repoArg string) (*Status, error) {
	repo, err := r.repo(repoArg)
	if err != nil {
		return nil, err
	}
	st := &Status{Repo: repo}
	if branch, err := gitOutput(ctx, repo, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		st.Branch = branch
	} else {
		st.Branch = "(no commits)"
	}
	st.Dirty, _ = gitDirty(ctx, repo)
	st.Proposals = listFiles(filepath.Join(repo, "docs", "rsi", "proposals"), ".md")
	st.Drafts = listFiles(filepath.Join(repo, ".loom", "workflows"), ".md")
	if b, err := os.ReadFile(filepath.Join(repo, "docs", "rsi", "EVOLUTION.md")); err == nil {
		st.Evolution, st.LastEvolution = evolutionStats(string(b))
	}
	return st, nil
}

type evolutionEntry struct {
	Time      time.Time
	Branch    string
	SessionID string
	Proposal  string
	BuildOK   bool
	TestOK    bool
	Tail      string
}

func writeProposal(repo, text string) (string, error) {
	dir := filepath.Join(repo, "docs", "rsi", "proposals")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := time.Now().Format("20060102-150405") + "-architecture.md"
	path := filepath.Join(dir, base)
	for i := 2; ; i++ {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("%s-%d.md", strings.TrimSuffix(base, ".md"), i))
	}
	body := text
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return path, os.WriteFile(path, []byte(body), 0o644)
}

func appendEvolution(repo string, e evolutionEntry) error {
	path := filepath.Join(repo, "docs", "rsi", "EVOLUTION.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	info, _ := f.Stat()
	if info != nil && info.Size() == 0 {
		if _, err := f.WriteString("# Evolution log\n\nAppend-only. One entry per RSI write run; the human reviews and merges the branch.\n"); err != nil {
			return err
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## %s — %s\n\n", e.Time.Format("2006-01-02 15:04"), e.Branch)
	fmt.Fprintf(&b, "- session: `%s`\n", e.SessionID)
	if e.Proposal != "" {
		fmt.Fprintf(&b, "- proposal: `%s`\n", relTo(repo, e.Proposal))
	}
	fmt.Fprintf(&b, "- build: %s\n- test: %s\n", okLabel(e.BuildOK), okLabel(e.TestOK))
	if !e.BuildOK || !e.TestOK {
		fmt.Fprintf(&b, "- failing output (tail):\n\n```\n%s\n```\n", lastLines(e.Tail, 20))
	}
	fmt.Fprintf(&b, "- status: awaiting human review (not committed, not merged)\n")
	_, err = f.WriteString(b.String())
	return err
}

func normalizeWorkflow(text, name, sessionID string) (string, string) {
	text = strings.TrimSpace(text)
	name = slugify(name)
	if name == "" {
		name = slugify(frontmatterValue(text, "name"))
	}
	if name == "" {
		name = "distilled-" + sessionID[:8]
	}
	if !strings.HasPrefix(text, "---") {
		desc := "Workflow distilled from session " + sessionID[:8]
		wtu := "When a task resembles the one in the source session"
		text = fmt.Sprintf("---\nname: %s\ndescription: %s\nwhen_to_use: %s\nversion: 1\n---\n\n%s\n",
			name, desc, wtu, text)
	} else {
		// The filename is the slug; the frontmatter name must match or
		// workflow.Parse will reject it (spaces/uppercase are invalid).
		text = setFrontmatterName(text, name)
	}
	return text + "\n", name
}

func setFrontmatterName(text, name string) string {
	rest := strings.TrimPrefix(text, "---\n")
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return text
	}
	header, tail := rest[:idx], rest[idx:]
	lines := strings.Split(header, "\n")
	replaced := false
	for i, line := range lines {
		k, _, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "name") {
			lines[i] = "name: " + name
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append([]string{"name: " + name}, lines...)
	}
	return "---\n" + strings.Join(lines, "\n") + tail
}

func writeWorkflow(repo, home, body, name, out string, force bool) (string, error) {
	path := out
	if path == "" {
		if _, err := os.Stat(filepath.Join(repo, ".loom")); err == nil {
			path = filepath.Join(repo, ".loom", "workflows", name+".md")
		} else {
			path = filepath.Join(home, "workflows", name+".md")
		}
	}
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err == nil && !force {
		base := strings.TrimSuffix(path, ".md")
		path = fmt.Sprintf("%s-%s.md", base, time.Now().Format("20060102-150405"))
	}
	return path, os.WriteFile(path, []byte(body), 0o644)
}

func renderTranscript(msgs []domain.Message, budget int) string {
	var lines []string
	remaining := budget
	for _, m := range msgs {
		who := m.Role
		if m.Agent != "" {
			who = m.Agent
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > 2000 {
			text = string(r[:2000]) + "…"
		}
		line := fmt.Sprintf("%s [%s]: %s", who, m.Kind, text)
		if len([]rune(line))+1 > remaining {
			break
		}
		remaining -= len([]rune(line)) + 1
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func evolutionStats(body string) (int, string) {
	count := 0
	last := ""
	inComment := false
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		if inComment {
			if strings.Contains(line, "-->") {
				inComment = false
			}
			continue
		}
		if i := strings.Index(line, "<!--"); i >= 0 {
			if !strings.Contains(line[i+4:], "-->") {
				inComment = true
			}
			continue
		}
		if strings.HasPrefix(line, "## ") {
			count++
			last = strings.TrimPrefix(line, "## ")
		}
	}
	return count, last
}

func listFiles(dir, ext string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
			continue
		}
		out = append(out, e.Name())
	}
	return out
}

func latestProposal(repo string) string {
	files := listFiles(filepath.Join(repo, "docs", "rsi", "proposals"), ".md")
	if len(files) == 0 {
		return ""
	}
	return filepath.Join(repo, "docs", "rsi", "proposals", files[len(files)-1])
}

func gitDirty(ctx context.Context, repo string) (bool, error) {
	out, err := gitOutput(ctx, repo, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func gitCreateBranch(ctx context.Context, repo, branch string) error {
	_, err := gitOutput(ctx, repo, "switch", "-c", branch)
	if err != nil {
		return fmt.Errorf("create branch %q: %w", branch, err)
	}
	return nil
}

func gitOutput(ctx context.Context, repo string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func runCmd(ctx context.Context, dir string, timeout time.Duration, name string, args ...string) (bool, string) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	return err == nil, string(out)
}

func okLabel(ok bool) string {
	if ok {
		return "ok"
	}
	return "FAILED"
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func relTo(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return rel
}

func frontmatterValue(text, key string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	rest := strings.TrimPrefix(text, "---")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return ""
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(k) == key {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 48 {
		s = strings.Trim(s[:48], "-")
	}
	return s
}
