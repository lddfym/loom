// Package workflow loads Markdown workflow documents and turns them into
// system-prompt instructions. Workflows are data: adding or editing one never
// requires recompiling Loom.
//
// Precedence (low to high): built-in (embedded) < <home>/workflows <
// <project>/.loom/workflows. A project workflow with the same name shadows the
// global and built-in one.
package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"loom/internal/domain"
	"loom/workflows"
)

// Registry resolves workflow names for a given project directory.
type Registry struct {
	builtin   fs.FS
	globalDir string
}

// New builds a registry over the embedded workflows plus a global directory.
func New(globalDir string) *Registry {
	return &Registry{builtin: workflows.FS, globalDir: globalDir}
}

// List returns the merged workflow set, sorted by name. Parse failures are
// returned alongside the usable set: one broken file must not hide the rest.
func (r *Registry) List(projectCwd string) ([]domain.Workflow, []error) {
	set := map[string]domain.Workflow{}
	var issues []error

	load := func(reader func() ([]domain.Workflow, []error)) {
		wfs, errs := reader()
		issues = append(issues, errs...)
		for _, w := range wfs {
			set[w.Name] = w // later sources win
		}
	}
	load(r.loadBuiltin)
	load(func() ([]domain.Workflow, []error) { return loadDir(r.globalDir, "global") })
	if projectCwd != "" {
		dir := filepath.Join(projectCwd, ".loom", "workflows")
		load(func() ([]domain.Workflow, []error) { return loadDir(dir, "project") })
	}

	out := make([]domain.Workflow, 0, len(set))
	for _, w := range set {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, issues
}

// Get resolves one workflow by name.
func (r *Registry) Get(name, projectCwd string) (domain.Workflow, bool) {
	if name == "" {
		name = "default"
	}
	wfs, _ := r.List(projectCwd)
	for _, w := range wfs {
		if w.Name == name {
			return w, true
		}
	}
	return domain.Workflow{}, false
}

func (r *Registry) loadBuiltin() ([]domain.Workflow, []error) {
	entries, err := fs.ReadDir(r.builtin, ".")
	if err != nil {
		return nil, []error{fmt.Errorf("builtin workflows: %w", err)}
	}
	var out []domain.Workflow
	var issues []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		b, err := fs.ReadFile(r.builtin, e.Name())
		if err != nil {
			issues = append(issues, fmt.Errorf("builtin %s: %w", e.Name(), err))
			continue
		}
		w, err := Parse(e.Name(), b, "builtin")
		if err != nil {
			issues = append(issues, err)
			continue
		}
		out = append(out, w)
	}
	return out, issues
}

func loadDir(dir, source string) ([]domain.Workflow, []error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, []error{fmt.Errorf("%s workflows: %w", source, err)}
	}
	var out []domain.Workflow
	var issues []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			issues = append(issues, fmt.Errorf("%s: %w", path, err))
			continue
		}
		w, err := Parse(path, b, source)
		if err != nil {
			issues = append(issues, err)
			continue
		}
		out = append(out, w)
	}
	return out, issues
}

// Parse reads frontmatter + body. Frontmatter is a deliberately small YAML
// subset: `key: value` lines. Anything else is ignored, not guessed at.
func Parse(path string, b []byte, source string) (domain.Workflow, error) {
	text := strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r\n", "\n")
	w := domain.Workflow{
		Name:   strings.TrimSuffix(filepath.Base(path), ".md"),
		Source: source,
		Path:   path,
	}
	body := text
	if strings.HasPrefix(text, "---\n") {
		rest := text[4:]
		if idx := strings.Index(rest, "\n---"); idx >= 0 {
			meta := rest[:idx]
			tail := rest[idx+4:]
			body = strings.TrimPrefix(tail, "\n")
			for _, line := range strings.Split(meta, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k = strings.ToLower(strings.TrimSpace(k))
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				switch k {
				case "name":
					if v != "" {
						w.Name = v
					}
				case "description":
					w.Description = v
				case "when_to_use":
					w.WhenToUse = v
				case "version":
					w.Version = v
				}
			}
		}
	}
	if !validName(w.Name) {
		return domain.Workflow{}, fmt.Errorf("%s: invalid workflow name %q", path, w.Name)
	}
	if w.Version == "" {
		w.Version = "1"
	}
	w.Body = strings.TrimSpace(body)
	if w.Body == "" {
		return domain.Workflow{}, fmt.Errorf("%s: empty workflow body", path)
	}
	h := sha256.Sum256([]byte(w.Name + "|" + w.Version + "|" + w.Body))
	w.Hash = hex.EncodeToString(h[:])[:12]
	return w, nil
}

func validName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// PromptInput is everything needed to assemble an agent's system prompt.
type PromptInput struct {
	Base        string
	SessionID   string
	Cwd         string
	Agent       string
	Description string
	Agents      []string
	Workflow    domain.Workflow
	Delegation  bool
}

