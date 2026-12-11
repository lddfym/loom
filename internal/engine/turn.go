package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"loom/internal/domain"
	"loom/internal/procutil"
	"loom/internal/provider"
	"loom/internal/store"
)

// AskOptions configures one turn. Only Agent/Provider/Model/Workflow are
// routing; the callbacks are presentation.
type AskOptions struct {
	Agent    string
	Provider string
	Model    string
	Workflow string

	// Kind labels the user message: prompt | steer | delegate. Default prompt.
	Kind string
	// From is the delegating agent (empty for the human).
	From string
	// Depth is the A2A hop depth.
	Depth int
	// PersistBinding writes the resolved provider/model/workflow into the
	// session. Slash commands do this explicitly; one-shot CLI flags do not.
	PersistBinding bool
	// PermissionMode overrides the provider's configured mode (used by RSI:
	// Claude "plan" for review, Codex "read-only").
	PermissionMode string

	OnText  func(string)
	OnTool  func(provider.ToolEvent)
	OnEvent func(provider.Event)
	// OnTurnStart fires when a turn begins, including steered follow-ups and
	// delegated agent turns, so the surface can label the speaker.
	OnTurnStart func(agent, kind string, depth int)

	Supplement            <-chan string
	OnSupplementDelivered func(text, hookEvent string)
}

// TurnResult is the outcome of one root turn.
type TurnResult struct {
	TaskID    string
	SessionID string
	Agent     string
	Provider  string
	Model     string
	Workflow  string
	Text      string
	NativeID  string

	IsError     bool
	Interrupted bool
	Handoff     bool
	Usage       provider.Usage
	Delegated   []Delegation
}

// Delegation is one A2A delivery.
type Delegation struct {
	From, To, Text string
	Depth          int
}

type a2aBudget struct{ remaining int }

// Ask runs one user turn. Turns are serialized per session; a second
// concurrent Ask returns ErrBusy. Cancelling ctx soft-interrupts.
func (e *Engine) Ask(ctx context.Context, sessionID, prompt string, opts AskOptions) (*TurnResult, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, fmt.Errorf("empty prompt")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if e.cfg.TurnTimeout > 0 {
		tctx, tcancel := context.WithTimeout(ctx, e.cfg.TurnTimeout)
		defer tcancel()
		ctx = tctx
	}

	e.mu.Lock()
	if e.active[sessionID] != nil {
		e.mu.Unlock()
		return nil, ErrBusy
	}
	e.active[sessionID] = &activeTurn{cancel: cancel, agent: opts.Agent, started: time.Now()}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.active, sessionID)
		e.mu.Unlock()
	}()

	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return nil, err
	}
	taskID := store.NewUUID()
	budget := &a2aBudget{remaining: e.cfg.A2A.MaxTurns}

	res, err := e.runTurn(ctx, sess, prompt, opts, 0, taskID, budget)
	if err != nil {
		return res, err
	}

	// Providers without mid-turn injection still get inserts: queued text is
	// run as an immediate follow-up turn on the same agent.
	if opts.Supplement != nil {
		total := 0
		for total < e.cfg.MaxFollowups {
			texts := drainSteers(opts.Supplement)
			if len(texts) == 0 {
				break
			}
			for _, text := range texts {
				if total >= e.cfg.MaxFollowups {
					break
				}
				total++
				follow := opts
				follow.Kind = "steer"
				follow.From = ""
				follow.PersistBinding = false
				follow.Supplement = nil
				r, ferr := e.runTurn(ctx, sess, text, follow, 0, taskID, budget)
				if ferr != nil {
					return res, ferr
				}
				res = r
			}
		}
	}
	return res, nil
}

