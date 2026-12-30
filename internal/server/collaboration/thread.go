package collaboration

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"loom/internal/server/knowledge"
)

// ThreadKey is the canonical map key for an (agent, provider) pair.
func ThreadKey(agent, provider string) string { return agent + "|" + provider }

// Thread holds only the current native binding for one member.
type Thread struct {
	ContextSelection string   `json:"context_selection,omitempty"`
	Instructions     string   `json:"instruction_digest,omitempty"`
	KnowledgeVersion string   `json:"knowledge_digest,omitempty"`
	Interaction      string   `json:"interaction,omitempty"`
	Tools            []string `json:"tools,omitempty"`
	Instance         string   `json:"instance,omitempty"`
	Temporary        bool     `json:"temporary,omitempty"`
	Business         string   `json:"business,omitempty"`
	Cwd              string   `json:"cwd,omitempty"`
	Harness          string   `json:"harness,omitempty"`
	References       []string `json:"references,omitempty"`
	Agent            string   `json:"agent"`
	Provider         string   `json:"provider"`
	NativeID         string   `json:"native_id,omitempty"`
	Model            string   `json:"model,omitempty"`
	LastSeq          int64    `json:"last_seq"`
	// Handoffs counts how many times this thread was seeded/re-synced from
	// the transcript instead of continuing natively. Observability only.
	Handoffs  int64     `json:"handoffs,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// A native thread may retain private references, permissions and the working
// directory. If its scope changed, resume from the visible transcript only.
func (s *Session) thread(agent, machine, harness, dir string, resources knowledge.Resources, grants []string) Thread {
	th := s.Threads[ThreadKey(agent, machine)]
	var business string
	if s.Business != "" || s.Conditions != "" {
		business = s.Business + "\x00" + s.Conditions
	}
	fresh := Thread{Agent: agent, Provider: machine, Harness: harness, Cwd: dir, Business: business}
	if th.Temporary || th.Business != business || th.Harness != harness || th.Cwd != dir {
		return fresh
	}
	for _, key := range th.References {
		if !resources.Knowledge.Visible(key, grants) {
			return fresh
		}
	}
	if len(th.References) > 0 && th.KnowledgeVersion != referenceVersion(resources, th.References) {
		return fresh
	}
	return th
}

// Pin only the entries used by this native binding. Changes to unrelated
// catalog entries should not invalidate every member's session.
func referenceVersion(resources knowledge.Resources, keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, key := range keys {
		item := resources.Knowledge[key]
		_ = enc.Encode(item)
		_ = enc.Encode(resources.Rules[item.Source])
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func instructionsVersion(system string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(system)))
}

func (th *Thread) pinReferences(resources knowledge.Resources, evidence []knowledge.Evidence) {
	if th.NativeID == "" {
		th.References = nil
	}
	for _, hit := range evidence {
		if _, ok := resources.Knowledge[hit.Key]; ok && !slices.Contains(th.References, hit.Key) {
			th.References = append(th.References, hit.Key)
		}
	}
	th.KnowledgeVersion = referenceVersion(resources, th.References)
}
