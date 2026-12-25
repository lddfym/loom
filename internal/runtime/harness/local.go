package harness

import (
	"time"

	"loom/internal/api/resource"
	"loom/internal/runtime/recorder"
)

// A client advertises configured local adapters whose commands resolve.
type Local struct {
	ToolEnv        func([]string) []string
	Writer         recorder.Writer
	MaxConcurrency int
	IdleTimeout    time.Duration
	Profiles       map[string]resource.Model
	QueueLimit     int
	Tools          []string
	Adapter        Runner
	Permission     string
	DefaultModel   string
}

func (l Local) Limit() int {
	if l.QueueLimit > 0 {
		return l.QueueLimit
	}
	return resource.DefaultQueueLimit
}
