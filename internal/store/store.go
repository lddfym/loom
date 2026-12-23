// Package store persists sessions in plain local files.
//
// The transcript is append-only JSONL; metadata is a single atomically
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

	"loom/internal/collaboration"
	"loom/internal/knowledge"
)

// SchemaVersion is bumped whenever meta.json changes shape incompatibly.
const SchemaVersion = 1

// ErrNotFound is returned when a session does not exist.
var ErrNotFound = errors.New("session not found")

// Store owns the Loom data directory.
type Store struct {
	root       string
	sessions   string
	workspaces string

	mu sync.Mutex
}

// New ensures the directory tree exists.
func New(root string) (*Store, error) {
	s := &Store{
		root:       root,
		sessions:   filepath.Join(root, "sessions"),
		workspaces: filepath.Join(root, "workspaces"),
	}
	for _, d := range []string{s.sessions, s.workspaces} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Root is the Loom home.
func (s *Store) Root() string { return s.root }

// SandboxPath is the default cwd for a session.
func (s *Store) SandboxPath(id string) string { return filepath.Join(s.workspaces, id) }

// CreateSession creates a session directory and meta.json.
func (s *Store) CreateSession(in collaboration.SessionSpec) (*collaboration.Session, error) {
	if in.DefaultAgent == "" {
		in.DefaultAgent = "main"
	}
	if in.Workflow == "" {
		in.Workflow = "default"
	}
	id := collaboration.NewUUID()
	if in.Cwd == "" {
		in.Cwd = s.SandboxPath(id)
	}
	now := time.Now().UTC()
	sess := &collaboration.Session{
		Schema:       SchemaVersion,
		ParentID:     in.ParentID,
		Task:         in.Task,
		MaxAgents:    in.Limit,
		ID:           id,
		Title:        strings.TrimSpace(in.Title),
		Cwd:          in.Cwd,
		DefaultAgent: in.DefaultAgent,
		Workflow:     in.Workflow,
		Threads:      map[string]collaboration.Thread{},
		Agents:       in.Members,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := os.MkdirAll(s.sessionDir(sess.ID), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(sess.Cwd, 0o755); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.saveLocked(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

func (s *Store) sessionDir(id string) string { return filepath.Join(s.sessions, id) }

func (s *Store) metaPath(id string) string { return filepath.Join(s.sessionDir(id), "meta.json") }

// GetSession loads and normalizes one session.
func (s *Store) GetSession(id string) (*collaboration.Session, error) {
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
	normalize(&sess)
	return &sess, nil
}

func normalize(s *collaboration.Session) {
	if s.Threads == nil {
		s.Threads = map[string]collaboration.Thread{}
	}
	if s.Agents == nil {
		s.Agents = map[string]collaboration.AgentState{}
	}
	if s.Schema == 0 {
		s.Schema = SchemaVersion
	}
	if s.Workflow == "" {
		s.Workflow = "default"
	}
}

// Updates always merge into the latest session under the store lock.
func (s *Store) saveLocked(sess *collaboration.Session) error {
	sess.UpdatedAt = time.Now().UTC()
	return writeJSONAtomic(s.metaPath(sess.ID), sess)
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
	entries, err := os.ReadDir(s.sessions)
	if err != nil {
		return nil, err
	}
	out := make([]*collaboration.Session, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sess, err := s.GetSession(e.Name())
		if err != nil {
			continue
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
	if _, err := os.Stat(s.sessionDir(id)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	return os.RemoveAll(s.sessionDir(id))
}

// AppendMessage assigns the next seq, appends one JSONL line, then advances
// the session's LastSeq. The message is written before meta, so a crash can
// leave LastSeq behind, never ahead.
func (s *Store) AppendMessage(m collaboration.Message) (*collaboration.Message, error) {
	if m.SessionID == "" {
		return nil, errors.New("append message: empty session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, err := s.GetSession(m.SessionID)
	if err != nil {
		return nil, err
	}
	if m.ID != "" {
		existing, err := s.listMessages(m.SessionID, 0)
		if err != nil {
			return nil, err
		}
		for _, msg := range existing {
			if msg.ID == m.ID {
				return &msg, nil
			}
		}
	} else {
		m.ID = collaboration.NewUUID()
	}
	if m.Ts.IsZero() {
		m.Ts = time.Now().UTC()
	}
	m.Seq = sess.LastSeq + 1
	if err := appendJSONL(filepath.Join(s.sessionDir(m.SessionID), "messages.jsonl"), m); err != nil {
		return nil, err
	}
	sess.LastSeq = m.Seq
	if err := s.saveLocked(sess); err != nil {
		return nil, err
	}
	return &m, nil
}

// ListMessages returns the transcript in order. limit > 0 keeps the last N.
func (s *Store) ListMessages(sessionID string, limit int) ([]collaboration.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listMessages(sessionID, limit)
}

func (s *Store) listMessages(sessionID string, limit int) ([]collaboration.Message, error) {
	if !validID(sessionID) {
		return nil, fmt.Errorf("invalid session id %q", sessionID)
	}
	f, err := os.Open(filepath.Join(s.sessionDir(sessionID), "messages.jsonl"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []collaboration.Message
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m collaboration.Message
		if err := json.Unmarshal(line, &m); err != nil {
			return nil, fmt.Errorf("messages.jsonl: %w", err)
		}
		out = append(out, m)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// MessagesAfter returns messages with Seq > seq.
func (s *Store) MessagesAfter(sessionID string, seq int64) ([]collaboration.Message, error) {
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
	if !s.Exists(e.SessionID) {
		return nil, ErrNotFound
	}
	if e.ID == "" {
		e.ID = collaboration.NewUUID()
	}
	if e.Ts.IsZero() {
		e.Ts = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	return os.Rename(name, path)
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
	sess, err := s.GetSession(id)
	if err != nil {
		return err
	}
	if err = change(sess); err != nil {
		return err
	}
	return s.saveLocked(sess)
}

func (s *Store) Catalog() (collaboration.Catalog, error) {
	c := collaboration.Catalog{Agents: map[string]collaboration.Agent{}, Resources: knowledge.NewResources()}
	err := readJSON(filepath.Join(s.root, "catalog.json"), &c)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return c, err
}

func (s *Store) SaveCatalog(c collaboration.Catalog) error {
	return writeJSONAtomic(filepath.Join(s.root, "catalog.json"), c)
}
