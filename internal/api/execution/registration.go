package protocol

import (
	"time"

	"loom/internal/api/resource"
)

// HarnessInfo describes static capabilities. Live pool statistics have a
// separate lifetime and do not belong to this snapshot.
type HarnessInfo struct {
	Name         string      `json:"name"`
	Primary      bool        `json:"primary,omitempty"`
	Publisher    bool        `json:"publisher,omitempty"`
	Tools        []string    `json:"tools,omitempty"`
	Limit        int         `json:"max_concurrency"`
	QueueLimit   int         `json:"queue_limit"`
	IdleTimeout  string      `json:"idle_timeout,omitempty"`
	DefaultModel string      `json:"default_model,omitempty"`
	Models       []ModelInfo `json:"models,omitempty"`
	Capabilities Features    `json:"capabilities"`
}

type ModelInfo struct {
	ID string `json:"id"`
	resource.Model
}

type Features struct {
	Persistent      bool `json:"persistent"`
	Streaming       bool `json:"streaming"`
	Interrupt       bool `json:"interrupt"`
	Steer           bool `json:"steer"`
	LiveModelSwitch bool `json:"live_model_switch"`
	Resume          bool `json:"resume"`
}

func Describe(h resource.Harness) HarnessInfo {
	c := h.Capabilities
	info := HarnessInfo{Name: h.Name, Primary: h.Primary, Publisher: h.Publisher, Tools: h.Tools,
		Limit: h.DefaultLimit, QueueLimit: h.QueueLimit, DefaultModel: h.DefaultModel,
		Capabilities: Features{Persistent: c.Persistent, Streaming: c.Streaming, Interrupt: c.SoftInterrupt, Steer: c.Steer, LiveModelSwitch: c.LiveModelSwitch, Resume: c.NativeResume}}
	if h.IdleTimeout > 0 {
		info.IdleTimeout = h.IdleTimeout.String()
	}
	for _, id := range h.Models {
		info.Models = append(info.Models, ModelInfo{ID: id, Model: h.Profiles[id]})
	}
	return info
}

func (info HarnessInfo) Resource() resource.Harness {
	c := info.Capabilities
	h := resource.Harness{Name: info.Name, Primary: info.Primary, Publisher: info.Publisher, Tools: info.Tools,
		DefaultLimit: info.Limit, QueueLimit: info.QueueLimit, DefaultModel: info.DefaultModel,
		Stats: resource.Stats{Harness: info.Name, Limit: info.Limit}, Profiles: map[string]resource.Model{},
		Capabilities: resource.Capabilities{Persistent: c.Persistent, Streaming: c.Streaming, SoftInterrupt: c.Interrupt, Steer: c.Steer, LiveModelSwitch: c.LiveModelSwitch, NativeResume: c.Resume}}
	h.IdleTimeout, _ = time.ParseDuration(info.IdleTimeout)
	for _, m := range info.Models {
		h.Models = append(h.Models, m.ID)
		h.Profiles[m.ID] = m.Model
	}
	return h
}
