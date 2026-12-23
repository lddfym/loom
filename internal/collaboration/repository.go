package collaboration

import (
	"crypto/rand"
	"encoding/hex"
)

// SessionSpec describes a session to create.
type SessionSpec struct {
	ParentID     string
	Task         *Task
	Members      map[string]AgentState
	Limit        int
	Title        string
	Cwd          string
	DefaultAgent string
	Workflow     string
}

// Repository is the persistence contract used by collaboration.
type Repository interface {
	Root() string

	SandboxPath(id string) string
	CreateSession(SessionSpec) (*Session, error)
	GetSession(id string) (*Session, error)
	ListSessions() ([]*Session, error)

	UpdateSession(id string, change func(*Session) error) error
	DeleteSession(id string) error
	SaveThread(id string, thread Thread, title string) error
	AppendMessage(Message) (*Message, error)
	ListMessages(id string, limit int) ([]Message, error)
	AppendEvent(TurnEvent) (*TurnEvent, error)
	ListEvents(id string, limit int) ([]TurnEvent, error)
	Catalog() (Catalog, error)
	SaveCatalog(Catalog) error
}

// NewUUID returns a random RFC-4122 v4 UUID without external dependencies.
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var dst [36]byte
	hex.Encode(dst[0:8], b[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], b[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], b[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], b[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], b[10:16])
	return string(dst[:])
}
