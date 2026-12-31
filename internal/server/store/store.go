// Package store persists sessions in plain local files.
//
// History and delivery state share a single atomically
// replaced JSON file. One Loom process owns the session files.
package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/knowledge"
)

// SchemaVersion is bumped whenever meta.json changes shape incompatibly.
const SchemaVersion = 3

// ErrNotFound is returned when a session does not exist.
var ErrNotFound = errors.New("session not found")

var errIncomplete = errors.New("跨群写入未完成，请核对文件")

// Store owns the Loom data directory.
type Store struct {
	root     string
	sessions string

	mu         sync.Mutex
	incomplete bool
	replace    func(string, any) error
}

// New ensures the directory tree exists.
func New(root string) (*Store, error) {
	s := &Store{
		root:     root,
		replace:  writeJSONAtomic,
		sessions: filepath.Join(root, "sessions"),
	}
	if err := os.MkdirAll(s.sessions, 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.pairMarker()); err == nil {
		return nil, errors.New("检测到未完成的跨群提交，请先核对 pending-pair.json 中的两个会话")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}
func (s *Store) pairMarker() string { return filepath.Join(s.root, "pending-pair.json") }

// Root is the Loom home.
func (s *Store) Root() string { return s.root }

// CreateSession creates a session directory and meta.json.
func (s *Store) CreateSession(in collaboration.SessionSpec) (*collaboration.Session, error) {
	id := collaboration.NewUUID()
	now := time.Now().UTC()
	sess := &collaboration.Session{
		ParentID:  in.ParentID,
		Settings:  in.Settings,
		MaxAgents: in.Limit,
		ID:        id,
		Title:     strings.TrimSpace(in.Title),

		DefaultAgent: in.DefaultAgent,
		Agents:       in.Members,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	sess.HumanID = sess.NewMemberID()
	for name, member := range sess.Agents {
		member.ID = sess.NewMemberID()
		member.Epoch = 1
		member.ClearedThrough = nil
		member.Offline = false
		member.OfflineAt = nil
		sess.Agents[name] = member
	}
	sess.Policy = session.DefaultPolicy()
	normalize(sess)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.incomplete {
		return nil, errIncomplete
	}
	if err := s.saveLocked(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

func (s *Store) sessionDir(id string) string { return filepath.Join(s.sessions, id) }

func (s *Store) metaPath(id string) string { return filepath.Join(s.sessionDir(id), "meta.json") }

// GetSession loads and normalizes one session.
func (s *Store) GetSession(id string) (*collaboration.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSession(id)
}
func (s *Store) loadSession(id string) (*collaboration.Session, error) {
	if s.incomplete {
		return nil, errIncomplete
	}
	if !validID(id) {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	var sess collaboration.Session
	if err := readJSON(s.metaPath(id), &sess); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if sess.Schema != SchemaVersion {
		return nil, fmt.Errorf("session %s has schema %d, expected %d. Start with a fresh server home", id, sess.Schema, SchemaVersion)
	}
	if sess.ID != id {
		return nil, fmt.Errorf("session identity mismatch in %s", id)
	}
	normalize(&sess)
	return &sess, nil
}

func normalize(s *collaboration.Session) {
	if s.Status == "" {
		s.Status = "active"
	}
	if s.DefaultAgent == "" {
		s.DefaultAgent = "main"
	}
	if s.Threads == nil {
		s.Threads = map[string]collaboration.Thread{}
	}
	if s.Agents == nil {
		s.Agents = map[string]ai.Binding{}
	}
	if s.Schema == 0 {
		s.Schema = SchemaVersion
	}

}

// Updates always merge into the latest session under the store lock.
func (s *Store) saveLocked(sess *collaboration.Session) error {
	sess.UpdatedAt = time.Now().UTC()
	return s.replace(s.metaPath(sess.ID), sess)
}

// Exists reports whether the session directory holds a meta.json.
func (s *Store) Exists(id string) bool {
	if !validID(id) {
		return false
	}
	_, err := os.Stat(s.metaPath(id))
	return err == nil
}

// ListSessions returns sessions newest-updated first.
func (s *Store) ListSessions() ([]*collaboration.Session, error) {
	// Read both sides of a cross-session transaction at one commit boundary.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.incomplete {
		return nil, errIncomplete
	}
	entries, err := os.ReadDir(s.sessions)
	if err != nil {
		return nil, err
	}
	out := make([]*collaboration.Session, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if !validID(e.Name()) {
			continue
		}
		sess, err := s.loadSession(e.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// DeleteSession removes the session directory. Workspace cleanup is the
// caller's responsibility (a project cwd must never be deleted implicitly).
func (s *Store) DeleteSession(id string) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id %q", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.incomplete {
		return errIncomplete
	}
	if _, err := os.Stat(s.sessionDir(id)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	return os.RemoveAll(s.sessionDir(id))
}

// Publish the transcript and its indexes by replacing one session snapshot.
func (s *Store) AppendMessage(m messaging.Message) (*messaging.Message, error) {
	err := s.UpdateSession(m.SessionID, func(sess *collaboration.Session) error {
		if m.ID != "" {
			for _, old := range sess.History {
				if old.ID == m.ID {
					m = old
					return nil
				}
			}
		}
		m = sess.Publish(m)
		return nil
	})
	return &m, err
}
func (s *Store) ListMessages(id string, limit int) ([]messaging.Message, error) {
	sess, err := s.GetSession(id)
	if err != nil {
		return nil, err
	}
	out := sess.History
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// MessagesAfter returns messages with Seq > seq.
func (s *Store) MessagesAfter(sessionID string, seq int64) ([]messaging.Message, error) {
	all, err := s.ListMessages(sessionID, 0)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, m := range all {
		if m.Seq > seq {
			out = append(out, m)
		}
	}
	return out, nil
}

// AppendEvent appends one audit event to events.jsonl.
func (s *Store) AppendEvent(e collaboration.TurnEvent) (*collaboration.TurnEvent, error) {
	if e.SessionID == "" {
		return nil, errors.New("append event: empty session id")
	}
	if e.ID == "" {
		e.ID = collaboration.NewUUID()
	}
	if e.Ts.IsZero() {
		e.Ts = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.incomplete {
		return nil, errIncomplete
	}
	if !s.Exists(e.SessionID) {
		return nil, ErrNotFound
	}
	if err := appendJSONL(filepath.Join(s.sessionDir(e.SessionID), "events.jsonl"), e); err != nil {
		return nil, err
	}
	return &e, nil
}

// ListEvents returns audit events in order (all, or the last limit).
func (s *Store) ListEvents(sessionID string, limit int) ([]collaboration.TurnEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Exists(sessionID) {
		return nil, ErrNotFound
	}
	f, err := os.Open(filepath.Join(s.sessionDir(sessionID), "events.jsonl"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []collaboration.TurnEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var e collaboration.TurnEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, sc.Err()
}

func appendJSONL(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func validID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

// SaveThread merges one worker's cursor without overwriting concurrent peers.
func (s *Store) SaveThread(id string, th collaboration.Thread, title string) error {
	return s.UpdateSession(id, func(sess *collaboration.Session) error {
		if sess.Title == "" {
			sess.Title = title
		}
		th.UpdatedAt = time.Now().UTC()
		sess.Threads[collaboration.ThreadKey(th.Agent, th.Provider)] = th
		return nil
	})
}

// UpdateSession merges a change into the latest state, including while
// other agents are appending messages or advancing their threads.
func (s *Store) UpdateSession(id string, change func(*collaboration.Session) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.loadSession(id)
	if err != nil {
		return err
	}
	if err = change(sess); err != nil {
		return err
	}
	return s.saveLocked(sess)
}

// UpdatePair serializes owner changes and cross-group delivery. Commit the
// destination first. An unresolved marker prevents automatic replay.
func (s *Store) UpdatePair(id, target string, change func(*collaboration.Session, *collaboration.Session) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.loadSession(id)
	if err != nil {
		return err
	}
	var q *collaboration.Session
	var before []byte
	if target != "" && target != id && validID(target) {
		q, err = s.loadSession(target)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if q != nil {
			before, err = json.Marshal(q)
			if err != nil {
				return err
			}
		}
	}
	if err = change(p, q); err != nil {
		return err
	}
	changed := false
	if q != nil {
		after, err := json.Marshal(q)
		if err != nil {
			return err
		}
		changed = string(after) != string(before)
		if changed {
			// A small intent marker detects an interrupted pair. There is no WAL
			// replay or assumption that two independent renames are atomic.
			if err = s.replace(s.pairMarker(), map[string]string{"source": id, "target": target}); err != nil {
				return err
			}
			if err = s.saveLocked(q); err != nil {
				return s.endPair(err)
			}
		}
	}
	err = s.saveLocked(p)
	if err != nil && changed {
		if restore := s.replace(s.metaPath(target), json.RawMessage(before)); restore != nil {
			s.incomplete = true
			return errors.Join(err, restore)
		}
	}
	if changed {
		return s.endPair(err)
	}
	return err
}

func (s *Store) endPair(cause error) error {
	if err := os.Remove(s.pairMarker()); err != nil {
		s.incomplete = true
		return errors.Join(cause, err)
	}
	return cause
}

func (s *Store) Catalog() (collaboration.Catalog, error) {
	c := collaboration.Catalog{Agents: map[string]collaboration.Agent{}, Resources: knowledge.NewResources(), Models: map[string][]string{}}
	err := readJSON(filepath.Join(s.root, "catalog.json"), &c)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return c, err
}

func (s *Store) SaveCatalog(c collaboration.Catalog) error {
	return writeJSONAtomic(filepath.Join(s.root, "catalog.json"), c)
}
