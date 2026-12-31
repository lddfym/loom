// Package owner sends unaddressed local answers to the session owner.
package owner

import "loom/internal/server/collaboration/member/ai"

type Policy struct{}

func (Policy) Description() string { return "本群 AI 的无指定收件人答复交给负责人" }
func (Policy) ID() string          { return "owner/v1" }
func (Policy) Recipients(s ai.Statement) []string {
	if s.Author == s.Owner || s.Owner == "" {
		return nil
	}
	return []string{s.Owner}
}
