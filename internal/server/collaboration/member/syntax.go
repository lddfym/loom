package member

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"loom/internal/server/collaboration/messaging"
)

// Resolve addresses and references once. Only explicit, unquoted tokens in
// ordinary text are actionable. The original text remains available for display.
var marker = regexp.MustCompile("@群\\[[a-f0-9-]+\\]|`[^`]*`|@\\[[a-zA-Z0-9_-]+\\]|@[-_\\pL\\pN]+|\\[\\[#[0-9]+\\]\\]")

type markerRange struct{ start, end int }
type Parsed struct {
	text   string
	tokens []markerRange
	Group  string
}

// Determine the transaction's group from the exact same unquoted tokens
// used to resolve members and references in the transaction.
func Parse(text string, directives ...string) Parsed {
	parsed := Parsed{text: text}
	offset := 0
	var fence string
	for _, line := range strings.SplitAfter(text, "\n") {
		base := offset
		offset += len(line)
		trim := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trim, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			fence = trim[:3]
			continue
		}
		if strings.HasPrefix(trim, ">") || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}

		for _, at := range marker.FindAllStringIndex(line, -1) {
			token := line[at[0]:at[1]]
			if token[0] == '`' || (at[0] > 0 && line[at[0]-1] == '\\') {
				continue
			}

			// The interaction policy owns command names, including their
			// validation. They are never implicit member addresses.
			if token[0] == '@' && strings.TrimSpace(line[:at[0]]) == "" && slices.Contains(directives, token[1:]) {
				continue
			}
			parsed.tokens = append(parsed.tokens, markerRange{base + at[0], base + at[1]})
			if strings.HasPrefix(token, "@群[") {
				parsed.Group = token[len("@群[") : len(token)-1]
			}
		}
	}
	return parsed
}

// Directory resolves names at publication time. The optional scope further
// restricts model output to the addresses offered in the original input.
type Directory map[string]string

func (d Directory) Name(id string) string {
	for name, mid := range d {
		if mid == id {
			return name
		}
	}
	return ""
}

type Scope interface {
	AllowsMember(string, string, bool) bool
	AllowsGroup(string) bool
}

func (msg Parsed) Resolve(d Directory, history []messaging.Message, snapshot Scope) ([]messaging.Block, []string, error) {
	var blocks []messaging.Block
	var targets []string
	var problem error
	model := snapshot != nil
	add := func(t string) {
		if t != "" {
			blocks = append(blocks, messaging.Block{Type: "text", Text: t})
		}
	}
	last := 0
	for _, pos := range msg.tokens {
		token := msg.text[pos.start:pos.end]
		var b messaging.Block
		if strings.HasPrefix(token, "@群[") {
			group := token[len("@群[") : len(token)-1]
			if !model || !snapshot.AllowsGroup(group) {
				problem = errors.New("跨群发送由群负责人发起")
				continue
			}
			b = messaging.Block{Type: "group", Group: group}
		} else if token[0] == '@' {
			name := token[1:]
			byID := name[0] == '['
			if byID {
				name = d.Name(name[1 : len(name)-1])
				if name == "" {
					problem = fmt.Errorf("无效成员 %s", token)
					continue
				}
			} else if pos.start > 0 && !strings.ContainsAny(msg.text[pos.start-1:pos.start], " \t\n") {
				continue
			}
			a, ok := d[name]
			if !ok {
				problem = fmt.Errorf("未知成员 %s", token)
				continue
			}
			if model && !snapshot.AllowsMember(name, a, byID) {
				problem = fmt.Errorf("成员 %s 不在本轮名单中", token)
				continue
			}
			b = messaging.Block{Type: "mention", MemberID: a}
			if !slices.Contains(targets, name) {
				targets = append(targets, name)
			}
		} else {
			n, _ := strconv.ParseInt(token[3:len(token)-2], 10, 64)
			for _, m := range history {
				if m.Seq == n {
					b = messaging.Block{Type: "reference", MessageID: m.ID}
					break
				}
			}
			if b.Type == "" {
				problem = fmt.Errorf("引用不存在 %s", token)
				continue
			}
		}
		add(msg.text[last:pos.start])
		blocks = append(blocks, b)
		last = pos.end
	}
	add(msg.text[last:])
	return blocks, targets, problem
}
