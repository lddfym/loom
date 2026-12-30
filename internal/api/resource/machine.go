package resource

type Machine struct {
	WorkspaceRoot string
	Instance      string `json:"-"`
	Generation    uint64 `json:"-"`
	Settings      Settings
	Used, Limit   int
	Online        bool
	Harnesses     []Harness
}

// Settings is keyed by stable runtime identity. Zero limits inherit the local Harness setting.
type Settings struct {
	Label       string            `json:"label,omitempty"`
	IdleTimeout string            `json:"idle_timeout,omitempty"`
	Models      map[string]string `json:"models,omitempty"`
	Efforts     map[string]string `json:"efforts,omitempty"`
	Limits      map[string]int    `json:"limits,omitempty"`
}

func (m Machine) Resolve(name string) Harness {
	for _, h := range m.Harnesses {
		if name == h.Name || name == "" && h.Primary {
			return h
		}
	}
	return Harness{}
}
