package collaboration

import (
	"context"
	"errors"
	"strings"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/execution"
)

func now() *time.Time { t := time.Now().UTC(); return &t }

type batch struct {
	ctx              context.Context
	done             chan struct{}
	sync             bool
	count, remaining int
	primary          *TurnResult
	replies          []Delegation
	err              error
}

type work struct {
	execution.Execution
	pool     execution.Pool
	session  string
	batch    *batch
	cancel   context.CancelCauseFunc
	steer    chan protocol.Supplement
	canSteer bool
	text     strings.Builder
}

func (s *Scheduler) enqueue(id, request, parent, original string, jobs []execution.Assignment, b *batch) error {
	if len(jobs) == 0 {
		return nil
	}
	var items []*work
	for _, j := range jobs {
		mid := request
		if parent != "" {
			mid = NewUUID()
			j.Links = []execution.Link{{ExecutionID: parent, SessionID: id, Relation: "delegate"}}
		}
		x := execution.Execution{ID: NewUUID(), MessageID: mid, RequestID: request,
			Assignment: j, CreatedAt: now(), State: "pending"}
		if parent == "" && j.Kind == "prompt" && j.Primary && original != j.Input {
			x.Original = original
		}
		items = append(items, &work{Execution: x, session: id, batch: b})
	}
	err := s.Engine.store.UpdateSession(id, func(sess *Session) error {
		// Persist the wake and the exit from waiting in one metadata write.
		if jobs[0].Kind == "wake" {
			if sess.Status != "waiting" {
				return errors.New("会话已退出等待")
			}
			sess.Status = "active"
		}
		for _, w := range items {
			sess.Executions = append(sess.Executions, w.Execution)
		}
		return nil
	})
	if err != nil {
		return err
	}
	r := s.runs[id]
	if r == nil {
		r = &Run{Agents: map[string]*Progress{}, blocked: map[string]string{}}
		s.runs[id] = r
	}
	if !r.Active {
		r.Error = ""
	}
	r.items = append(r.items, items...)
	b.count += len(items)
	r.Active = true
	return nil
}

func (s *Scheduler) save(w *work) error {
	return s.Engine.store.UpdateSession(w.session, func(sess *Session) error {
		for i := len(sess.Executions) - 1; i >= 0; i-- {
			if sess.Executions[i].ID == w.ID {
				sess.Executions[i] = w.Execution
				return nil
			}
		}
		return errors.New("执行记录不存在")
	})
}

func (s *Scheduler) stream(w *work) protocol.Stream {
	return protocol.Stream{Steer: w.steer,
		OnState: func(state string, canSteer bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if (w.State == "submitted" || w.State == "preparing") && (state == "queued" || state == "preparing") {
				w.State = state

				if err := s.save(w); err != nil {
					w.cancel(err)
				}
			}
			if state == "running" {
				w.canSteer = w.State == "running" && canSteer
			}
		},
		OnText: func(text string) { s.mu.Lock(); w.text.WriteString(text); s.mu.Unlock() },
	}
}

func (s *Scheduler) Control(id, xid, text string, interrupt bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r != nil {
		for _, w := range r.items {
			if w.ID != xid {
				continue
			}
			if interrupt {
				if w.State == "withdrawn" || w.State == "cancelling" {
					return nil
				}
				s.stopWork(w)
				s.pump(id)
				return nil
			}
			if !w.canSteer || w.State != "running" {
				return errors.New("当前执行不支持插话")
			}
			if w.Pending != "" {
				return errors.New("上条插话尚未送达")
			}
			if text == "" || len(text) > 16384 {
				return errors.New("补充内容为空或过长")
			}
			w.Pending = text
			w.PendingID = NewUUID()
			if err := s.save(w); err != nil {
				w.Pending = ""
				w.PendingID = ""
				return err
			}
			w.steer <- protocol.Supplement{ID: w.PendingID, Text: text}
			return nil
		}
	}
	if interrupt && r != nil {
		for _, blocked := range r.blocked {
			if blocked == xid && blocked != "" {
				var provider string
				err := s.Engine.store.UpdateSession(id, func(sess *Session) error {
					for i, x := range sess.Executions {
						if x.ID == xid && x.Config != nil && x.State == "unknown" {
							sess.Executions[i].StopRequested = true
							provider = x.Config.Provider
							return nil
						}
					}
					return errors.New("执行不可停止")
				})
				if err == nil {
					if target, ok := s.Engine.providers[provider].(interface{ StopExecution(string) }); ok {
						target.StopExecution(xid)
					}
				}
				return err
			}
		}
	}
	return errors.New("指定执行已结束或不存在")
}

func (s *Scheduler) stopWork(w *work) {
	if w.State == "withdrawn" {
		return
	}
	w.StopRequested = true
	w.State = "cancelling"
	w.canSteer = false
	if w.cancel != nil {
		if err := s.save(w); err != nil {
			s.runs[w.session].Error = err.Error()
		}
		w.cancel(context.Canceled)
	}
}
