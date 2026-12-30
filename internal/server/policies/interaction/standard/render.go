package standard

import (
	"fmt"
	"strings"

	"loom/internal/server/collaboration/member/ai"
)

func (Policy) Render(data ai.PromptData) string {
	if data.Task != "" {
		return data.Task
	}
	var lines []string
	if data.Origin != "" {
		lines = append(lines, "[Project "+data.Origin+"] You represent your team here. Quoted numbers belong to this project only. Your default publication is internal. Address the project explicitly to report back.")
	}
	for _, m := range data.Recent {
		lines = append(lines, fmt.Sprintf("[群历史 #%d] %s", m.Seq, m.Text))
	}
	for _, m := range data.References {
		lines = append(lines, fmt.Sprintf("[引用 #%d] %s", m.Seq, m.Text))
	}
	for _, m := range data.Messages {
		text := m.Text
		if m.Role == "assistant" {
			text = "Message from @" + m.Agent + ": " + text
		}
		if len(data.Messages) > 1 {
			text = fmt.Sprintf("[#%d] %s", m.Seq, text)
		}
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n\n")
}
