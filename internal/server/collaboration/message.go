package collaboration

import (
	"strings"
	"time"
	"unicode"

	"loom/internal/server/knowledge"
)

// Message is a published statement. Delivery progress lives outside it.
type Message struct {
	Sender    string  `json:"sender_member_id"`
	Content   []Block `json:"content,omitempty"`
	TriggerID string  `json:"trigger_id,omitempty"`

	ExecutionID string               `json:"execution_id,omitempty"`
	SourceID    string               `json:"source_id,omitempty"`
	Evidence    []knowledge.Evidence `json:"evidence,omitempty"`
	ID          string               `json:"id"`
	SessionID   string               `json:"session_id"`
	Seq         int64                `json:"seq"`

	// Role is user | assistant | system.
	Role string `json:"role"`
	// Kind distinguishes routing and delivery from user prompts and replies.
	Kind string `json:"kind,omitempty"`

	Agent    string `json:"agent,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`

	Text string `json:"text"`
	// From is the delegating agent for Kind=delegate (empty for the user).
	From string `json:"from,omitempty"`
	// Depth is the A2A hop depth at which this message was produced.
	Depth int `json:"depth,omitempty"`

	RequestID string    `json:"request_id,omitempty"`
	Ts        time.Time `json:"ts"`
}

// Optional administrative directives are line-oriented. Message routing and
// references are parsed separately from the complete output.
type directive struct {
	To   string
	Text string
}

func extractDirectives(text string) []directive {
	var out []directive
	fence := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if line == "" || strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t") {
			continue
		}
		if strings.HasPrefix(line, "@") {
			if name, msg, ok := cutAddress(line[1:]); ok {
				out = append(out, directive{To: name, Text: msg})
			}
		}
	}
	return out
}

// cutAddress splits "name: message" or "name message".
func cutAddress(s string) (name, msg string, ok bool) {
	i := strings.IndexAny(s, ":： \t")
	if i < 0 {
		return "", "", false
	}
	name = s[:i]
	msg = strings.TrimSpace(strings.TrimLeft(s[i:], ":： \t"))
	return name, msg, validAgentToken(name) && msg != ""
}

func validAgentToken(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// parseDelegations keeps only directives addressed to known other agents and
// removes duplicates within one reply.
func parseDelegations(text string, agents []string, self string) []Delegation {
	known := make(map[string]bool, len(agents))
	for _, a := range agents {
		known[a] = true
	}
	seen := map[string]bool{}
	var out []Delegation
	for _, d := range extractDirectives(text) {
		if !known[d.To] || d.To == self || strings.TrimSpace(d.Text) == "" {
			continue
		}
		key := d.To + "\x00" + d.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Delegation{To: d.To, Text: d.Text})
	}
	return out
}
