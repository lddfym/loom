package engine

import "strings"

// Loom's agent-to-agent syntax is deliberately line-oriented:
//
//	@@reviewer: please check the lock ordering
//	[[delegate:reviewer]] please check the lock ordering
//
// One line is one message. Directives inside fenced code blocks are ignored so
// documentation examples do not accidentally trigger delegation. The reply is
// written to the shared transcript; the delegator is not auto-awakened.
type directive struct {
	To   string
	Text string
}

func extractDirectives(text string) []directive {
	var out []directive
	inFence := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "@@"):
			rest := strings.TrimPrefix(line, "@@")
			name, msg, ok := cutAddress(rest)
			if ok {
				out = append(out, directive{To: name, Text: msg})
			}
		case strings.HasPrefix(line, "[[delegate:"):
			rest := strings.TrimPrefix(line, "[[delegate:")
			idx := strings.Index(rest, "]]")
			if idx < 0 {
				continue
			}
			name := strings.TrimSpace(rest[:idx])
			msg := strings.TrimSpace(strings.TrimLeft(rest[idx+2:], ":： "))
			out = append(out, directive{To: name, Text: msg})
		}
	}
	return out
}

// cutAddress splits "name: message" or "name message".
func cutAddress(s string) (name, msg string, ok bool) {
	if i := strings.IndexAny(s, ":："); i >= 0 {
		name = strings.TrimSpace(s[:i])
		msg = strings.TrimSpace(s[i+1:])
		// The colon may be part of the message (e.g. a URL); only accept a
		// bare identifier before it. Do not fall through to whitespace
		// splitting: an invalid colon address is simply not a directive.
		return name, msg, validAgentToken(name) && msg != ""
	}
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return "", "", false
	}
	name = strings.TrimSpace(fields[0])
	msg = strings.TrimSpace(s[strings.Index(s, fields[0])+len(fields[0]):])
	return name, msg, validAgentToken(name) && msg != ""
}

func validAgentToken(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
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

// scanDelegations is used only to report that a depth limit suppressed real
// directives; it does not validate targets.
func scanDelegations(text string) []directive { return extractDirectives(text) }