// BuildSystemPrompt renders the stable instructions for one (agent, provider,
// workflow) configuration. The engine fingerprints this text, so changing a
// workflow or persona re-opens the native conversation with the same resume id.
func BuildSystemPrompt(in PromptInput) string {
	var b strings.Builder

	b.WriteString("You are ")
	b.WriteString(quote(in.Agent))
	if in.Description != "" {
		b.WriteString(" — ")
		b.WriteString(in.Description)
	}
	b.WriteString(".\n\n")
	if in.Base != "" {
		b.WriteString(strings.TrimSpace(in.Base))
		b.WriteString("\n\n")
	}

	b.WriteString("## Loom session\n")
	b.WriteString("Session: " + in.SessionID + "\n")
	b.WriteString("Working directory: " + in.Cwd + "\n")
	if len(in.Agents) > 1 {
		b.WriteString("Agents in this session: " + strings.Join(in.Agents, ", ") + "\n")
		b.WriteString("You share one transcript and one working directory with them. ")
		b.WriteString("Messages are labelled with their author; do not impersonate another agent.\n")
	} else {
		b.WriteString("You are the only agent in this session.\n")
	}
	b.WriteString("The shared transcript is the source of truth. Keep your answers self-contained: ")
	b.WriteString("a later turn or another agent may only see the transcript, not your hidden reasoning.\n\n")

	if in.Delegation && len(in.Agents) > 1 {
		b.WriteString("## Talking to other agents\n")
		b.WriteString("To hand work to another agent, emit one line starting at column 0:\n\n")
		b.WriteString("    @@<agent-name>: <message>\n\n")
		b.WriteString("Rules: the target must be one of " + strings.Join(in.Agents, ", ") + "; ")
		b.WriteString("never target yourself; one line = one message; do not put @@ inside code fences. ")
		b.WriteString("The orchestrator delivers it and the reply appears in the shared transcript. ")
		b.WriteString("You are not automatically re-awakened by that reply, so state what you need clearly.\n\n")
	}

	if in.Workflow.Name != "" {
		b.WriteString("## Active workflow: " + in.Workflow.Name + " (v" + in.Workflow.Version + ")\n")
		if in.Workflow.Description != "" {
			b.WriteString(in.Workflow.Description + "\n\n")
		}
		b.WriteString(in.Workflow.Body)
		b.WriteString("\n\n")
	}

	b.WriteString("## Working discipline\n")
	b.WriteString("- Verify with a command or a file read before asserting a result.\n")
	b.WriteString("- Record durable state in files, not only in chat: the transcript may be compacted.\n")
	b.WriteString("- Append to journals/logs; never rewrite history to look cleaner.\n")
	b.WriteString("- Read the smallest sufficient slice: tail or grep a log instead of loading it whole.\n")
	b.WriteString("- If a request conflicts with the active workflow, say so and propose the smaller change.\n")

	return b.String()
}

func quote(s string) string { return `"` + s + `"` }

// Scaffold creates the workspace layout used by the built-in workflows. It
// never overwrites an existing file and is safe to run repeatedly.
func Scaffold(dir string) ([]string, error) {
	if dir == "" {
		return nil, fmt.Errorf("scaffold: empty directory")
	}
	var created []string
	dirs := []string{
		filepath.Join(dir, ".loom", "workflows"),
		filepath.Join(dir, "notes"),
		filepath.Join(dir, "tasks"),
		filepath.Join(dir, "handoffs"),
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); os.IsNotExist(err) {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return created, err
			}
			created = append(created, d)
		}
	}
	files := map[string]string{
		filepath.Join(dir, "WORKSPACE.md"):           workspaceTemplate(dir),
		filepath.Join(dir, "decisions.md"):           "# Decisions\n\nAppend-only. One entry: date, decision, why, alternatives rejected.\n",
		filepath.Join(dir, ".loom", "journal.jsonl"): "",
	}
	for path, body := range files {
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return created, err
		}
		created = append(created, path)
	}
	return created, nil
}

func workspaceTemplate(dir string) string {
	return "# Workspace\n\n" +
		"Root: `" + dir + "`\n\n" +
		"## Layout\n\n" +
		"- `.loom/journal.jsonl` — append-only event log (one JSON object per line)\n" +
		"- `notes/` — long-form notes, one topic per file, never rewritten\n" +
		"- `tasks/` — one live plan per task\n" +
		"- `handoffs/` — resumable state snapshots for a fresh session/agent\n" +
		"- `decisions.md` — short append-only decision records\n\n" +
		"## Rules\n\n" +
		"1. Append; do not rewrite history.\n" +
		"2. Read the tail, not the whole log.\n" +
		"3. Before a context-heavy phase, write a handoff.\n" +
		"4. When a log grows, write a new summary and append a pointer.\n"
}
