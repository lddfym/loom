// Package hybrid pairs explicit tool actions with an optional public final answer.
package hybrid

import (
	_ "embed"
	"strings"
	"text/template"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/policies/interaction/standard"
)

//go:embed prompt.tmpl
var prompt string
var instructions = template.Must(template.New("interaction").Option("missingkey=error").Parse(prompt))

type Policy struct{ standard.Policy }

func (Policy) ID() string { return "hybrid/v2" }

type arguments struct {
	Operation string   `json:"operation_id" jsonschema:"Unique action ID within this run. Reuse only for retries."`
	To        []string `json:"to" jsonschema:"Local member IDs with up to one child team, the parent alone, or [] to post without delivery."`
	Text      string   `json:"text" jsonschema:"Complete literal text sent to every recipient."`
}

func (a *arguments) Command() (ai.Send, error) {
	return ai.Send{Operation: a.Operation, Recipients: a.To, Text: a.Text}, nil
}
func (Policy) SendTool() *ai.SendTool {
	return &ai.SendTool{Description: "Publish a message and optionally deliver it to listed members and up to one authorized child team, or the parent alone. Check each delivery decision.",
		NewArguments: func() ai.SendArguments { return &arguments{} }}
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
	return ai.Final{Draft: member.Literal(text)}
}
