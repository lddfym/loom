package collaboration

import "context"

// Engine orders commands against member admission. Session mutations finish
// before the scheduler is notified, including when one message fans out.
type submission struct {
	PublishOnly     bool
	Artifacts       []string
	ID, Text, Agent string
	NewTurn         bool
}

func (s *Engine) Start(id, agent, text string, artifacts ...string) error {
	return s.Send(id, agent, text, false, artifacts...)
}

func (s *Engine) Send(id, agent, text string, newTurn bool, files ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.submit(s.ctx, submission{ID: id, Agent: agent, Text: text, NewTurn: newTurn, Artifacts: files}, false)
	return err
}

// Post records a human statement without scheduling any recipient.
func (s *Engine) Post(id, text string, files ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.submit(s.ctx, submission{ID: id, Text: text, Artifacts: files, PublishOnly: true}, false)
	return err
}
func (s *Engine) submit(ctx context.Context, in submission, sync bool) (*batch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mid := NewUUID()
	b := &batch{ctx: ctx, sync: sync, done: make(chan struct{})}
	err := s.store.UpdateSession(in.ID, func(p *Session) error {
		_, err := p.send(in, mid)
		if err != nil {
			return err
		}
		for _, d := range p.Deliveries {
			if d.MessageID == mid && d.State == "pending" {
				b.count++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if b.count == 0 {
		close(b.done)
	} else if sync {
		s.batches[mid] = b
	}
	s.pump(in.ID)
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
