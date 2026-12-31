package ai_test

import (
	"slices"
	"testing"
	"time"

	"loom/internal/server/collaboration/member"
	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/member/ai/execution"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/policies/coordination/owner"
)

func TestNextFreezesGrace(t *testing.T) {
	a := ai.Binding{ID: "a"}
	d := &messaging.Delivery{MemberID: "a", State: "pending"}
	now := time.Now()
	a.ObserveRuntime(false, now, time.Minute)
	a.ObserveRuntime(false, now.Add(time.Second), 0)
	if a.Next(now.Add(2*time.Second), false, nil, false, d, nil, ai.InputHint{}) != ai.Prepare || a.Next(now.Add(time.Minute), false, nil, false, d, nil, ai.InputHint{}) != ai.Wait {
		t.Fatal("deadline changed")
	}
	a.ObserveRuntime(true, now.Add(time.Minute), 0)
	if a.IsOffline(now.Add(time.Hour)) {
		t.Fatal("reconnect did not clear deadline")
	}
	a.ObserveRuntime(false, now.Add(time.Hour), 0)
	if !a.IsOffline(now.Add(time.Hour)) {
		t.Fatal("new deadline ignored")
	}
}
func TestOwnerFallbackBoundaries(t *testing.T) {
	x := execution.Execution{MemberID: "a", Config: &execution.Snapshot{OwnerID: "b"}}
	direct := member.Literal("direct")
	direct.Recipients = []member.Address{{ID: "c"}}
	public := member.Literal("public")
	public.Recipients = []member.Address{}
	for _, tc := range []struct {
		draft  member.Draft
		origin string
		want   []member.Address
	}{
		{member.Literal("plain"), "", []member.Address{{ID: "b"}}},
		{direct, "", direct.Recipients}, {public, "", nil}, {member.Literal("project"), "other", nil},
		{member.Draft{}, "", nil}, {member.Parse("@群[01234567] ask"), "", nil},
	} {
		x.Origin = tc.origin
		f := ai.Final{Draft: tc.draft}
		f.Coordinate(owner.Policy{}, &x)
		if !slices.Equal(f.Recipients, tc.want) {
			t.Fatal(tc, f.Recipients)
		}
	}
}
