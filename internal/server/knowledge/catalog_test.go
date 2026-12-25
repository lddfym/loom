package knowledge

import "testing"

func TestCatalogAndLinks(t *testing.T) {
	r := NewResources()
	r.Rules["terms"] = "3 days"
	r.Services["docs"] = "lookup"
	r.Skills["audit"] = "check [[refund policy]]"
	if r.Validate() == nil {
		t.Fatal("dangling skill")
	}
	r.Knowledge["refund policy"] = Entry{Description: "refund", Scope: "internal", Source: "terms", Private: true}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	rows := r.Catalog([]Workflow{{Name: "review", Body: "read [[refund policy]]", Source: "global"}})
	if len(rows) != 5 || !rows[0].Private || len(rows[4].References) != 1 || rows[4].References[0] != "refund policy" {
		t.Fatal(rows)
	}
	if got := r.Knowledge.Search("refund", nil); len(got) != 0 {
		t.Fatal(got)
	}
}
