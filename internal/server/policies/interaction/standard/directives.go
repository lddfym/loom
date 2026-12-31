package standard

import (
	"encoding/json"
	"fmt"
	"strings"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
)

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
			if line == "@invite" || line == "@spawn" {
				out = append(out, directive{To: line[1:]})
			} else if name, msg, ok := cutAddress(line[1:]); ok || name == "invite" || name == "spawn" {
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
	return name, msg, member.ValidName(name) && msg != ""
}

func decode(text string) ai.Final {
	parsed := member.Parse(text, "invite", "spawn", "use")
	out := ai.Final{Draft: parsed}
	if tail, ok := strings.CutPrefix(strings.TrimSpace(text), "@use "); ok {
		var want execution.Selection
		if err := json.Unmarshal([]byte(tail), &want); err != nil {
			out.Invalid = fmt.Errorf("无效的 @use 请求")
		} else {
			out.Selection = &want
		}
		return out
	}
	for _, cmd := range extractDirectives(text) {
		if cmd.To != "spawn" && cmd.To != "invite" {
			continue
		}
		profile, rest, ok := cutAddress(cmd.Text)
		if !ok {
			out.Invalid = fmt.Errorf("@%s 缺少有效的助手名或任务", cmd.To)
			return out
		}
		name := profile
		if cmd.To == "spawn" {
			name, _, ok = cutAddress(rest)
			if !ok {
				out.Invalid = fmt.Errorf("@spawn 缺少有效的成员名或任务")
				return out
			}
		}
		out.Invitations = append(out.Invitations, ai.Invitation{Name: name, Profile: profile})
	}
	return out
}
