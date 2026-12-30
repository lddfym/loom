package collaboration

import (
	"crypto/rand"
	"encoding/hex"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/collaboration/session"
)

// SessionSpec describes a session to create.
type SessionSpec struct {
	ParentID string
	session.Settings
	Members map[string]ai.Binding
	Limit   int
	Title   string

	DefaultAgent string
	Workflow     string
}

// Repository is the persistence contract used by collaboration.
type Repository interface {
	Root() string

	CreateSession(SessionSpec) (*Session, error)
	GetSession(id string) (*Session, error)
	ListSessions() ([]*Session, error)

	UpdatePair(id, target string, change func(*Session, *Session) error) error
	UpdateSession(id string, change func(*Session) error) error
	DeleteSession(id string) error
	ListMessages(id string, limit int) ([]messaging.Message, error)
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
