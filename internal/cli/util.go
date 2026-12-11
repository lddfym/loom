package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"loom/internal/domain"
	"loom/internal/engine"
	"loom/internal/store"
)

// parseFlexible lets flags appear before or after positional arguments, which
// flag.Parse alone does not allow. It separates the two lists, knowing whether
// a flag takes a value, then parses only the flags.
func parseFlexible(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if strings.Contains(a, "=") {
				continue
			}
			name := strings.TrimLeft(a, "-")
			f := fs.Lookup(name)
			if f == nil {
				continue // let Parse report the unknown flag
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return pos, nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

type sessionRow struct {
	Session  *domain.Session
	Provider string
	Model    string
	Last     string
	Messages int
}

func collectSessionRows(eng *engine.Engine) ([]sessionRow, error) {
	sessions, err := eng.ListSessions()
	if err != nil {
		return nil, err
	}
	rows := make([]sessionRow, 0, len(sessions))
	for _, s := range sessions {
		row := sessionRow{Session: s}
		state := s.Agents[s.DefaultAgent]
		row.Provider = state.Provider
		row.Model = state.Model
		msgs, _ := eng.Store().ListMessages(s.ID, 0)
		row.Messages = len(msgs)
		if len(msgs) > 0 {
			last := msgs[len(msgs)-1]
			who := last.Role
			if last.Agent != "" {
				who = last.Agent
			}
			row.Last = who + ": " + oneLine(last.Text, 60)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func printSessionTable(w io.Writer, rows []sessionRow) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tUPDATED\tAGENT\tENGINE\tMSGS\tTITLE")
	for _, r := range rows {
		engineName := r.Provider
		if r.Model != "" {
			engineName += "/" + r.Model
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n",
			shortID(r.Session.ID), fmtTime(r.Session.UpdatedAt),
			r.Session.DefaultAgent, engineName, r.Messages, oneLine(r.Session.Title, 48))
	}
	tw.Flush()
}

func printMessages(w io.Writer, msgs []domain.Message, preview int) {
	for _, m := range msgs {
		who := m.Role
		if m.Agent != "" {
			who = m.Agent
		}
		kind := m.Kind
		if kind == "" {
			kind = m.Role
		}
		fmt.Fprintf(w, "[%04d] %-12s %-11s %s\n", m.Seq, who, kind, m.Ts.Local().Format("15:04:05"))
		text := m.Text
		if preview > 0 {
			text = oneLine(text, preview)
		}
		if m.From != "" {
			fmt.Fprintf(w, "  (from %s)\n", m.From)
		}
		fmt.Fprintln(w, text)
		fmt.Fprintln(w)
	}
}

func printStatus(w io.Writer, st *engine.Status, msgCount int) {
	s := st.Session
	fmt.Fprintf(w, "session   %s\n", s.ID)
	fmt.Fprintf(w, "title     %s\n", oneLine(s.Title, 80))
	fmt.Fprintf(w, "cwd       %s\n", s.Cwd)
	fmt.Fprintf(w, "workflow  %s\n", s.Workflow)
	fmt.Fprintf(w, "default   %s\n", s.DefaultAgent)
	fmt.Fprintf(w, "active    %v\n", st.Active)
	fmt.Fprintf(w, "messages  %d (last seq %d)\n", msgCount, s.LastSeq)
	fmt.Fprintln(w, "agents:")
	for _, a := range sortedAgentNames(s.Agents) {
		state := s.Agents[a]
		fmt.Fprintf(w, "  %-12s %s/%s\n", a, state.Provider, state.Model)
	}
	fmt.Fprintln(w, "native threads:")
	if len(s.Threads) == 0 {
		fmt.Fprintln(w, "  (none yet)")
	}
	for _, key := range sortedThreadKeys(s.Threads) {
		th := s.Threads[key]
		native := th.NativeID
		if native == "" {
			native = "(new)"
		}
		fmt.Fprintf(w, "  %-12s %-10s native=%s last_seq=%d handoffs=%d\n",
			th.Agent, th.Provider, native, th.LastSeq, th.Handoffs)
	}
	fmt.Fprintln(w, "live processes:")
	if len(st.Live) == 0 {
		fmt.Fprintln(w, "  (none)")
	}
	for _, l := range st.Live {
		fmt.Fprintf(w, "  %-12s %-10s model=%s native=%s\n", l.Agent, l.Provider, l.Model, l.NativeID)
	}
}

func sortedAgentNames(m map[string]domain.AgentState) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func sortedThreadKeys(m map[string]domain.Thread) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// exportMarkdown writes a human-readable transcript.
func exportMarkdown(eng *engine.Engine, sess *domain.Session, path string) (string, error) {
	msgs, err := eng.Store().ListMessages(sess.ID, 0)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", oneLine(sess.Title, 120))
	fmt.Fprintf(&b, "- session: `%s`\n- cwd: `%s`\n- workflow: `%s`\n- default agent: `%s`\n- updated: %s\n\n",
		sess.ID, sess.Cwd, sess.Workflow, sess.DefaultAgent, fmtTime(sess.UpdatedAt))
	for _, m := range msgs {
		who := m.Role
		if m.Agent != "" {
			who = m.Agent
		}
		if m.From != "" {
			who += " (from " + m.From + ")"
		}
		fmt.Fprintf(&b, "## #%d %s · %s\n\n%s\n\n", m.Seq, who, m.Ts.Local().Format("2006-01-02 15:04:05"), m.Text)
	}
	if path == "" {
		path = filepath.Join(".", "loom-"+shortID(sess.ID)+".md")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// resolveSessionArg supports "last" and unique id prefixes.
func resolveSessionArg(eng *engine.Engine, arg string) (*domain.Session, error) {
	if arg == "" || arg == "last" {
		sessions, err := eng.ListSessions()
		if err != nil {
			return nil, err
		}
		if len(sessions) == 0 {
			return nil, store.ErrNotFound
		}
		return sessions[0], nil
	}
	sess, err := eng.GetSession(arg)
	if err == nil {
		return sess, nil
	}
	if len(arg) < 4 {
		return nil, err
	}
	sessions, lerr := eng.ListSessions()
	if lerr != nil {
		return nil, err
	}
	var matches []*domain.Session
	for _, s := range sessions {
		if strings.HasPrefix(s.ID, arg) {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return nil, err
	case 1:
		return matches[0], nil
	default:
		var ids []string
		for _, s := range matches {
			ids = append(ids, shortID(s.ID))
		}
		return nil, fmt.Errorf("session id %q is ambiguous: %s", arg, strings.Join(ids, ", "))
	}
}

func stderrIsTerminal() bool {
	fi, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
