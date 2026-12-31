// Package messaging maintains the durable communication facts for a session.
package messaging

import (
	"errors"
	"strings"
	"time"
)

type Block struct {
	// Reference range in Unicode code points within a single canonical text block.
	// Omitted coordinates refer to the complete message.
	SourceBlock int    `json:"source_block,omitempty"`
	Start       int    `json:"start,omitempty"`
	End         int    `json:"end,omitempty"`
	Group       string `json:"session_id,omitempty"`
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	MemberID    string `json:"member_id,omitempty"`
	MessageID   string `json:"message_id,omitempty"`
	Artifact    string `json:"artifact_id,omitempty"`
}

// Message is a published statement. Delivery progress lives outside it.
type Message struct {
	Sender        string  `json:"sender_member_id,omitempty"`
	SenderSession string  `json:"sender_session_id,omitempty"`
	Content       []Block `json:"content,omitempty"`
	TriggerID     string  `json:"trigger_id,omitempty"`

	ExecutionID string `json:"execution_id,omitempty"`
	SourceID    string `json:"source_id,omitempty"`

	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`

	// Role is user | assistant | system.
	Role string `json:"role"`
	// Kind distinguishes routing and delivery from user prompts and replies.
	Kind string `json:"kind,omitempty"`

	Agent    string `json:"agent,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`

	Text string `json:"text"`
	// From is the delegating agent for Kind=delegate (empty for the user).
	From string `json:"from,omitempty"`
	// Depth is the A2A hop depth at which this message was produced.
	Depth int `json:"depth,omitempty"`

	RequestID string    `json:"request_id,omitempty"`
	Ts        time.Time `json:"ts"`
}

// Text is a projection for search and plain-text readers. Every publication
// path must agree with the ordered blocks used for quotes and rendering.
func (m Message) ValidateContent() error {
	var body strings.Builder
	for _, part := range m.Content {
		body.WriteString(part.Text)
	}
	if body.String() != m.Text {
		return errors.New("消息正文与内容块不一致")
	}
	return nil
}

func (m Message) Artifacts() []string {
	var ids []string
	for _, b := range m.Content {
		if b.Type == "artifact" {
			ids = append(ids, b.Artifact)
		}
	}
	return ids
}

// Excerpt never rewrites stored content or includes unrelated blocks in a selection.
func (m Message) Excerpt(ref Block) (Message, error) {
	if ref.Type != "reference" || ref.MessageID != m.ID {
		return Message{}, errors.New("引用目标无效")
	}
	if ref.SourceBlock == 0 && ref.Start == 0 && ref.End == 0 {
		return m, nil
	}
	if ref.SourceBlock < 0 || ref.SourceBlock >= len(m.Content) || m.Content[ref.SourceBlock].Type != "text" || ref.Start < 0 || ref.End <= ref.Start {
		return Message{}, errors.New("引用选区无效")
	}
	text := []rune(m.Content[ref.SourceBlock].Text)
	if ref.End > len(text) {
		return Message{}, errors.New("引用选区越界")
	}
	m.Text = string(text[ref.Start:ref.End])
	m.Content = []Block{{Type: "text", Text: m.Text}}
	return m, nil
}
