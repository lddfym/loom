package knowledge

import "testing"

func TestSearchScopeAndVisibility(t *testing.T) {
	idx := Index{
		"policy":  {Description: "甲渠道", Scope: "甲", Source: "wiki", Terms: []string{"退款", "到账"}, Related: []string{"private"}},
		"private": {Description: "乙渠道", Scope: "乙", Source: "wiki2", Terms: []string{"退款"}, Private: true},
	}
	if err := idx.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"退款为什么逾期", "没到账", "POLICY"} {
		hits := idx.Search(q, nil)
		if len(hits) != 1 || len(hits[0].Related) != 0 || hits[0].Key != "policy" {
			t.Fatal(q, hits)
		}
	}
	hits := idx.Search("退款", []string{"private"})
	if len(hits) != 2 || hits[0].Key != "private" || len(hits[1].Related) != 1 {
		t.Fatal(hits)
	}
	if len(idx.Search("other", []string{"private"})) != 0 {
		t.Fatal("unrelated material")
	}
	delete(idx, "private")
	if idx.Validate() == nil {
		t.Fatal("dangling link")
	}
}
