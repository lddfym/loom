package storage

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRecordID(t *testing.T) {
	for _, v := range []string{"", "1", "-1", "x-", "x-0", "x-01", "x-+1", "x- 1", "x-18446744073709551616"} {
		var id RecordID
		if id.UnmarshalText([]byte(v)) == nil {
			t.Errorf("accepted %q", v)
		}
	}
	var id RecordID
	if json.Unmarshal([]byte(`"exec-ab-18446744073709551615"`), &id) != nil || id.StreamID != "exec-ab" || id.Seq != ^uint64(0) {
		t.Fatal(id)
	}
	b, _ := json.Marshal(id)
	if string(b) != `"exec-ab-18446744073709551615"` {
		t.Fatal(string(b))
	}
}
func TestAccess(t *testing.T) {
	token := Grant("key", "GET /x", time.Now().Add(time.Minute))
	if !Allows("key", token, "GET /x") || Allows("key", token, "GET /y") || Allows("key", Grant("key", "GET /x", time.Now().Add(-time.Second)), "GET /x") {
		t.Fatal("invalid grant scope")
	}
}
