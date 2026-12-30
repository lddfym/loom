// Package human converts editor input into ordered content and recipients.
package human

import (
	"errors"
	"strings"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/messaging"
)

type Draft struct {
	Text, Agent string
	PublishOnly bool
	Artifacts   []string
}

func Compose(in Draft, newTurn bool, fallback string, d member.Directory, history []messaging.Message) (member.Outgoing, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return member.Outgoing{}, errors.New("消息为空")
	}
	blocks, names, err := member.Parse(text).Resolve(d, history, nil)
	if err != nil {
		return member.Outgoing{}, err
	}
	if in.PublishOnly {
		names = nil
	} else if len(names) == 0 {
		name := in.Agent
		if name == "" {
			name = fallback
		}
		if d[name] == "" {
			return member.Outgoing{}, errors.New("未知成员")
		}
		names = []string{name}
	}
	for _, id := range in.Artifacts {
		blocks = append(blocks, messaging.Block{Type: "artifact", Artifact: id})
	}
	out := member.Outgoing{Message: messaging.Message{Role: "user", Kind: "prompt", Text: text, Content: blocks}, NewTurn: newTurn}
	for _, name := range names {
		out.Recipients = append(out.Recipients, d[name])
	}
	return out, nil
}
