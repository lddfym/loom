package claude

import (
	"encoding/json"
	"strings"

	"loom/internal/api/execution"
	"loom/internal/runtime/harness"
	"loom/internal/runtime/procutil"
)

// Enforce MCP grants before considering steer text. A subagent inherits the
// same restrictions but must never consume an insert for the parent.
func respondToControlRequest(input *procutil.InputWriter, ev event, req harness.TurnRequest, allowed map[string]bool) {
	var inner struct {
		Subtype    string `json:"subtype"`
		CallbackID string `json:"callback_id"`
		Input      struct {
			Tool    string `json:"tool_name"`
			Event   string `json:"hook_event_name"`
			AgentID string `json:"agent_id"`
		} `json:"input"`
	}
	_ = json.Unmarshal(ev.Request, &inner)

	out := map[string]any{}
	var delivered protocol.Supplement
	owned := req.Supplement != nil &&
		inner.Subtype == "hook_callback" &&
		ev.ParentToolUseID == "" && // not a subagent's hook
		inner.Input.AgentID == "" &&
		inner.CallbackID == "loom-steer-"+inner.Input.Event &&
		isHookEvent(inner.Input.Event)

	_, granted := allowed[inner.Input.Tool]
	if inner.Subtype == "hook_callback" && inner.Input.Event == "PreToolUse" && strings.HasPrefix(inner.Input.Tool, "mcp__") && !granted {
		out = map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": "MCP tool not granted to this assistant",
		}}
	} else if owned {
		select {
		case delivered = <-req.Supplement:
		default:
		}
		if text := delivered.Text; text != "" {
			if inner.Input.Event == "Stop" {
				out = map[string]any{"decision": "block", "reason": text}
			} else {
				out = map[string]any{"hookSpecificOutput": map[string]any{
					"hookEventName":     inner.Input.Event,
					"additionalContext": text,
				}}
			}

		}
	}

	err := input.Frame(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": ev.RequestID,
			"response":   out,
		},
	})
	if err == nil && delivered.ID != "" && req.Observer != nil {
		req.Observer.Input(delivered.Text, "")
	}
	if err == nil && delivered.ID != "" && req.OnSupplementDelivered != nil {
		req.OnSupplementDelivered(delivered, inner.Input.Event)
	}
}

func isHookEvent(name string) bool {
	for _, e := range hookEvents {
		if e == name {
			return true
		}
	}
	return false
}
