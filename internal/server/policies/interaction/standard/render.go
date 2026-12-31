package standard

import (
	"fmt"
	"strings"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/messaging"
)

func (Policy) Render(data ai.PromptData) []protocol.Block {
	var parts []protocol.Block
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			parts = append(parts, protocol.Block{Type: "text", Text: b.String()})
			b.Reset()
		}
	}
	file := func(id string) {
		flush()
		parts = append(parts, protocol.Block{Type: "artifact", Artifact: id})
	}
	if data.Task != "" {
		b.WriteString(data.Task)
		for _, group := range [][]messaging.Message{data.References, data.Messages} {
			for _, m := range group {
				for _, id := range m.Artifacts() {
					file(id)
				}
			}
		}
		flush()
		return parts
	}
	line := func() {
		if len(parts) > 0 || b.Len() > 0 {
			b.WriteString("\n\n")
		}
	}
	message := func(m messaging.Message) {
		if len(m.Artifacts()) == 0 {
			b.WriteString(m.Text)
			return
		}
		for _, block := range m.Content {
			if block.Type == "artifact" {
				file(block.Artifact)
			} else {
				b.WriteString(block.Text)
			}
		}
	}
	if data.Origin != "" {
		b.WriteString("[Project " + data.Origin + "] You represent your team here. Quoted numbers belong to this project only. Your default publication is internal. Address the project explicitly to report back.")
	}
	for _, m := range data.Recent {
		line()
		fmt.Fprintf(&b, "[群历史 #%d] %s", m.Seq, m.Text)
	}
	for _, m := range data.References {
		line()
		fmt.Fprintf(&b, "[引用 #%d] ", m.Seq)
		message(m)
	}
	for _, m := range data.Messages {
		line()
		if len(data.Messages) > 1 {
			fmt.Fprintf(&b, "[#%d] ", m.Seq)
		}
		if m.Role == "assistant" {
			b.WriteString("Message from @" + m.Agent + ": ")
		}
		message(m)
	}
	flush()
	return parts
}
