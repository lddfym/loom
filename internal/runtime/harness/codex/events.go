package codex

import (
	"encoding/json"
	"errors"
	"strings"

	"loom/internal/api/execution"
	"loom/internal/runtime/harness"
)

type turn struct {
	id       string
	req      harness.TurnRequest
	result   protocol.Result
	ended    bool
	streamed map[string]int
}
type item struct {
	ID, Type, Text, Phase, Command, Server, Tool, Status string
	Result                                               json.RawMessage
}

func (t *turn) notify(f frame) error {
	// Other notifications may have unrelated schemas and high-volume binary deltas.
	switch f.Method {
	case "item/agentMessage/delta", "item/started", "item/completed", "thread/tokenUsage/updated", "model/rerouted", "turn/started", "turn/diff/updated", "turn/plan/updated", "error", "turn/completed":
	default:
		return nil
	}
	var p struct {
		ThreadID, TurnID, ItemID, Delta, ToModel string
		Turn                                     struct {
			ID, Status string
			Error      *struct{ Message string }
		}
		Item       item
		TokenUsage struct {
			Last struct{ InputTokens, OutputTokens, CachedInputTokens, CacheWriteInputTokens int }
		}
	}
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return err
	}
	if p.ThreadID != t.result.NativeID {
		return nil
	}
	if p.TurnID == "" {
		p.TurnID = p.Turn.ID
	}
	if p.TurnID != t.id {
		return nil
	}
	switch f.Method {
	case "item/agentMessage/delta":
		if t.req.OnText != nil {
			if t.streamed == nil {
				t.streamed = map[string]int{}
			}
			t.streamed[p.ItemID] += len(p.Delta)
			t.req.OnText(p.Delta)
		}
	case "item/started", "item/completed":
		i := p.Item
		done := f.Method == "item/completed"
		if i.Type == "reasoning" || i.Type == "userMessage" {
			return nil
		}
		if done || i.Type != "agentMessage" {
			t.record(f)
		}
		if i.Type == "agentMessage" && done {
			if n := t.streamed[i.ID]; t.req.OnText != nil && n < len(i.Text) {
				t.req.OnText(i.Text[n:])
			}
			if i.Phase != "commentary" {
				t.result.Text = i.Text
			}
			return nil
		}
		if done && i.Type == "mcpToolCall" && i.Tool == "publish_file" && i.Status == "completed" {
			t.result.Artifacts = harness.Published(t.result.Artifacts, i.Result)
		}
		if t.req.OnTool != nil {
			switch i.Type {
			case "commandExecution":
				t.req.OnTool(protocol.ToolEvent{Name: "command", Detail: i.Command, Done: done})
			case "fileChange":
				t.req.OnTool(protocol.ToolEvent{Name: "file_change", Done: done})
			case "mcpToolCall":
				t.req.OnTool(protocol.ToolEvent{Name: "mcp:" + i.Server, Detail: i.Tool, Done: done})
			case "dynamicToolCall", "collabAgentToolCall", "webSearch", "imageGeneration":
				t.req.OnTool(protocol.ToolEvent{Name: i.Type, Done: done})
			}
		}
	case "thread/tokenUsage/updated":
		t.record(f)
		u := p.TokenUsage.Last
		t.result.UsageReported = true
		t.result.Usage.InputTokens += u.InputTokens
		t.result.Usage.OutputTokens += u.OutputTokens
		t.result.Usage.CacheReadTokens += u.CachedInputTokens
		t.result.Usage.CacheCreateTokens += u.CacheWriteInputTokens
	case "model/rerouted":
		t.record(f)
		t.result.Model = p.ToModel
	case "turn/started", "turn/diff/updated", "turn/plan/updated", "error":
		t.record(f)
	case "turn/completed":
		t.ended = true
		t.record(f)
		if p.Turn.Status != "completed" {
			t.result.IsError = p.Turn.Status != "interrupted"
			msg := "Codex turn " + p.Turn.Status
			if p.Turn.Error != nil && strings.TrimSpace(p.Turn.Error.Message) != "" {
				msg = p.Turn.Error.Message
			}
			return errors.New(msg)
		}
	}
	return nil
}

func (t *turn) record(f frame) {
	if t.req.Observer != nil {
		t.req.Observer.Output(f.raw)
	}
}
