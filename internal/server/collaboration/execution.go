package collaboration

import (
	"context"
	"errors"
	"strings"
	"time"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member/ai/execution"
)

func now() *time.Time { t := time.Now().UTC(); return &t }

type batch struct {
	ctx              context.Context
	done             chan struct{}
	sync             bool
	session, request string
	primary          *TurnResult
	replies          []Delegation
	err              error
}

type work struct {
	operations map[string]operation
	grant      string
	grantCtx   context.Context
	routingErr error
	execution.Execution
	thread          Thread
	reservation     string
	pool            execution.Pool
	session         string
	batch           *batch
	cancel          context.CancelCauseFunc
	steer           chan protocol.Supplement
	renderingAppend bool
	canSteer        bool
	text            strings.Builder
}

func (s *Scheduler) save(w *work) error {
	return s.workspace.store.UpdateSession(w.session, func(p *Session) error { return p.record(w.Execution) })
}

func (p *Session) recordOutstanding(x execution.Execution) error {
	if err := p.record(x); err != nil {
		return err
	}
	if x.State == "unknown" {
		for i := range p.Deliveries {
			d := &p.Deliveries[i]
			if d.Attempt == x.ID && d.State == "submitted" {
				d.State = "unknown"
			}
		}
	}
	return nil
}

func (p *Session) record(x execution.Execution) error {
	for i, input := range x.Inputs {
		for _, mid := range input.MessageIDs {
			d := p.Delivery(mid, x.MemberID)
			if d == nil {
				return errors.New("投递不存在")
			}
			d.Attempt = x.ID
			d.Index = i
			d.State = input.State
		}
	}
	for i, v := range p.Executions {
		if v.ID == x.ID {
			p.Executions[i] = x
			return nil
		}
	}
	if x.ID == "" || x.SubmittedAt == nil {
		return errors.New("未提交的执行")
	}
	if x.Selection != nil {
		if p.Closed() || p.Used >= p.Budget {
			return errors.New("会话未开放自主调用或已用完预算")
		}
		p.Used++
	}
	p.Executions = append(p.Executions, x)
	return nil
}
func (s *Scheduler) stream(w *work) protocol.Stream {
	return protocol.Stream{Steer: w.steer,
		// The following queued, running or terminal transition persists the path.
		OnWorkspace: func(dir string) {
			s.mu.Lock()
			w.ResolvedCwd = dir
			s.mu.Unlock()
		},
		OnState: func(state string, canSteer bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if (w.State == "submitted" || w.State == "preparing") && (state == "queued" || state == "preparing") {
				w.State = state

				if err := s.save(w); err != nil {
					w.cancel(err)
				}
			}
			if state == "queued" || state == "preparing" {
				w.canSteer = w.State == state
			}
			if state == "running" {
				if err := s.markRunning(w); err != nil {
					w.cancel(err)
					return
				}
				w.canSteer = w.State == "running" && canSteer
			}
			if w.canSteer {
				s.pump(w.session)
			}
		},
		OnText: func(text string) { s.mu.Lock(); w.text.WriteString(text); s.mu.Unlock() },
	}
}

func (s *Scheduler) Interrupt(id, xid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r != nil {
		for _, w := range r.items {
			if w.ID != xid {
				continue
			}
			if w.State != "cancelling" {
				s.stopWork(w)
				s.pump(id)
			}
			return nil
		}
		for _, blocked := range r.blocked {
			if blocked == xid && blocked != "" {
				var provider string
				err := s.workspace.store.UpdateSession(id, func(sess *Session) error {
					for i, x := range sess.Executions {
						if x.ID == xid && x.Config != nil && x.FinishedAt == nil && !x.Confirmed {
							sess.Executions[i].StopRequested = true
							provider = x.Config.Provider
							return nil
						}
					}
					return errors.New("执行不可停止")
				})
				if err == nil {
					if target, ok := s.workspace.providers[provider].(interface{ StopExecution(string) }); ok {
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

// Resource admission and native delivery are separate facts.
func (s *Scheduler) markRunning(w *work) error {
	if w.StartedAt != nil {
		return nil
	}
	s.release(w)
	if w.State != "cancelling" {
		w.State = "running"
	}
	w.StartedAt = now()
	return s.save(w)
}
