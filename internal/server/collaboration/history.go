package collaboration

import (
	"slices"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/messaging"
)

// Rebuild in member consumption order. A redelivery of an old statement may
// have followed a newer one. Include only dependencies of delivered inputs
// and the member's own posts, never an entire project's history.
func (e *Workspace) memberHistory(p *Session, agent string) ([]ai.HistoryEntry, error) {
	a := p.Agents[agent]
	var project *Session
	if p.ParentID != "" && agent == p.coordinator() {
		var err error
		project, err = e.GetSession(p.ParentID)
		if err != nil {
			return nil, err
		}
	}
	entries := map[string]ai.HistoryEntry{}
	sent := map[string][]messaging.Message{}
	for _, s := range []*Session{p, project} {
		if s == nil {
			continue
		}
		for _, d := range s.Deliveries {
			entry := entries[d.MessageID]
			entry.Deliveries = append(entry.Deliveries, d)
			entries[d.MessageID] = entry
		}
		for _, v := range s.Approvals {
			entry := entries[v.MessageID]
			entry.Approval = &v
			entries[v.MessageID] = entry
		}
	}
	for _, m := range p.History {
		if m.ExecutionID != "" {
			sent[m.ExecutionID] = append(sent[m.ExecutionID], m)
		}
	}
	if project != nil {
		for _, post := range p.ProjectPosts {
			if m := project.Message(post.MessageID); m != nil {
				sent[post.ExecutionID] = append(sent[post.ExecutionID], *m)
			}
		}
	}
	seen := map[string]bool{}
	var out []ai.HistoryEntry
	add := func(m messaging.Message, reference bool) {
		key := m.ID
		if reference {
			key += "\x00" + m.Text
		}
		if seen[key] || seen[m.ID] {
			return
		}
		seen[key] = true
		entry := entries[m.ID]
		entry.Message = m
		entry.Reference = reference
		if m.SessionID != p.ID {
			entry.Origin = m.SessionID
		}
		out = append(out, entry)
	}
	for i, x := range p.Executions {
		transferred := agent == p.coordinator() && p.Handoff[x.ID]
		if !transferred && (x.MemberID != a.ID || x.Epoch != a.Epoch) {
			continue
		}
		origin := p
		if x.Origin != "" {
			if project == nil || x.Origin != project.ID || (!transferred && i < p.OwnerSince) {
				continue
			}
			origin = project
		}
		for _, input := range x.Inputs {
			if input.State != "delivered" {
				continue
			}
			data, err := ai.SelectContext(&origin.Ledger, input.MessageIDs, ai.Background{})
			if err != nil {
				return nil, err
			}
			for _, m := range data.References {
				add(m, true)
			}
			for _, m := range data.Messages {
				add(m, false)
			}
		}
		posts := sent[x.ID]
		slices.SortStableFunc(posts, func(a, b messaging.Message) int { return a.Ts.Compare(b.Ts) })
		for _, m := range posts {
			if m.SessionID == p.ID || transferred || i >= p.OwnerSince {
				add(m, false)
			}
		}
	}
	return out, nil
}
