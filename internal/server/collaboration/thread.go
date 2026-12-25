package collaboration

import (
	"fmt"
	"strings"
	"time"

	"loom/internal/server/knowledge"
)

// ThreadKey is the canonical map key for an (agent, provider) pair.
func ThreadKey(agent, provider string) string { return agent + "|" + provider }

// Thread records how far a native CLI thread has consumed the shared
// transcript. LastSeq is what makes cross-provider context sync possible: it
// is the highest Seq the native thread has already seen.
type Thread struct {
	Instance   string   `json:"instance,omitempty"`
	Temporary  bool     `json:"temporary,omitempty"`
	Business   string   `json:"business,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Harness    string   `json:"harness,omitempty"`
	References []string `json:"references,omitempty"`
	Agent      string   `json:"agent"`
	Provider   string   `json:"provider"`
	NativeID   string   `json:"native_id,omitempty"`
	Model      string   `json:"model,omitempty"`
	LastSeq    int64    `json:"last_seq"`
	// Handoffs counts how many times this thread was seeded/re-synced from
	// the transcript instead of continuing natively. Observability only.
	Handoffs  int64     `json:"handoffs,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PromptInput is everything needed to assemble an agent's system prompt.
type PromptInput struct {
	Base        string
	SessionID   string
	Cwd         string
	Agent       string
	Description string
	Agents      []string
	Workflow    knowledge.Workflow
	Delegation  bool
}

// BuildSystemPrompt assembles instructions for the selected Harness.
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
		b.WriteString("You receive only messages addressed to you and your own history. Other agents may work on different machines or directories. ")
		b.WriteString("Messages are labelled with their author; do not impersonate another agent.\n")
	} else {
		b.WriteString("You are the only agent in this session.\n")
	}
	b.WriteString("Keep handoffs self-contained. ")
	b.WriteString("Other agents receive only your explicit handoff.\n\n")

	if in.Delegation && len(in.Agents) > 1 {
		b.WriteString("## Talking to other agents\n")
		b.WriteString("To hand work to another agent, emit one line starting at column 0:\n\n")
		b.WriteString("    @<agent-name>: <message>\n\n")
		b.WriteString("For ordinary @name messages the target must be one of " + strings.Join(in.Agents, ", ") + "; ")
		b.WriteString("never target yourself; one line = one message; do not put @ inside code fences. ")
		b.WriteString("Use separate lines for independent tasks. Different recipients run concurrently. Address a reply explicitly to deliver it. ")
		b.WriteString("You are not automatically re-awakened by that reply, so state what you need clearly.\n\n")
	}

	if in.Workflow.Name != "" && in.Workflow.Name != "none" {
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

// buildHandoff returns the context block this native thread has not seen.
func (e *Engine) buildHandoff(sessionID string, th Thread, through int64, wake bool) (string, int, error) {
	msgs, err := e.store.ListMessages(sessionID, 0)
	if err != nil {
		return "", 0, err
	}
	var pending []Message
	for _, m := range msgs {
		if m.Seq > through {
			break
		}
		// A coordinator may have changed while results were arriving.
		// Forward only the child summaries addressed to the previous owner.
		if m.Agent != th.Agent {
			if !wake || m.Kind != "delivery" {
				continue
			}
		} else if th.NativeID != "" && (m.Seq <= th.LastSeq || m.Provider == th.Provider) {
			continue
		}
		pending = append(pending, m)
	}
	if len(pending) == 0 {
		return "", 0, nil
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
		return "", 0, nil
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	var b strings.Builder
	if th.NativeID == "" {
		b.WriteString("[loom handoff] This is the first turn of your native thread in this session, ")
		b.WriteString("and this is your earlier history. ")
		b.WriteString("Continue from it. Do not repeat it verbatim.\n\n")
	} else {
		b.WriteString("[loom context sync] These messages occurred for you after ")
		b.WriteString("your native thread last saw it. Treat them as prior conversation and do not repeat them.\n\n")
	}
	if truncated {
		b.WriteString("… (earlier messages omitted)\n")
	}
	b.WriteString(strings.Join(lines, "\n"))
	return b.String(), count, nil
}
