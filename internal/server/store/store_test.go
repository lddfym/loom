package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/messaging"
)

func TestSessionLifecycle(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.CreateSession(collaboration.SessionSpec{Title: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "workspaces")); !os.IsNotExist(err) {
		t.Fatal("unexpected project storage")
	}
	got, err := s.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "first" || got.Schema != SchemaVersion || got.Status != "active" || sess.Status != got.Status {
		t.Fatalf("session = %+v", got)
	}
	if err := s.DeleteSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(sess.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestAppendAssignsMonotonicSequence(t *testing.T) {
	s, _ := New(t.TempDir())
	sess, _ := s.CreateSession(collaboration.SessionSpec{})
	for i := 1; i <= 3; i++ {
		m, err := s.AppendMessage(messaging.Message{SessionID: sess.ID, Role: "user", Text: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if m.Seq != int64(i) {
			t.Fatalf("seq = %d, want %d", m.Seq, i)
		}
	}
	msgs, err := s.ListMessages(sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("messages = %d", len(msgs))
	}
	last, _ := s.GetSession(sess.ID)
	if last.LastSeq != 3 {
		t.Fatalf("LastSeq = %d", last.LastSeq)
	}
	tail, _ := s.ListMessages(sess.ID, 2)
	if len(tail) != 2 || tail[0].Seq != 2 {
		t.Fatalf("tail = %+v", tail)
	}
	after, _ := s.MessagesAfter(sess.ID, 1)
	if len(after) != 2 || after[0].Seq != 2 {
		t.Fatalf("after = %+v", after)
	}
}

func TestEventsAndValidation(t *testing.T) {
	s, _ := New(t.TempDir())
	sess, _ := s.CreateSession(collaboration.SessionSpec{})
	if _, err := s.AppendEvent(collaboration.TurnEvent{SessionID: sess.ID, Type: "turn.start"}); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListEvents(sess.ID, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %+v, err = %v", events, err)
	}
	if err := s.DeleteSession("../escape"); err == nil {
		t.Fatal("path traversal id accepted")
	}
	if _, err := s.GetSession("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestPairMarkerAndSchemaFailClosed(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateSession(collaboration.SessionSpec{})
	q, _ := s.CreateSession(collaboration.SessionSpec{})
	err = s.UpdatePair(p.ID, q.ID, func(a, b *collaboration.Session) error { a.Title = "source"; b.Title = "destination"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = New(root); err != nil {
		t.Fatal(err)
	}
	if err = writeJSONAtomic(s.metaPath(q.ID), map[string]int{"schema": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ListSessions(); err == nil {
		t.Fatal("ignored incompatible schema")
	}
	if err = writeJSONAtomic(s.pairMarker(), map[string]string{"source": p.ID, "target": q.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = New(root); err == nil {
		t.Fatal("interrupted pair treated as committed")
	}
}

func TestIncompletePairFreezesSessionWrites(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateSession(collaboration.SessionSpec{})
	if err != nil {
		t.Fatal(err)
	}
	s.incomplete = true
	if _, err := s.CreateSession(collaboration.SessionSpec{}); err == nil {
		t.Error("created a session during unresolved commit")
	}
	if err := s.DeleteSession(a.ID); err == nil {
		t.Error("removed recovery evidence")
	}
	if _, err := s.ListSessions(); err == nil {
		t.Error("listed an unverified workspace")
	}
}

// Terminate a real writer after the marker, destination, or source rename.
// The restart guard must work even when both new files look complete.
func TestInterruptedPair(t *testing.T) {
	if root := os.Getenv("LOOM_TEST_PAIR_ROOT"); root != "" {
		stage, err := strconv.Atoi(os.Getenv("LOOM_TEST_PAIR_STAGE"))
		if err != nil {
			t.Fatal(err)
		}
		s, a, b := pairFixture(t, root)
		calls := 0
		s.replace = func(path string, v any) error {
			if err := writeJSONAtomic(path, v); err != nil {
				return err
			}
			calls++
			if calls == stage {
				os.Exit(77)
			}
			return nil
		}
		t.Fatal(s.UpdatePair(a, b, editPair))
	}
	for _, stage := range []string{"1", "2", "3"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptedPair$")
			cmd.Env = append(os.Environ(), "LOOM_TEST_PAIR_ROOT="+root, "LOOM_TEST_PAIR_STAGE="+stage)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 77 {
				t.Fatalf("writer: %v %s", err, output)
			}
			if _, err = New(root); err == nil {
				t.Fatal("trusted unresolved files on restart")
			}
			var pair map[string]string
			if err := readJSON(filepath.Join(root, "pending-pair.json"), &pair); err != nil || pair["source"] == "" || pair["target"] == "" {
				t.Fatal(pair, err)
			}
		})
	}
}

func pairFixture(t *testing.T, root string) (*Store, string, string) {
	t.Helper()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateSession(collaboration.SessionSpec{Title: "original"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateSession(collaboration.SessionSpec{Title: "original"})
	if err != nil {
		t.Fatal(err)
	}
	return s, a.ID, b.ID
}
func editPair(a, b *collaboration.Session) error { a.Title, b.Title = "sent", "received"; return nil }

func TestPairWriteFailures(t *testing.T) {
	for _, stage := range []int{1, 2, 3, 4} {
		t.Run(strconv.Itoa(stage), func(t *testing.T) {
			root := t.TempDir()
			s, a, b := pairFixture(t, root)
			calls := 0
			failed := errors.New("injected failure")
			s.replace = func(path string, v any) error {
				calls++
				if calls == stage || stage == 4 && calls == 3 {
					return failed
				}
				return writeJSONAtomic(path, v)
			}
			if err := s.UpdatePair(a, b, editPair); !errors.Is(err, failed) {
				t.Fatal(err)
			}
			reopened, err := New(root)
			if stage == 4 {
				if err == nil || !errors.Is(s.DeleteSession(a), errIncomplete) {
					t.Fatal("rollback failure left writable session")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{a, b} {
				v, err := reopened.GetSession(id)
				if err != nil || v.Title != "original" {
					t.Fatal(v, err)
				}
			}
		})
	}
}
