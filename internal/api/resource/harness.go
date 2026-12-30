package resource

import "time"

// Capabilities describes what an adapter can actually do.
type Capabilities struct {
	Persistent      bool
	Streaming       bool // text arrives in chunks while the turn runs
	SoftInterrupt   bool // an interrupt ends the turn but keeps the process
	Steer           bool // new user text can be injected into a running turn
	LiveModelSwitch bool // model changes without restarting the process
	NativeResume    bool // a native session id can be resumed later
}

type Stats struct {
	Harness                   string
	Used, Limit, Idle, Queued int
	StartupMS                 int64
}

type Harness struct {
	Publisher    bool
	Capabilities Capabilities
	QueueLimit   int
	Stats
	Profiles     map[string]Model
	IdleTimeout  time.Duration
	Tools        []string
	Primary      bool
	Name         string
	Models       []string
	DefaultModel string
	DefaultLimit int // Local concurrency before Runtime settings override it.
}

const DefaultQueueLimit = 256
