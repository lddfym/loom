package execution

import (
	"slices"
	"time"
)

// Pool is scoped to one registration. Late events can only release old reservations.
type Pool struct {
	Runtime, Harness string
	Generation       uint64
}

// Window is owned by the collaboration scheduler under its admission lock.
// Only unconfirmed dequeues occupy capacity. Stats never change this set.
type Window struct {
	held    map[string]bool
	waiting []waiter
	limit   int
}
type waiter struct {
	id, session string
	created     time.Time
}

func (q *Window) Reserve(limit int, session string, x Execution) bool {
	q.limit = limit
	if q.held == nil {
		q.held = make(map[string]bool)
	}
	if q.held[x.ID] {
		return true
	}
	pos := slices.IndexFunc(q.waiting, func(w waiter) bool { return w.id == x.ID })
	if pos < 0 {
		pos = len(q.waiting)
		for pos > 0 && q.waiting[pos-1].created.After(*x.CreatedAt) {
			pos--
		}
		q.waiting = slices.Insert(q.waiting, pos, waiter{x.ID, session, *x.CreatedAt})
	}
	if pos != 0 || len(q.held) >= limit {
		return false
	}
	q.waiting = slices.Delete(q.waiting, 0, 1)
	q.held[x.ID] = true
	return true
}

func (q *Window) Remove(id string) {
	if q.held[id] {
		delete(q.held, id)
		return
	}
	q.waiting = slices.DeleteFunc(q.waiting, func(w waiter) bool { return w.id == id })
}
func (q *Window) Empty() bool { return len(q.held) == 0 && len(q.waiting) == 0 }
func (q *Window) Next() string {
	if len(q.waiting) > 0 && len(q.held) < q.limit {
		return q.waiting[0].session
	}
	return ""
}

// Hold restores a known outstanding reservation before admitting new work.
func (q *Window) Hold(id string) {
	if q.held == nil {
		q.held = map[string]bool{}
	}
	q.held[id] = true
}
