package collaboration

import (
	"context"

	"loom/internal/server/collaboration/member/human"
)

// Engine orders commands against member admission. Session mutations finish
// before the scheduler is notified, including when one message fans out.
func (s *Engine) Start(id, agent, text string, artifacts ...string) error {
	return s.Send(id, agent, text, false, artifacts...)
}

func (s *Engine) Send(id, agent, text string, newTurn bool, files ...string) error {
	return s.SubmitDraft(id, human.Draft{Agent: agent, Text: text, NewTurn: newTurn, Artifacts: files})
}

// Post records a human statement without scheduling any recipient.
func (s *Engine) Post(id, text string, files ...string) error {
	return s.SubmitDraft(id, human.Draft{Text: text, Artifacts: files, PublishOnly: true})
}

func (s *Engine) SubmitDraft(id string, draft human.Draft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.submit(s.ctx, id, draft, false)
	return err
}
func (s *Engine) submit(ctx context.Context, id string, in human.Draft, sync bool) (*batch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mid := NewUUID()
	b := &batch{ctx: ctx, sync: sync, session: id, request: mid, done: make(chan struct{})}
	parsed := in.Parse()
	group := parsed.Group
	err := s.store.UpdatePair(id, group, func(p, q *Session) error {
		_, err := p.send(in, parsed, mid, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	if sync {
		s.batches[mid] = b
	}
	if group != "" {
		s.pump(group)
	}
	s.pump(id)
	return b, nil
}

func (s *Engine) change(id string, f func(*Session) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.UpdateSession(id, f); err != nil {
		return err
	}
	if r := s.runs[id]; r != nil {
		if p, err := s.GetSession(id); err == nil {
			for name, xid := range r.blocked {
				for _, x := range p.Executions {
					if x.ID == xid && x.Confirmed {
						delete(r.blocked, name)
					}
				}
			}
		}
	}
	s.pump(id)
	return nil
}
