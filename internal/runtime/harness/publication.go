package harness

import (
	"encoding/json"
	"slices"
	"strings"
)

// Published is called only for a successful, correlated publish_file result.
// Never extract delivery references from assistant-generated text.
func Published(ids []string, raw json.RawMessage) []string {
	var v struct {
		ID         string `json:"artifact_id"`
		Structured struct {
			ID string `json:"artifact_id"`
		} `json:"structuredContent"`
		Content []struct{ Text string }
		IsError bool
	}
	if len(raw) == 0 {
		return ids
	}
	if raw[0] == '[' {
		if json.Unmarshal(raw, &v.Content) != nil {
			return ids
		}
	} else if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil || json.Unmarshal([]byte(s), &v) != nil {
			return ids
		}
	} else if json.Unmarshal(raw, &v) != nil {
		return ids
	}
	if v.IsError {
		return ids
	}
	id := v.Structured.ID
	if id == "" {
		id = v.ID
	}
	if id == "" && len(v.Content) == 1 {
		var item struct {
			ID string `json:"artifact_id"`
		}
		if json.Unmarshal([]byte(v.Content[0].Text), &item) == nil {
			id = item.ID
		}
	}
	if len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" && !slices.Contains(ids, id) {
		return append(ids, id)
	}
	return ids
}
