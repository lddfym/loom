package knowledge

import (
	"strings"
	"testing"
)

func TestResourcesResolveByReference(t *testing.T) {
	r := NewResources()
	r.Knowledge["rule"] = Entry{Description: "refunds", Scope: "store", Source: "policy"}
	r.Skills["退款"] = "check receipt"
	r.Skills["other"] = "private"
	r.Services["orders"] = "look up a receipt"
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := r.Check([]string{"rule"}, []string{"退款"}, []string{"orders.find"}); err != nil {
		t.Fatal(err)
	}
	if text := r.Skills.Instructions([]string{"退款"}); !strings.Contains(text, "check receipt") || strings.Contains(text, "private") {
		t.Fatal(text)
	}
	for _, ref := range []string{"orders", "orders.", "orders.find.all", "unknown.read"} {
		if r.Check(nil, nil, []string{ref}) == nil {
			t.Errorf("accepted %q", ref)
		}
	}
	if r.Check([]string{"gone"}, nil, nil) == nil || r.Check(nil, []string{"absent"}, nil) == nil {
		t.Fatal("missing reference accepted")
	}
	r.Services["bad__name"] = "private"
	if r.Validate() == nil {
		t.Fatal("ambiguous MCP name accepted")
	}
}
