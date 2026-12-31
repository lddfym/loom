// Package sender selects prior statements by the authors of the current input.
package sender

import "loom/internal/server/collaboration/member/ai"

type Policy struct{}

func (Policy) ID() string { return "same-sender/v1" }
func (Policy) Select(current, history []ai.Candidate, limit int) []string {
	authors := map[string]bool{}
	for _, m := range current {
		if m.Author != "" {
			authors[m.Author] = true
		}
	}
	var result []string
	for i := len(history) - 1; i >= 0 && len(result) < limit; i-- {
		if authors[history[i].Author] {
			result = append(result, history[i].ID)
		}
	}
	return result
}
