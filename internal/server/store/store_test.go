package store

import (
	"errors"
	"os"
	"path/filepath"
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
