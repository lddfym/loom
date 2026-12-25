package collaboration

import (
	"errors"

	"loom/internal/server/collaboration/execution"
)

func (s *Scheduler) Withdraw(id, mid string) error {
	if mid == "" {
		return errors.New("请选择消息")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.Engine.store.UpdateSession(id, func(sess *Session) error {
		if err := execution.Withdrawable(sess.Executions, mid); err != nil {
			return err
		}
		for i := range sess.Executions {
			x := &sess.Executions[i]
			if x.MessageID == mid && x.Kind == "prompt" && x.State != "withdrawn" {
				x.Withdraw()
			}
		}
		return nil
	})
	if err != nil {
		s.pump(id)
		return err
	}
	if r := s.runs[id]; r != nil {
		for _, w := range r.items {
			if w.MessageID == mid && w.Kind == "prompt" {
				w.Withdraw()
			}
		}
	}
	s.pump(id)
	return nil
}
