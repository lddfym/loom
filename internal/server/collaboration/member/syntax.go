package member

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Resolve addresses and references once. Only explicit, unquoted tokens in
// ordinary text are actionable. The original text remains available for display.
var marker = regexp.MustCompile("@群\\[[a-f0-9-]+\\]|`[^`]*`|@\\[[a-zA-Z0-9_-]+\\]|@[-_\\pL\\pN]+|\\[\\[(?:#[0-9]+(?::[0-9]+:[0-9]+:[0-9]+)?|file:[0-9]+)\\]\\]")

// Determine the transaction's group from the exact same unquoted tokens
// used to resolve members and references in the transaction.
func Parse(text string, directives ...string) Draft {
	var parsed Draft
	last := 0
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
			start := base + at[0]
			if token[0] == '@' && !strings.HasPrefix(token, "@[") && !strings.HasPrefix(token, "@群[") && start > 0 && !strings.ContainsAny(text[start-1:start], " \t\n") {
				continue
			}
			if last < start {
				parsed.Parts = append(parsed.Parts, Part{Text: text[last:start]})
			}
			last = base + at[1]
			part := Part{Text: token}
			switch {
			case strings.HasPrefix(token, "[[file:"):
				n, err := strconv.Atoi(token[7 : len(token)-2])
				if err != nil || n == 0 {
					parsed.Invalid = fmt.Errorf("附件位置无效 %s", token)
				} else {
					part.File = n
				}
			case strings.HasPrefix(token, "@群["):
				part.Group = token[len("@群[") : len(token)-1]
				parsed.Group = part.Group
			case token[0] == '@':
				if token[1] == '[' {
					part.Mention.ID = token[2 : len(token)-1]
				} else {
					part.Mention.Name = token[1:]
				}
				parsed.Recipients = append(parsed.Recipients, part.Mention)
			default:
				fields := strings.Split(token[3:len(token)-2], ":")
				ref := &Reference{}
				ref.Seq, _ = strconv.ParseInt(fields[0], 10, 64)
				if len(fields) > 1 {
					for i, field := range []*int{&ref.Block, &ref.Start, &ref.End} {
						var err error
						*field, err = strconv.Atoi(fields[i+1])
						if err != nil {
							parsed.Invalid = fmt.Errorf("引用选区无效 %s", token)
						}
					}
					if ref.End == 0 {
						parsed.Invalid = fmt.Errorf("引用选区不能为空")
					}
				}
				part.Reference = ref
			}
			parsed.Parts = append(parsed.Parts, part)
		}
	}
	if last < len(text) {
		parsed.Parts = append(parsed.Parts, Part{Text: text[last:]})
	}
	return parsed
}
