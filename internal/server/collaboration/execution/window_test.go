package execution

import (
	"testing"
	"time"
)

func TestReservationOrderAndConnectionIsolation(t *testing.T) {
	var old, next Window
	now := time.Now()
	entry := func(id string, n int) Execution {
		ts := now.Add(time.Duration(n))
		return Execution{ID: id, CreatedAt: &ts}
	}
	if !old.Reserve(1, "a", entry("a", 0)) || old.Reserve(1, "c", entry("c", 2)) || old.Reserve(1, "b", entry("b", 1)) {
		t.Fatal("exceeded limit")
	}
	if !next.Reserve(1, "x", entry("x", 3)) {
		t.Fatal("stale capacity")
	}
	old.Remove("a")
	old.Remove("a")
	if old.Next() != "b" || old.Reserve(1, "c", entry("c", 2)) || next.Reserve(1, "y", entry("y", 4)) {
		t.Fatal("bypassed earlier waiter or stale release")
	}
	old.Remove("b")
	if old.Next() != "c" || !old.Reserve(1, "c", entry("c", 2)) {
		t.Fatal("cancelled waiter blocked queue")
	}
	old.Remove("c")
	if !old.Empty() {
		t.Fatal("leaked queue")
	}
}
