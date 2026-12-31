// Package human converts editor input into ordered content and recipients.
package human

import (
	"errors"
	"strings"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/messaging"
)

type Draft struct {
	NewTurn bool
	// A picked name must still resolve to the same member at publication.
	Mentions    map[string]string
	Text, Agent string
	PublishOnly bool
	Artifacts   []string
}

func (in Draft) Parse() member.Draft { return member.Parse(strings.TrimSpace(in.Text)) }

func (in Draft) Compose(parsed member.Draft, fallback string, d member.Directory, history []messaging.Message) (member.Outgoing, error) {
	text := parsed.Text()
	if text == "" {
		return member.Outgoing{}, errors.New("消息为空")
	}
	blocks, names, err := parsed.Resolve(d, history, nil, in.Artifacts)
	if err != nil {
		return member.Outgoing{}, err
	}
	for _, name := range names {
		if id, selected := in.Mentions[name]; selected && id != d[name] {
			return member.Outgoing{}, errors.New("收件人身份已变化，请重新选择")
		}
	}
	if in.PublishOnly {
		if parsed.Group != "" {
			return member.Outgoing{}, errors.New("仅发表时请移除团队地址")
		}
		names = nil
	} else if len(names) == 0 && parsed.Group == "" {
		name := in.Agent
		if name == "" {
			name = fallback
		}
		if d[name] == "" {
			return member.Outgoing{}, errors.New("未知成员")
		}
		names = []string{name}
	}
	out := member.Outgoing{Group: parsed.Group, Message: messaging.Message{Role: "user", Kind: "prompt", Text: text, Content: blocks}, NewTurn: in.NewTurn}
	for _, name := range names {
		out.Recipients = append(out.Recipients, d[name])
	}
	return out, nil
}
