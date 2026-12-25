package recorder

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// Native tools can return nested credentials and file contents. Filter before
// handing data to the asynchronous store, including text in adapter summaries.
var secretText = regexp.MustCompile(`(?i)(?:bearer\s+|(?:[\w-]*(?:api[_-]?key|password|secret|token|authorization|cookie|grant))["']?\s*[:=]\s*["']?(?:(?:bearer|basic)\s+)?)[^\s,;"']+|(?:github_pat_|ghp_|sk-)[a-zA-Z0-9_-]{12,}|(?s:-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----)`)

func clean(x any) any {
	switch v := x.(type) {
	case map[string]any:
		for key, val := range v {
			k := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
			if strings.HasSuffix(k, "_token") || strings.HasSuffix(k, "_key") || strings.HasSuffix(k, "_secret") || strings.HasSuffix(k, "_password") || strings.HasSuffix(k, "_grant") {
				v[key] = "[redacted]"
				continue
			}
			switch k {
			case "env", "environment", "headers", "authorization", "cookie", "password", "secret", "api_key", "apikey", "token", "access_token", "refresh_token", "private_key", "signature", "_meta", "thinking", "encrypted_content", "image_url", "base64":
				v[key] = "[redacted]"
			default:
				v[key] = clean(val)
			}
		}
	case []any:
		for i, val := range v {
			if m, ok := val.(map[string]any); ok {
				switch m["type"] {
				case "thinking", "redacted_thinking", "reasoning", "image", "document":
					v[i] = map[string]any{"type": m["type"], "omitted": true}
					continue
				}
			}
			v[i] = clean(val)
		}
	case string:
		return secretText.ReplaceAllString(v, "[redacted]")
	}
	return x
}

func filtered(v any) json.RawMessage {
	const omitted = `{"format":"adapter","omitted":"invalid or oversized frame"}`
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > 4<<20 {
		return json.RawMessage(omitted)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var data any
	if dec.Decode(&data) != nil {
		return json.RawMessage(omitted)
	}
	out, err := json.Marshal(clean(data))
	if err != nil {
		return json.RawMessage(omitted)
	}
	return out
}
