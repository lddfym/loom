package scheduler

import (
	"time"

	"loom/internal/runtime/harness"
)

// All three terms are durations. A cold pool has no reusable processes.
func (p *Pool) next(now time.Time) (int, int) {
	if len(p.queue) == 0 || len(p.active)+p.closing >= p.limit {
		return -1, -1
	}
	s := min(p.startup, 5*time.Second)
	keep := make([]time.Duration, len(p.idle))
	best, index := -1, -1
	var score time.Duration
	for i, x := range p.queue {
		hit := -1
		value := now.Sub(x.queued) + time.Duration(x.bypassed)*time.Second
		for k, proc := range p.idle {
			if proc.Matches(x.run.Request) {
				hit = k
				value += s
				keep[k] = max(keep[k], value+1)
				break
			}
		}
		if best < 0 || value > score {
			best, index, score = i, hit, value
		}
	}
	for _, x := range p.queue[:best] {
		if x.lastBypass != now {
			x.bypassed++
			x.lastBypass = now
		}
	}
	if index < 0 && p.size() >= p.limit {
		index = harness.Evict(keep)

	}
	return best, index
}
