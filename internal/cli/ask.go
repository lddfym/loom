package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"loom/internal/domain"
	"loom/internal/engine"
	"loom/internal/provider"
)

// cmdAsk runs exactly one turn, non-interactively. It is the scriptable
// surface: text streams to stdout, diagnostics to stderr, --json emits
// newline-delimited events.
func cmdAsk(eng *engine.Engine, args []string) int {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	var (
		sessionID    string
		agent        string
		providerName string
		model        string
		wf           string
		cwd          string
		title        string
		timeoutSec   int
		newSession   bool
		asJSON       bool
	)
	fs.StringVar(&sessionID, "s", "", "resume a session by id (or unique prefix)")
	fs.StringVar(&sessionID, "session", "", "resume a session by id (or unique prefix)")
	fs.BoolVar(&newSession, "new", false, "create a new session even when -s is set")
	fs.StringVar(&agent, "a", "", "agent name")
	fs.StringVar(&agent, "agent", "", "agent name")
	fs.StringVar(&providerName, "p", "", "provider name")
	fs.StringVar(&providerName, "provider", "", "provider name")
	fs.StringVar(&model, "m", "", "model name")
	fs.StringVar(&model, "model", "", "model name")
	fs.StringVar(&wf, "w", "", "workflow name")
	fs.StringVar(&wf, "workflow", "", "workflow name")
	fs.StringVar(&cwd, "cwd", "", "working directory for a new session")
	fs.StringVar(&title, "title", "", "title for a new session")
	fs.IntVar(&timeoutSec, "timeout", 0, "turn timeout in seconds (0 = configured default)")
	fs.BoolVar(&asJSON, "json", false, "emit newline-delimited JSON events")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return 2
	}
	_ = pos

	prompt := strings.TrimSpace(strings.Join(pos, " "))
	if prompt == "" {
		if stdinIsTerminal() {
			return fail(errors.New("usage: loom ask [flags] <prompt>"))
		}
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fail(fmt.Errorf("read prompt from stdin: %w", err))
		}
		prompt = strings.TrimSpace(string(b))
	}
	if prompt == "" {
		return fail(errors.New("empty prompt"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if timeoutSec > 0 {
		tctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancel()
		ctx = tctx
	}

	sess, err := resolveOrCreateSession(ctx, eng, askSessionRequest{
		SessionID: sessionID, New: newSession,
		Agent: agent, Provider: providerName, Model: model,
		Workflow: wf, Cwd: cwd, Title: title, Prompt: prompt,
	})
	if err != nil {
		return fail(err)
	}

	var mu sync.Mutex
	var streamed atomic.Int64
	enc := json.NewEncoder(os.Stdout)
	emit := func(v any) {
		if !asJSON {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(v)
	}
	onText := func(t string) {
		if t == "" {
			return
		}
		streamed.Add(int64(len(t)))
		mu.Lock()
		defer mu.Unlock()
		if asJSON {
			_ = enc.Encode(streamEvent{Type: "text", Text: t})
			return
		}
		fmt.Print(t)
	}
	onTool := func(ev provider.ToolEvent) {
		if ev.Done {
			return
		}
		if asJSON {
			emit(streamEvent{Type: "tool", Name: ev.Name, Detail: oneLine(ev.Detail, 200)})
			return
		}
		if stderrIsTerminal() {
			fmt.Fprintf(os.Stderr, "\n· %s %s\n", ev.Name, oneLine(ev.Detail, 140))
		}
	}
	onTurnStart := func(name, kind string, depth int) {
		if asJSON {
			emit(streamEvent{Type: "turn", Agent: name, Kind: kind, Depth: depth})
			return
		}
		if depth == 0 {
			return // the root answer is the primary output
		}
		label := name
		if kind == "delegate" {
			label += " (delegated)"
		}
		fmt.Printf("\n[%s]\n", label)
	}

	start := time.Now()
	res, runErr := eng.Ask(ctx, sess.ID, prompt, engine.AskOptions{
		Agent: agent, Provider: providerName, Model: model, Workflow: wf,
		OnText: onText, OnTool: onTool, OnTurnStart: onTurnStart,
	})

	mu.Lock()
	if !asJSON && streamed.Load() == 0 && res != nil && res.Text != "" {
		fmt.Println(res.Text)
	}
	mu.Unlock()

	exit := 0
	switch {
	case runErr != nil && res != nil && res.Interrupted:
		if !asJSON {
			fmt.Println()
			fmt.Fprintf(os.Stderr, "loom: interrupted\n")
		}
		emit(map[string]any{"type": "error", "error": "interrupted", "interrupted": true})
		exit = 130
	case runErr != nil:
		if !asJSON {
			if streamed.Load() > 0 {
				fmt.Println()
			}
			fmt.Fprintf(os.Stderr, "loom: %v\n", runErr)
		}
		emit(map[string]any{"type": "error", "error": runErr.Error()})
		exit = 1
	case res.IsError:
		if !asJSON {
			if streamed.Load() > 0 {
				fmt.Println()
			}
			fmt.Fprintln(os.Stderr, "loom: the engine reported an error")
		}
		exit = 1
	}
	if !asJSON && streamed.Load() > 0 {
		fmt.Println()
	}

	if res != nil {
		if asJSON {
			emit(askResult{
				Type: "result", SessionID: res.SessionID, TaskID: res.TaskID,
				Agent: res.Agent, Provider: res.Provider, Model: res.Model,
				Workflow: res.Workflow, Text: res.Text, NativeID: res.NativeID,
				IsError: res.IsError, Interrupted: res.Interrupted, Handoff: res.Handoff,
				InputTokens: res.Usage.InputTokens, OutputTokens: res.Usage.OutputTokens,
				Delegated: res.Delegated, DurationMS: time.Since(start).Milliseconds(),
			})
		} else if stderrIsTerminal() {
			fmt.Fprintf(os.Stderr, "\n[session %s · %s/%s · %s]\n",
				shortID(res.SessionID), res.Agent, res.Model, time.Since(start).Round(time.Millisecond))
		}
	}
	return exit
}

type askSessionRequest struct {
	SessionID string
	New       bool
	Agent     string
	Provider  string
	Model     string
	Workflow  string
	Cwd       string
	Title     string
	Prompt    string
}

func resolveOrCreateSession(ctx context.Context, eng *engine.Engine, req askSessionRequest) (*domain.Session, error) {
	if req.SessionID != "" && !req.New {
		return resolveSessionArg(eng, req.SessionID)
	}
	title := req.Title
	if title == "" {
		title = deriveTitleText(req.Prompt)
	}
	return eng.NewSession(ctx, engine.NewSessionOptions{
		Agent: req.Agent, Provider: req.Provider, Model: req.Model,
		Cwd: req.Cwd, Workflow: req.Workflow, Title: title,
	})
}

func deriveTitleText(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

type streamEvent struct {
	Type   string `json:"type"`
	Text   string `json:"text,omitempty"`
	Name   string `json:"name,omitempty"`
	Detail string `json:"detail,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Depth  int    `json:"depth,omitempty"`
}

type askResult struct {
	Type         string              `json:"type"`
	SessionID    string              `json:"session_id"`
	TaskID       string              `json:"task_id"`
	Agent        string              `json:"agent"`
	Provider     string              `json:"provider"`
	Model        string              `json:"model"`
	Workflow     string              `json:"workflow"`
	Text         string              `json:"text"`
	NativeID     string              `json:"native_id,omitempty"`
	IsError      bool                `json:"is_error"`
	Interrupted  bool                `json:"interrupted"`
	Handoff      bool                `json:"handoff"`
	InputTokens  int                 `json:"input_tokens,omitempty"`
	OutputTokens int                 `json:"output_tokens,omitempty"`
	Delegated    []engine.Delegation `json:"delegated,omitempty"`
	DurationMS   int64               `json:"duration_ms"`
}
