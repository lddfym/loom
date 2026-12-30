package execution

import (
	"loom/internal/api/execution"
	"testing"
)

func initial() (*Execution, protocol.Frame) {
	t := protocol.ExecutionRequest{ID: "r", Harness: "test", Prompt: "first"}
	f := protocol.Input(t)
	return New(f, t), f
}

func add(x *Execution, i int, text string) protocol.Frame {
	return x.Append(protocol.Message("r", "input", i, text, nil), text)
}

func TestInputOrderAndReplay(t *testing.T) {
	x, f := initial()
	if add(x, 2, "gap").ErrorCode != "input_gap" {
		t.Fatal("gap accepted")
	}
	if add(x, 1, "second").State != "preparing" {
		t.Fatal("lost preparing append")
	}
	x.Phase("queued", false)
	if add(x, 1, "second").State != "queued" || add(x, 1, "other").ErrorCode != "input_conflict" {
		t.Fatal("replay")
	}
	x.Phase("running", false)
	if got := x.Take(true); got != "first\nsecond" {
		t.Fatal(got)
	}
	if a := x.Delivery("", "delivered", ""); len(a) != 2 || *a[0].Index != 0 || *a[1].Index != 1 {
		t.Fatal(a)
	}
	add(x, 2, "third")
	add(x, 2, "third")
	add(x, 3, "fourth")
	msg := <-x.Updates()
	if msg.Text != "third" || len(x.Updates()) != 0 {
		t.Fatal("overtook unconfirmed input")
	}
	if got := x.Delivery(msg.ID, "delivered", ""); len(got) != 1 || *got[0].Index != 2 {
		t.Fatal(got)
	}
	if (<-x.Updates()).Text != "fourth" {
		t.Fatal("lost update")
	}
	if *x.Delta("partial").Index != 0 {
		t.Fatal("input index leaked into output")
	}
	receipt, changes := x.Finish(&protocol.Result{Text: "final"}, "", false)
	if len(changes) != 1 || changes[0].State != "unknown" || *changes[0].Index != 3 {
		t.Fatal(changes)
	}
	if got := receipt.Replay(f); len(got) != 2 || !got[1].Terminal() || *got[1].Index != 1 {
		t.Fatal(got)
	}
	f.Snapshot.Model = "other"
	if receipt.Replay(f)[0].ErrorCode != "input_conflict" {
		t.Fatal("changed snapshot accepted")
	}
}

func TestUnsentAppendRejected(t *testing.T) {
	x, _ := initial()
	x.Phase("running", true)
	x.Take(true)
	x.Delivery("", "delivered", "")
	add(x, 1, "one")
	add(x, 2, "two")
	r, changes := x.Finish(nil, "", true)
	if r.End.State != "cancelled" || len(changes) != 2 || changes[0].State != "rejected" || changes[1].State != "rejected" {
		t.Fatal(r, changes)
	}
}

func TestTakeRace(t *testing.T) {
	for range 100 {
		x, _ := initial()
		x.Phase("running", true)
		ready := make(chan string)
		go func() { ready <- x.Take(true) }()
		add(x, 1, "extra")
		got := <-ready
		switch got {
		case "first\nextra":
			if len(x.Updates()) != 0 {
				t.Fatal("double delivery")
			}
		case "first":
			if len(x.Updates()) != 1 || (<-x.Updates()).Text != "extra" {
				t.Fatal("lost delivery")
			}
		default:
			t.Fatal(got)
		}
	}
}
