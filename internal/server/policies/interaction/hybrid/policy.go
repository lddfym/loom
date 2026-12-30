// Package hybrid pairs explicit tool actions with an optional public final answer.
package hybrid

import (
	_ "embed"
	"strings"
	"text/template"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/policies/interaction/standard"
)

//go:embed prompt.tmpl
var prompt string
var instructions = template.Must(template.New("interaction").Option("missingkey=error").Parse(prompt))

type Policy struct{ standard.Policy }

func (Policy) ID() string { return "hybrid/v2" }
func (Policy) SendDescription() string {
	return "Publish a message and optionally deliver it to listed members or one authorized team. Check each delivery decision."
}

func (p Policy) Build(in ai.PromptInput) (ai.Prompt, error) {
	out, err := p.Policy.Build(in)
	if err != nil || !in.Tool {
		return out, err
	}
	var b strings.Builder
	err = instructions.Execute(&b, in.Identity)
	out.System += b.String()
	return out, err
}
func (p Policy) Decode(text string, tool bool) ai.Final {
	if !tool {
		return p.Policy.Decode(text, false)
	}
	if strings.TrimSpace(text) == "[[silent]]" {
		return ai.Final{}
	}
	return ai.Final{Text: text}
}
