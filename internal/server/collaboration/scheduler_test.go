package collaboration_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"loom/internal/api/resource"
	"loom/internal/server/collaboration"
)

// Exercise both live dispatch and recovery without an HTTP server.
func TestWaitForChildrenAndWakeOwnerOnce(t *testing.T) {
	for _, mode := range []string{"live", "restart", "offline"} {
		t.Run(mode, func(t *testing.T) {
			started := make(chan string, 2)
			release := make(chan struct{}, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			p := &fakeProvider{name: "dev", respond: func(prompt, _ string) string {
				started <- prompt
				select {
				case <-ctx.Done():
				case <-release:
				}
				return "verified"
			}}
			h := newHarness(t, p)

			scheduler := h.eng.Scheduler
			defer scheduler.Close()
			defer close(release)
			remote := &testRuntime{fakeProvider: p}
			if mode == "offline" {
				h.runners[p.name] = remote
			}
			parent := h.newSession(t, p.name)
			child := func(goal string) *collaboration.Session {
				t.Helper()
				s, err := h.eng.NewChild(parent.ID, collaboration.SessionSettings{Goal: goal, Owner: "main"}, "", "")
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			a, b := child("one"), child("two")
			if err := scheduler.UpdateSession(parent.ID, collaboration.SessionSettings{Goal: "collect", Owner: "reviewer", Status: "waiting"}); err != nil {
				t.Fatal(err)
			}
			for _, c := range []*collaboration.Session{a, b} {
				if scheduler.Snapshot(parent.ID) != nil {
					t.Fatal("early wake")
				}
				c.Status = "closed"
				c.Result = c.Goal + " delivered"
				if mode == "restart" && c == b {
					// Crash after closing the child, before notifying its parent.
					if err := h.store.UpdateSession(c.ID, func(s *collaboration.Session) error {
						s.SessionSettings = c.SessionSettings
						s.PendingDelivery = true
						return nil
					}); err != nil {
						t.Fatal(err)
					}
					if err := scheduler.Restore(); err != nil {
						t.Fatal(err)
					}
				} else if err := scheduler.UpdateSession(c.ID, c.SessionSettings); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "offline" {
				saved, err := h.eng.GetSession(parent.ID)
				if err != nil || saved.Status != "waiting" || scheduler.Active(parent.ID) {
					t.Fatal(saved, err)
				}
				remote.machine = resource.Machine{Online: true, Harnesses: []resource.Harness{{Name: "review", QueueLimit: 256, Primary: true}}}
				if err := scheduler.Restore(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case prompt := <-started:
				if !strings.Contains(prompt, "one delivered") || !strings.Contains(prompt, "two delivered") {
					t.Fatal(prompt)
				}
			case <-ctx.Done():
				t.Fatal("owner not woken")
			}
			r := scheduler.Snapshot(parent.ID)
			if r == nil || !r.Active || r.Agents["reviewer"] == nil {
				t.Fatal(r)
			}
			if err := scheduler.Start(parent.ID, "reviewer", "second"); err != nil {
				t.Fatal(err)
			}
			if err := scheduler.UpdateSession(b.ID, b.SessionSettings); err != nil {
				t.Fatal(err)
			}
			if err := scheduler.Restore(); err != nil {
				t.Fatal(err)
			}
			scheduler.Stop(parent.ID)
			// A cancelled turn still waits for the runner to return.
			release <- struct{}{}
			for scheduler.Active(parent.ID) {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(time.Millisecond):
				}
			}
			if err := scheduler.Restore(); err != nil {
				t.Fatal(err)
			}
			log, err := h.eng.Messages(parent.ID)
			if err != nil || len(log) < 3 || log[2].Role != "system" || log[2].Kind != "wake" || scheduler.Active(parent.ID) || len(started) != 0 {
				t.Fatal("missing or duplicate wake", log, err)
			}
		})
	}
}