// runTurn is the reusable core, also called for A2A turns while the session
// lock is already held.
func (e *Engine) runTurn(ctx context.Context, sess *domain.Session, prompt string, opts AskOptions, depth int, taskID string, budget *a2aBudget) (*TurnResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sess.Threads == nil {
		sess.Threads = map[string]domain.Thread{}
	}
	if sess.Agents == nil {
		sess.Agents = map[string]domain.AgentState{}
	}

	agentName, state, err := e.agentState(sess, opts.Agent)
	if err != nil {
		return nil, err
	}
	providerName := state.Provider
	if opts.Provider != "" {
		providerName = opts.Provider
	}
	model := state.Model
	if opts.Provider != "" && opts.Provider != state.Provider {
		// A per-turn provider override also resets the model, unless the
		// caller named one explicitly: model names are provider-specific.
		model = ""
	}
	if opts.Model != "" {
		model = opts.Model
	}
	spec, ok := e.cfg.Provider(providerName)
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", providerName)
	}
	if model == "" {
		model = spec.DefaultModel
	}
	if model == "" {
		model = e.cfg.DefaultModel
	}
	agent := domain.AgentSpec{}
	if a, ok := e.cfg.Agent(agentName); ok {
		agent = a
	}
	binding := domain.AgentBinding{Agent: agent, Provider: spec, Model: model}
	if !e.providerReady(providerName) {
		return nil, e.providerUnavailable(providerName)
	}

	wfName := sess.Workflow
	if opts.Workflow != "" {
		wfName = opts.Workflow
	}
	wf, ok := e.workflows.Get(wfName, sess.Cwd)
	if !ok {
		return nil, fmt.Errorf("unknown workflow %q (session %s)", wfName, sess.ID)
	}

	permission := opts.PermissionMode
	if permission == "" {
		permission = spec.PermissionMode
	}
	if permission == "" {
		permission = e.cfg.PermissionMode
	}

	key := domain.ThreadKey(agentName, providerName)
	th := sess.Threads[key]
	th.Agent = agentName
	th.Provider = providerName
	handoff, handoffCount := e.buildHandoff(sess.ID, th)

	if opts.PersistBinding {
		sess.Agents[agentName] = domain.AgentState{Provider: providerName, Model: model}
		if opts.Workflow != "" {
			sess.Workflow = wf.Name
		}
	}

	kind := opts.Kind
	if kind == "" {
		kind = "prompt"
	}
	if opts.OnTurnStart != nil {
		opts.OnTurnStart(agentName, kind, depth)
	}
	if _, err := e.store.AppendMessage(domain.Message{
		SessionID: sess.ID, Role: "user", Kind: kind,
		Agent: agentName, Provider: providerName, Model: model,
		Text: prompt, From: opts.From, Depth: depth, TaskID: taskID,
	}); err != nil {
		return nil, err
	}

	start := time.Now()
	e.event(sess, domain.TurnEvent{
		Type: "turn.start", TaskID: taskID, Agent: agentName, Provider: providerName,
		Model: model, Workflow: wf.Name,
		Detail: fmt.Sprintf("depth=%d handoff_msgs=%d kind=%s", depth, handoffCount, kind),
	})

	sys := e.systemPrompt(sess, binding, wf)
	lc, err := e.ensureConversation(ctx, sess, agentName, binding, sys, permission, th.NativeID)
	if err != nil {
		e.event(sess, domain.TurnEvent{
			Type: "turn.end", TaskID: taskID, Agent: agentName, Provider: providerName,
			Model: model, Workflow: wf.Name, Error: err.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return nil, err
	}

	sendPrompt := prompt
	if handoff != "" {
		sendPrompt = handoff + "\n\n" + prompt
		th.Handoffs++
	}

	var partial procutil.LockedBuffer
	var mu sync.Mutex
	req := provider.TurnRequest{
		Prompt:     sendPrompt,
		Supplement: opts.Supplement,
		OnText: func(text string) {
			mu.Lock()
			_, _ = partial.Write([]byte(text))
			mu.Unlock()
			if opts.OnText != nil {
				opts.OnText(text)
			}
		},
		OnTool:  opts.OnTool,
		OnEvent: opts.OnEvent,
		OnSupplementDelivered: func(text, hook string) {
			_, _ = e.store.AppendMessage(domain.Message{
				SessionID: sess.ID, Role: "user", Kind: "steer",
				Agent: agentName, Provider: providerName, Model: model,
				Text: text, Depth: depth, TaskID: taskID,
			})
			e.event(sess, domain.TurnEvent{
				Type: "turn.steer", TaskID: taskID, Agent: agentName,
				Provider: providerName, Model: model, Workflow: wf.Name, Detail: hook,
			})
			if opts.OnSupplementDelivered != nil {
				opts.OnSupplementDelivered(text, hook)
			}
		},
	}

	res, runErr := lc.conv.Turn(ctx, req)
	nativeID := ""
	if res != nil {
		nativeID = res.NativeID
	}
	if nativeID == "" {
		nativeID = lc.conv.NativeID()
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		text := ""
		if res != nil {
			text = strings.TrimSpace(res.Text)
		}
		if text == "" {
			mu.Lock()
			text = strings.TrimSpace(partial.String())
			mu.Unlock()
		}
		if text != "" {
			_, _ = e.store.AppendMessage(domain.Message{
				SessionID: sess.ID, Role: "assistant", Kind: "interrupted",
				Agent: agentName, Provider: providerName, Model: model,
				Text: text, Depth: depth, TaskID: taskID,
			})
		}
		th.NativeID = nativeID
		th.Model = model
		e.saveThread(sess, th)
		e.event(sess, domain.TurnEvent{
			Type: "turn.end", TaskID: taskID, Agent: agentName, Provider: providerName,
			Model: model, Workflow: wf.Name, Error: "interrupted",
			DurationMS: time.Since(start).Milliseconds(),
		})
		return &TurnResult{
			TaskID: taskID, SessionID: sess.ID, Agent: agentName, Provider: providerName,
			Model: model, Workflow: wf.Name, Text: text, NativeID: nativeID,
			Interrupted: true, Handoff: handoff != "",
		}, ctxErr
	}

	mu.Lock()
	streamed := strings.TrimSpace(partial.String())
	mu.Unlock()

	if runErr != nil {
		if streamed != "" {
			_, _ = e.store.AppendMessage(domain.Message{
				SessionID: sess.ID, Role: "assistant", Kind: "error",
				Agent: agentName, Provider: providerName, Model: model,
				Text: streamed, Depth: depth, TaskID: taskID,
			})
		}
		th.NativeID = nativeID
		th.Model = model
		e.saveThread(sess, th)
		e.event(sess, domain.TurnEvent{
			Type: "turn.end", TaskID: taskID, Agent: agentName, Provider: providerName,
			Model: model, Workflow: wf.Name, Error: runErr.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return &TurnResult{
			TaskID: taskID, SessionID: sess.ID, Agent: agentName, Provider: providerName,
			Model: model, Workflow: wf.Name, Text: streamed, NativeID: nativeID,
			IsError: true, Handoff: handoff != "",
		}, runErr
	}

	text := strings.TrimSpace(res.Text)
	if text == "" {
		text = streamed
	}
	if text != "" {
		if _, err := e.store.AppendMessage(domain.Message{
			SessionID: sess.ID, Role: "assistant", Kind: "reply",
			Agent: agentName, Provider: providerName, Model: model,
			Text: text, Depth: depth, TaskID: taskID,
		}); err != nil {
			return nil, err
		}
	}
	th.NativeID = nativeID
	th.Model = model
	if sess.Title == "" && depth == 0 {
		sess.Title = deriveTitle(prompt)
	}
	e.saveThread(sess, th)

	e.event(sess, domain.TurnEvent{
		Type: "turn.end", TaskID: taskID, Agent: agentName, Provider: providerName,
		Model: model, Workflow: wf.Name, DurationMS: time.Since(start).Milliseconds(),
		InputTokens: res.Usage.InputTokens, OutputTokens: res.Usage.OutputTokens,
	})

	out := &TurnResult{
		TaskID: taskID, SessionID: sess.ID, Agent: agentName, Provider: providerName,
		Model: model, Workflow: wf.Name, Text: text, NativeID: nativeID,
		IsError: res.IsError, Handoff: handoff != "", Usage: res.Usage,
	}

	// Agent-to-agent delegation runs after the speaker's turn, in the same
	// session lock, so the transcript stays coherent.
	if e.cfg.A2A.Enabled && text != "" {
		if depth >= e.cfg.A2A.MaxDepth {
			if len(scanDelegations(text)) > 0 {
				e.event(sess, domain.TurnEvent{
					Type: "a2a.limit", TaskID: taskID, Agent: agentName,
					Detail: fmt.Sprintf("depth %d reached max %d", depth, e.cfg.A2A.MaxDepth),
				})
			}
		} else {
			for _, d := range parseDelegations(text, e.cfg.AgentNames(), agentName) {
				if budget.remaining <= 0 {
					e.event(sess, domain.TurnEvent{
						Type: "a2a.limit", TaskID: taskID, Agent: agentName,
						Detail: fmt.Sprintf("turn budget %d exhausted", e.cfg.A2A.MaxTurns),
					})
					break
				}
				budget.remaining--
				e.event(sess, domain.TurnEvent{
					Type: "a2a.delegate", TaskID: taskID, Agent: agentName,
					Detail: fmt.Sprintf("%s -> %s (depth %d)", agentName, d.To, depth+1),
				})
				opts2 := AskOptions{
					Agent: d.To, Kind: "delegate", From: agentName, Depth: depth + 1,
					OnText: opts.OnText, OnTool: opts.OnTool, OnEvent: opts.OnEvent,
					OnTurnStart: opts.OnTurnStart,
				}
				r, derr := e.runTurn(ctx, sess, d.Text, opts2, depth+1, taskID, budget)
				if derr != nil {
					e.event(sess, domain.TurnEvent{
						Type: "a2a.error", TaskID: taskID, Agent: agentName,
						Detail: d.To + ": " + derr.Error(),
					})
					continue
				}
				out.Delegated = append(out.Delegated, Delegation{
					From: agentName, To: d.To, Text: r.Text, Depth: depth + 1,
				})
			}
		}
	}
	return out, nil
}

// ensureConversation reuses a live cwd/process, or reopens with the native id
// when the stable configuration changed.
func (e *Engine) ensureConversation(ctx context.Context, sess *domain.Session, agentName string, b domain.AgentBinding, sys, permission, resumeID string) (*liveConv, error) {
	key := liveKey(sess.ID, agentName, b.Provider.Name)
	fp := fingerprint(b.Provider.Name, sys, sess.Cwd, permission)

	e.mu.Lock()
	lc := e.live[key]
	e.mu.Unlock()
	if lc != nil {
		if lc.fingerprint == fp {
			if lc.model == b.Model {
				e.mu.Lock()
				lc.lastUsed = time.Now()
				e.mu.Unlock()
				return lc, nil
			}
			// Only the model changed: switch it in place when possible, so the
			// process and its context survive.
			if p, ok := e.providers[lc.provider]; ok && p.Capabilities().LiveModelSwitch {
				mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := lc.conv.SetModel(mctx, b.Model)
				cancel()
				if err == nil {
					e.mu.Lock()
					lc.model = b.Model
					lc.lastUsed = time.Now()
					e.mu.Unlock()
					return lc, nil
				}
				// Fall through: reopen with the same resume id.
			}
		}
		if resumeID == "" {
			resumeID = lc.conv.NativeID()
		}
		_ = lc.conv.Close()
		e.mu.Lock()
		delete(e.live, key)
		e.mu.Unlock()
	}

	p, ok := e.providers[b.Provider.Name]
	if !ok {
		return nil, e.providerUnavailable(b.Provider.Name)
	}
	conv, err := p.Open(ctx, provider.OpenOptions{
		Model: b.Model, ResumeID: resumeID, Cwd: sess.Cwd,
		SystemPrompt: sys, PermissionMode: permission,
	})
	if err != nil {
		return nil, err
	}
	lc = &liveConv{
		conv: conv, agent: agentName, provider: b.Provider.Name, model: b.Model,
		fingerprint: fp, lastUsed: time.Now(),
	}
	e.mu.Lock()
	e.live[key] = lc
	e.mu.Unlock()
	return lc, nil
}

// buildHandoff returns the context block this native thread has not seen.
func (e *Engine) buildHandoff(sessionID string, th domain.Thread) (string, int) {
	msgs, err := e.store.ListMessages(sessionID, 0)
	if err != nil || len(msgs) == 0 {
		return "", 0
	}
	var pending []domain.Message
	if th.NativeID == "" {
		pending = msgs
	} else {
		for _, m := range msgs {
			if m.Seq > th.LastSeq {
				pending = append(pending, m)
			}
		}
	}
	if len(pending) == 0 {
		return "", 0
	}

	const budget = 8000
	remaining := budget
	var lines []string
	count := 0
	truncated := false
	for i := len(pending) - 1; i >= 0; i-- {
		m := pending[i]
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > 1200 {
			text = string(r[:1200]) + "…"
		}
		who := m.Role
		if m.Agent != "" {
			who += "(" + m.Agent + ")"
		}
		line := fmt.Sprintf("%s [seq %d]: %s", who, m.Seq, text)
		if len([]rune(line))+1 > remaining {
			truncated = true
			break
		}
		remaining -= len([]rune(line)) + 1
		lines = append(lines, line)
		count++
	}
	if len(lines) == 0 {
		return "", 0
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	var b strings.Builder
	if th.NativeID == "" {
		b.WriteString("[loom handoff] This is the first turn of your native thread in this session, ")
		b.WriteString("but the shared session already contains the transcript below. ")
		b.WriteString("Continue from it. Do not repeat it verbatim.\n\n")
	} else {
		b.WriteString("[loom context sync] These messages occurred in the shared session after ")
		b.WriteString("your native thread last saw it. Treat them as prior conversation and do not repeat them.\n\n")
	}
	if truncated {
		b.WriteString("… (earlier messages omitted)\n")
	}
	b.WriteString(strings.Join(lines, "\n"))
	return b.String(), count
}

func (e *Engine) saveThread(sess *domain.Session, th domain.Thread) {
	fresh, err := e.store.GetSession(sess.ID)
	if err != nil {
		return
	}
	fresh.Threads = sess.Threads
	fresh.Agents = sess.Agents
	fresh.Workflow = sess.Workflow
	fresh.Title = sess.Title
	fresh.DefaultAgent = sess.DefaultAgent
	th.UpdatedAt = time.Now().UTC()
	th.LastSeq = fresh.LastSeq
	fresh.Threads[domain.ThreadKey(th.Agent, th.Provider)] = th
	*sess = *fresh
	_ = e.store.SaveSession(sess)
}

func (e *Engine) systemPrompt(sess *domain.Session, b domain.AgentBinding, wf domain.Workflow) string {
	return workflowPrompt(e.cfg, sess, b, wf)
}

func drainSteers(ch <-chan string) []string {
	var out []string
	for {
		select {
		case t, ok := <-ch:
			if !ok {
				return out
			}
			if t = strings.TrimSpace(t); t != "" {
				out = append(out, t)
			}
		default:
			return out
		}
	}
}
