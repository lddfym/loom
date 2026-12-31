package messaging

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCommunicationWithoutExecution(t *testing.T) {
	var l Ledger
	root := l.Publish(Message{ID: "a", Sender: "me"})
	for _, id := range []string{"one", "two", "one"} {
		l.Deliver(root, id, id, false)
	}
	if len(l.Deliveries) != 2 || l.LastOrder != 2 {
		t.Fatal(l)
	}
	for _, ref := range []struct{ from, to string }{{"b", "a"}, {"c", "b"}} {
		l.Publish(Message{ID: ref.from, Sender: "me", Content: []Block{{Type: "reference", MessageID: ref.to}}})
	}
	l.Plan(Approval{MessageID: "b", MemberIDs: []string{"one"}}, "human", 0)
	data, err := json.Marshal(l)
	if err != nil || strings.Contains(string(data), `"job`) {
		t.Fatal(string(data), err)
	}
	var restored Ledger
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if err := restored.Withdraw("a", "me", map[string]bool{"c": true}); err == nil {
		t.Fatal("removed protected context")
	}
	restored.Message("c").Sender = "other"
	if err := restored.Withdraw("a", "me", nil); err == nil || len(restored.Deliveries) != 2 || len(restored.History) != 3 {
		t.Fatal("cross-author cascade")
	}
	restored.Message("c").Sender = "me"
	if err := restored.Withdraw("a", "me", nil); err != nil || len(restored.History)+len(restored.Deliveries)+len(restored.Approvals) != 0 {
		t.Fatal(restored, err)
	}
	if m := restored.Publish(Message{ID: "d"}); m.Seq != 4 {
		t.Fatal(m)
	}
}

func TestRejectConflictingBody(t *testing.T) {
	m := Message{Text: "check", Content: []Block{{Type: "mention", MemberID: "b"}, {Type: "text", Text: "verify"}}}
	if m.ValidateContent() == nil {
		t.Fatal("accepted conflicting ordered blocks")
	}
}
