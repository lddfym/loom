package webapi

import (
	"loom/internal/server/collaboration"
	"loom/internal/server/collaboration/messaging"
	"loom/internal/server/collaboration/session"
	"loom/internal/server/knowledge"
)

type workspace struct {
	Policies        collaboration.PolicyChoices  `json:"policies"`
	Defaults        session.Policy               `json:"policyDefaults"`
	Storage         bool                         `json:"storage"`
	Resources       []knowledge.Resource         `json:"resources"`
	LoginRequired   bool                         `json:"loginRequired"`
	Catalog         collaboration.Catalog        `json:"catalog"`
	Initial         []collaboration.MemberView   `json:"initial"`
	Agents          []collaboration.MemberView   `json:"agents"`
	Providers       []collaboration.ProviderInfo `json:"providers"`
	DefaultModel    string                       `json:"defaultModel"`
	DefaultWorkflow string                       `json:"defaultWorkflow"`
	DefaultAgent    string                       `json:"defaultAgent"`
	DefaultProvider string                       `json:"defaultProvider"`
	Sessions        []*collaboration.Session     `json:"sessions"`
	Session         *collaboration.Session       `json:"session,omitempty"`
	Run             *collaboration.Run           `json:"run,omitempty"`
	Messages        []messaging.Message          `json:"messages,omitempty"`
	Workflows       []string                     `json:"workflows"`
	GlobalWorkflows map[string]string            `json:"globalWorkflows,omitempty"`
}

func (s *server) state(id string) (*workspace, error) {
	e := s.engine
	c, err := e.Catalog()
	if err != nil {
		return nil, err
	}
	sessions, err := e.ListSessions()
	if err != nil {
		return nil, err
	}
	for _, item := range sessions {
		item.Handoff = nil
		item.ProjectPosts = nil
		item.InputHints = nil
		item.Executions = nil
		item.Deliveries = nil
		item.History = nil
		item.Triggers = nil
		item.Approvals = nil
	}
	w := &workspace{Policies: e.PolicyChoices(), Defaults: session.DefaultPolicy(), Storage: s.store.base != "",
		LoginRequired: s.access.password != "", Catalog: c, Providers: e.Providers(c), Sessions: sessions,
		DefaultModel: e.DefaultModel(), DefaultWorkflow: e.DefaultWorkflow(),
		Initial: e.Members(nil, c), DefaultAgent: e.DefaultAgent(), DefaultProvider: e.DefaultProvider(),
		Workflows: []string{"none"},
	}
	w.Agents = w.Initial
	workflows, _ := e.WorkflowList()
	w.Resources = c.Resources.Catalog(workflows)

	if id != "" {
		w.Run = s.engine.Snapshot(id)
		w.Session, err = e.GetSession(id)
		if err != nil {
			return nil, err
		}

		w.Agents = e.Members(w.Session, c)
		w.Session.Handoff = nil
		w.Session.ProjectPosts = nil
		w.Session.InputHints = nil
		w.Messages = w.Session.History
		w.Session.History = nil

	}

	if w.Session != nil && w.Session.Accepted {
		w.GlobalWorkflows = map[string]string{}
	}
	for _, wf := range workflows {
		if wf.Source == "global" && w.GlobalWorkflows != nil {
			w.GlobalWorkflows[wf.Name] = wf.Markdown
		}
		w.Workflows = append(w.Workflows, wf.Name)
	}
	return w, nil
}
