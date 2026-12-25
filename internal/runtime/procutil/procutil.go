// Package procutil owns the OS-level parts of supervising a CLI child:
// putting it in its own process group, signalling the whole group, writing
// whole JSON frames to stdin, and buffering stderr safely.
//
// It knows nothing about any particular CLI protocol.
package procutil

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"sync"
)

// ErrClosed is returned when writing to a closed stdin.
var ErrClosed = errors.New("process stdin is closed")

// InputWriter serializes whole frames onto a child's stdin. User turns,
// control requests and hook responses all share one pipe; a frame must not
// interleave with another.
type InputWriter struct {
	mu     sync.Mutex
	w      io.WriteCloser
	closed bool
}

// NewInputWriter wraps a writable pipe.
func NewInputWriter(w io.WriteCloser) *InputWriter { return &InputWriter{w: w} }

// Frame writes one JSON value followed by a newline.
func (w *InputWriter) Frame(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.Bytes(append(b, '\n'))
}

// Bytes writes one already-encoded frame.
func (w *InputWriter) Bytes(b []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return ErrClosed
	}
	_, err := w.w.Write(b)
	return err
}

// Close closes the pipe (idempotent).
func (w *InputWriter) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	_ = w.w.Close()
}

// LockedBuffer retains a bounded stderr tail for the lifetime of a resident child.
type LockedBuffer struct {
	mu sync.Mutex
	b  []byte
}

// Write implements io.Writer.
func (l *LockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	const limit = 16 << 10
	if len(p) >= limit {
		l.b = append(l.b[:0], p[len(p)-limit:]...)
	} else {
		if excess := len(l.b) + len(p) - limit; excess > 0 {
			l.b = l.b[excess:]
		}
		l.b = append(l.b, p...)
	}
	return len(p), nil
}

// String returns everything written so far.
func (l *LockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}

// Tail returns at most n trailing runes, prefixed with an ellipsis when
// truncated. Useful for error messages.
func (l *LockedBuffer) Tail(n int) string {
	s := l.String()
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}

// WaitGone polls whether the child's process group has no members left.
func WaitGone(cmd *exec.Cmd, timeoutMS int) bool {
	return waitGone(cmd, timeoutMS)
}
