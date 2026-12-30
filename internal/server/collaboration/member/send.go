package member

import "loom/internal/server/collaboration/messaging"

// Outgoing is the member's request. Publication and delivery are confirmed
// only after the session transaction has checked and committed this intent.
type Outgoing struct {
	Message    messaging.Message
	Recipients []string
	NewTurn    bool
	Group      string
}
