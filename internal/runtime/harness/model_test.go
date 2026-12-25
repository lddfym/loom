package harness

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNativeDiscovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(path, []byte(`#!/bin/sh
read init
if [ "$1" = "app-server" ];then
 echo '{"id":1,"result":{}}'
 read ready; read query
 echo '{"id":2,"result":{"data":[{"model":"one","isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"high"}],"defaultReasoningEffort":"high"}],"nextCursor":"two"}}'
 read query
 echo '{"id":2,"result":{"data":[{"model":"two"},{"model":"hidden","hidden":true}]}}'
else
 echo '{"response":{"request_id":"inventory","response":{"models":[{"value":"opus","displayName":"Opus","supportedEffortLevels":["low"]}]}}}'
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	s := Spec{Command: path, Type: "codex"}
	DiscoverModels(&s)
	if !slices.Equal(s.Models, []string{"one", "two"}) || s.DefaultModel != "one" || s.Profiles["one"].DefaultEffort != "high" {
		t.Fatal(s)
	}
	s = Spec{Command: path, Type: "claude"}
	DiscoverModels(&s)
	if !slices.Equal(s.Models, []string{"opus"}) || !slices.Equal(s.Profiles["opus"].Efforts, []string{"low"}) {
		t.Fatal(s)
	}
	s = Spec{Command: "/missing", Type: "codex", Models: []string{"fake"}}
	DiscoverModels(&s)
	if len(s.Models) != 0 {
		t.Fatal(s)
	}
}
