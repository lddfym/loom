package trigger

import (
	"testing"
	"time"
)

func TestAdvance(t *testing.T) {
	now := time.Unix(123, 0)
	list := Schedules{{Active: true, Next: now.Add(-5 * time.Second), Every: 2}, {Active: true, Idle: 1}}
	due, changed := list.Advance(now, false)
	if !changed || len(due) != 1 || !list[0].Next.Equal(now.Add(time.Second)) {
		t.Fatal(list, due)
	}
	list.ResetIdle()
	if due, _ := list.Advance(now.Add(time.Second), true); len(due) != 1 || !list[1].Next.IsZero() {
		t.Fatal(list, due)
	}
	list.Advance(now.Add(time.Second), false)
	if due, _ := list.Advance(now.Add(2*time.Second), false); len(due) != 1 || list[1].Active {
		t.Fatal(list, due)
	}
}
