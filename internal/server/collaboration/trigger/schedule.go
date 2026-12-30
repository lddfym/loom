package trigger

import "time"

type Schedule struct {
	ID      string    `json:"id"`
	Creator string    `json:"creator_member_id"`
	Target  string    `json:"member_id"`
	Text    string    `json:"text"`
	Next    time.Time `json:"next"`
	Every   int       `json:"interval_seconds"`
	Idle    int       `json:"idle_seconds"`
	Active  bool      `json:"active"`
}

type Schedules []Schedule

// A short job can start and finish between clock ticks.
func (list Schedules) ResetIdle() {
	for i := range list {
		t := &list[i]
		if t.Active && t.Idle > 0 {
			t.Next = time.Time{}
		}
	}
}

// Advance returns at most one firing for each due schedule. Commit the updated
// deadlines and resulting publications in the same business transaction.
func (list Schedules) Advance(at time.Time, busy bool) ([]Schedule, bool) {
	changed := false
	var fire []Schedule
	for i, t := range list {
		if !t.Active {
			continue
		}
		if t.Idle > 0 {
			if busy {
				if !t.Next.IsZero() {
					list[i].Next = time.Time{}
					changed = true
				}
				continue
			}
			if t.Next.IsZero() {
				list[i].Next = at.Add(time.Duration(t.Idle) * time.Second)
				changed = true
				continue
			}
		}
		if t.Next.After(at) {
			continue
		}
		fire = append(fire, t)
		changed = true
		if t.Every > 0 {
			step := time.Duration(t.Every) * time.Second
			list[i].Next = t.Next.Add((at.Sub(t.Next)/step + 1) * step)
		} else {
			list[i].Active = false
		}
	}

	return fire, changed
}
