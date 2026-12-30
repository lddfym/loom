// Package recent prefers the latest eligible statements.
package recent

import "loom/internal/server/collaboration/member/ai"

type Policy struct{}

func (Policy) ID() string { return "recent/v1" }
func (Policy) Select(_ []ai.Candidate, history []ai.Candidate, limit int) []string {
	var ids []string
	for i := len(history) - 1; i >= 0 && len(ids) < limit; i-- {
		ids = append(ids, history[i].ID)
	}
	return ids
}
