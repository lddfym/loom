package registry

import (
	"context"
	"strings"
	"testing"
	"time"

	"loom/internal/runtime"
)

func TestOfflineAndLostClient(t *testing.T) {
	e := New("build", "secret")
	e.pickup = 20 * time.Millisecond
	e.silence = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := e.Execute(ctx, runtime.Task{Prompt: "offline"}, runtime.Stream{}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatal(err)
	}
	e.seen = time.Now()
	e.machine = runtime.Machine{Capacity: 1, Harnesses: []runtime.Harness{{Name: "local"}}}
	e.pickup = time.Second
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, runtime.Task{Harness: "local", Prompt: "lost"}, runtime.Stream{})
		done <- err
	}()
	var job runtime.Task
	select {
	case job = <-e.tasks:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if job.Prompt != "lost" {
		t.Fatal(job)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "disconnected") {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.active[job.ID]; ok {
		t.Fatal("lost task still active")
	}
}

func TestSlotsAndDirectoryPrecedence(t *testing.T) {
	e := New("build", "test")
	e.seen = time.Now()
	e.machine = runtime.Machine{Capacity: 3, Harnesses: []runtime.Harness{{Name: "a", Primary: true, Cwd: "base"}, {Name: "b"}}}
	m := e.Machine()
	if _, dir := m.Resolve("", ""); dir != "base" {
		t.Fatal(dir)
	}
	e.ConfigureMachine(runtime.Settings{Cwd: "team", Limit: 2, Limits: map[string]int{"a": 1}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	selected, dir := e.Machine().Resolve("", "")
	first := runtime.Task{ID: "first", Harness: selected.Name, Cwd: dir}
	if err := e.acquire(ctx, first, pending{}); err != nil || first.Cwd != "team" {
		t.Fatal(first, err)
	}
	second := runtime.Task{ID: "second", Harness: "a"}
	done := make(chan error, 1)
	go func() { done <- e.acquire(ctx, second, pending{}) }()
	other := runtime.Task{ID: "other", Harness: "b", Cwd: "agent"}
	if err := e.acquire(ctx, other, pending{}); err != nil || other.Cwd != "agent" {
		t.Fatal(other, err)
	}
	m = e.Machine()
	if m.Used != 2 || m.Limit != 2 || m.Harnesses[0].Used != 1 || m.Harnesses[1].Used != 1 {
		t.Fatal(m)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if err := e.acquire(stopped, runtime.Task{Harness: "b"}, pending{}); err != context.Canceled {
		t.Fatal(err)
	}
	e.mu.Lock()
	delete(e.active, "first")
	e.notify()
	e.mu.Unlock()
	if err := <-done; err != nil || e.Machine().Used != 2 {
		t.Fatal(err)
	}
}

func TestQueuedTargetRemoved(t *testing.T) {
	e := New("build", "secret")
	e.seen = time.Now()
	e.machine = runtime.Machine{Capacity: 1, Harnesses: []runtime.Harness{{Name: "review", Primary: true}}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.acquire(ctx, runtime.Task{ID: "first", Harness: "review"}, pending{}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.acquire(ctx, runtime.Task{ID: "second", Harness: "review"}, pending{}) }()
	e.mu.Lock()
	e.machine.Harnesses = []runtime.Harness{{Name: "build", Primary: true}}
	delete(e.active, "first")
	e.notify()
	e.mu.Unlock()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "review") || e.Machine().Used != 0 {
		t.Fatalf("replaced target: %v", err)
	}
}
