package ai_test

import (
	"slices"
	"testing"

	"loom/internal/api/execution"
	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/policies/interaction/standard"
)

func TestIndependentThenContinuation(t *testing.T) {
	var l messaging.Ledger
	for _, id := range []string{"1", "2", "3", "4"} {
		m := l.Publish(messaging.Message{ID: id, Text: id})
		l.Deliver(m, "a", "one", id == "1" || id == "3")
		l.Deliver(m, "b", "two", false)
	}
	order, queues := member.Inboxes(member.Pending(l.Deliveries))
	if !slices.Equal(order, []string{"a", "b"}) {
		t.Fatal(order)
	}
	ids := ai.FirstInput(queues["a"], &l, nil, func(string) bool { return false })
	if !slices.Equal(ids, []string{"1", "2"}) {
		t.Fatal(ids)
	}
	j, _, err := ai.PrepareInput(standard.Policy{}, &l, queues["a"][0], ids, ai.InputHint{}, ai.Background{})
	if err != nil || len(j.Input) != 1 || j.Input[0].Text != "[#1] 1\n\n[#2] 2" {
		t.Fatal(j, err)
	}
	x := execution.Execution{MemberID: "a", Epoch: 1, Inputs: []execution.Input{{State: "delivered"}}}
	for _, key := range order {
		for _, d := range queues[key] {
			if ai.CanAppend(x, 1, d, l.Message(d.MessageID), ai.InputHint{}) != (key == "a" && !d.NewTurn) {
				t.Fatal(d)
			}
		}
	}
}

type customPrompt struct{ standard.Policy }

func (customPrompt) Render(ai.PromptData) []protocol.Block {
	return []protocol.Block{{Type: "text", Text: "custom wording"}}
}

func TestKnowledgeSelectionDoesNotDependOnPromptWording(t *testing.T) {
	var l messaging.Ledger
	m := l.Publish(messaging.Message{ID: "one", Text: "refunds"})
	d, _ := l.Deliver(m, "a", "a", true)
	j, _, err := ai.PrepareInput(customPrompt{}, &l, d, []string{"one"}, ai.InputHint{}, ai.Background{})
	if err != nil || len(j.Input) != 1 || j.Input[0].Text != "custom wording" || j.Lookup != "refunds" {
		t.Fatal(j, err)
	}
}

type probingSelection struct{ t *testing.T }

func (probingSelection) ID() string { return "probe/v1" }
func (p probingSelection) Select(current, history []ai.Candidate, limit int) []string {
	if len(current) != 1 || current[0].ID != "now" || len(history) != 3 || history[0].ID != "a" || history[2].ID != "c" || limit != 2 {
		p.t.Fatal(current, history, limit)
	}
	history[0].Text = "corrupted"
	return []string{"old", "foreign", "later", "now", "ref", "b", "b", "a", "c"}
}

func TestSelectionCannotChangeFacts(t *testing.T) {
	var l messaging.Ledger
	for _, id := range []string{"old", "a", "b", "c", "foreign", "ref", "now", "later"} {
		m := messaging.Message{ID: id, SessionID: "here", Text: id}
		if id == "foreign" {
			m.SessionID = "there"
		}
		if id == "now" {
			m.Content = []messaging.Block{{Type: "reference", MessageID: "ref"}}
		}
		l.Publish(m)
	}
	d, err := ai.SelectContext(&l, []string{"now"}, ai.Background{After: 1, Limit: 2, Policy: probingSelection{t}})
	if err != nil || len(d.References) != 1 || d.References[0].ID != "ref" || len(d.Recent) != 2 || d.Recent[0].Text != "a" || d.Recent[1].ID != "b" {
		t.Fatal(d, err)
	}
	d.Messages[0].Content[0].MessageID = "foreign"
	if l.Message("now").Content[0].MessageID != "ref" {
		t.Fatal("policy changed history")
	}
	for _, bad := range []string{"foreign", "later", "now"} {
		l.Message("now").Content[0].MessageID = bad
		if _, err := ai.SelectContext(&l, []string{"now"}, ai.Background{}); err == nil {
			t.Errorf("accepted invalid reference %s", bad)
		}
	}
}
