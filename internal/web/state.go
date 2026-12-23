package web

import "loom/internal/collaboration"

type workspace struct {
	LoginRequired   bool                         `json:"loginRequired"`
	Catalog         collaboration.Catalog        `json:"catalog"`
	Initial         []collaboration.Member       `json:"initial"`
	Agents          []collaboration.Member       `json:"agents"`
	Providers       []collaboration.ProviderInfo `json:"providers"`
	DefaultAgent    string                       `json:"defaultAgent"`
	DefaultProvider string                       `json:"defaultProvider"`
	Sessions        []*collaboration.Session     `json:"sessions"`
	Session         *collaboration.Session       `json:"session,omitempty"`
	Run             *collaboration.Run           `json:"run,omitempty"`
	Messages        []collaboration.Message      `json:"messages,omitempty"`
	Workflows       []string                     `json:"workflows"`
	GlobalWorkflows map[string]string            `json:"globalWorkflows,omitempty"`
}

func (s *server) state(id string) (*workspace, error) {
	e := s.scheduler.Engine
	c, err := e.Catalog()
	if err != nil {
		return nil, err
	}
	sessions, err := e.ListSessions()
	if err != nil {
		return nil, err
	}
	w := &workspace{
		LoginRequired: s.access.password != "", Catalog: c, Providers: e.Providers(c), Sessions: sessions,
		Initial: e.Members(nil, c), DefaultAgent: e.DefaultAgent(), DefaultProvider: e.DefaultProvider(), Workflows: []string{"none"},
	}
	w.Agents = w.Initial
	cwd := ""
	if id != "" {
		w.Run = s.scheduler.Snapshot(id)
		w.Session, err = e.GetSession(id)
		if err != nil {
			return nil, err
		}
		cwd = w.Session.Cwd
		w.Agents = e.Members(w.Session, c)
		w.Messages, err = e.Messages(id)
		if err != nil {
			return nil, err
		}
		if t := w.Session.Task; t != nil && t.Status == "done" {
			workflows, _ := e.WorkflowList("")
			w.GlobalWorkflows = map[string]string{}
			for _, wf := range workflows {
				if wf.Source == "global" {
					w.GlobalWorkflows[wf.Name] = wf.Body
				}
			}
		}
	}
	workflows, _ := e.WorkflowList(cwd)
	for _, wf := range workflows {
		w.Workflows = append(w.Workflows, wf.Name)
	}
	return w, nil
}
