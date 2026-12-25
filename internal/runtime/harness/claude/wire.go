package claude

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Wire types for the Claude Code stream-json protocol. Only fields Loom uses
// are modelled; unknown fields are ignored by encoding/json.

type event struct {
	Tools     []string        `json:"tools"`
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Cwd       string          `json:"cwd,omitempty"`
	Message   *message        `json:"message,omitempty"`
	Result    *string         `json:"result,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	NumTurns  int             `json:"num_turns,omitempty"`
	Usage     *usage          `json:"usage,omitempty"`
	Event     *streamEvent    `json:"event,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	Request   json.RawMessage `json:"request,omitempty"`

	ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
}

type message struct {
	ID      string    `json:"id"`
	Role    string    `json:"role"`
	Model   string    `json:"model"`
	Content []content `json:"content"`
	Usage   *usage    `json:"usage,omitempty"`
}

type content struct {
	ID     string          `json:"id"`
	ToolID string          `json:"tool_use_id"`
	Failed bool            `json:"is_error"`
	Result json.RawMessage `json:"content"`
	Type   string          `json:"type"` // text | thinking | tool_use | tool_result
	Text   string          `json:"text,omitempty"`
	Name   string          `json:"name,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
}

type usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

// streamEvent appears only with --include-partial-messages, which Loom does
// not enable by default; it is parsed for forward compatibility.
type streamEvent struct {
	Type  string `json:"type"`
	Delta *delta `json:"delta,omitempty"`
}

type delta struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// toolDetail turns a tool_use input object into a short single-line summary.
func toolDetail(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return truncateOneLine(string(raw), 160)
	}
	for _, key := range []string{"command", "file_path", "path", "pattern", "url", "query", "description"} {
		if v, ok := obj[key].(string); ok && v != "" {
			return truncateOneLine(v, 160)
		}
	}
	b, _ := json.Marshal(obj)
	return truncateOneLine(string(b), 160)
}

func truncateOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
