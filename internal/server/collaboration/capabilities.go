package collaboration

import (
	"loom/internal/server/knowledge"
)

// Resolve grants before the policy sees any material.
func references(s *Session, c Catalog, profile Agent, query string) (*Experience, []knowledge.Evidence) {
	facts := map[string]string{}
	var experience *Experience
	if s.Goal != "" || s.Business != "" || s.Conditions != "" {
		query += " " + s.Goal
		facts, _ = knowledge.Conditions(s.Conditions)
		if s.Business != "" {
			facts["业务"] = s.Business
			if exp, ok := profile.Experience[s.Business]; ok && knowledge.Applies(exp.Conditions, facts) {
				experience = &exp
			}
		}
	}
	hits := c.Resources.Resolve(query, profile.Knowledge, facts)
	return experience, hits
}
