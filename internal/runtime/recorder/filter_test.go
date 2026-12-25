package recorder

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFilterBeforeEnqueue(t *testing.T) {
	raw := json.RawMessage(`{"env":{"KEY":"PRIVATE"},"token":"PRIVATE","content":[{"type":"thinking","text":"PRIVATE"},{"type":"tool_result","content":"Authorization: Bearer PRIVATE\nhello"}],"tool_id":"a","access_token":"PRIVATE","input_tokens":112,"args":"key=abc --password=PRIVATE","command":"curl -H 'Authorization: Basic PRIVATE'"}`)
	got := string(filtered(raw))
	if strings.Contains(got, "PRIVATE") || !strings.Contains(got, "hello") || !strings.Contains(got, `"input_tokens":112`) || !strings.Contains(got, `"tool_id":"a"`) {
		t.Fatal(got)
	}
}
