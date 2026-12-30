// Package httpapi exposes the Loom workspace API.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"

	"loom/internal/server/collaboration"
	"loom/internal/server/knowledge"
)

type server struct {
	store  storageAccess
	engine *collaboration.Engine
	ctx    context.Context
	host   string
	access access
	logins sync.Map // browser token -> expiry time
	mu     sync.Mutex
}

// NewHandler exposes the workspace on the address bound by the server.
func NewHandler(ctx context.Context, engine *collaboration.Engine, addr *net.TCPAddr, origin string) (http.Handler, error) {
	auth, err := newAccess(engine.Home(), addr.IP, origin)
	if err != nil {
		return nil, err
	}
	store, err := readStorage()
	if err != nil {
		return nil, err
	}
	s := &server{store: store, engine: engine, access: auth, host: addr.String(), ctx: ctx}
	return s.handler(), nil
}

func (s *server) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if !s.authorize(w, r) {
			return
		}
		if r.URL.Path == "/api/auth" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var in request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			http.Error(w, "invalid JSON", 400)
			return
		}
		out, err := s.action(strings.TrimPrefix(r.URL.Path, "/api/"), in)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

type request struct {
	NewTurn, Risk                                                    bool
	MemberID                                                         string
	Policy                                                           collaboration.Policy
	Trigger                                                          collaboration.Trigger
	Import                                                           bool
	Artifacts                                                        []upload
	ArtifactID                                                       string
	ExecutionID, MessageID                                           string
	Review                                                           collaboration.Review
	ID, Text, Agent, Provider, Model, Workflow, Cwd, Harness, Effort string
	Member                                                           collaboration.AgentState
	Settings                                                         collaboration.SessionSettings
	Conditions                                                       string
	Create                                                           bool
	Limit                                                            int
	Tags                                                             []string
	Catalog                                                          collaboration.Catalog
}

func (s *server) action(action string, in request) (any, error) {
	// Reads and execution controls are independent of workspace edits.
	switch action {
	case "state", "usage", "machines", "rules", "withdraw", "stop", "interrupt", "confirm":
	default:
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	e := s.engine
	switch action {
	case "state":
		return s.state(in.ID)
	case "workflowSource":
		workflows, _ := e.WorkflowList()
		for _, wf := range workflows {
			if wf.Name == in.Workflow {
				return wf.Markdown, nil
			}
		}
		return nil, errors.New("工作流不存在")
	case "saveWorkflow":
		return true, e.SaveWorkflow(in.Workflow, in.Text, !in.Create)
	case "publish":
		return true, e.Publish(in.ID, in.Review)
	case "catalog":
		return true, e.SaveCatalog(in.Catalog)
	case "rules", "machines":
		c, err := e.Catalog()
		if err != nil {
			return nil, err
		}
		if action == "machines" {
			return e.Providers(c), nil
		}
		facts, err := knowledge.Conditions(in.Conditions)
		if err != nil {
			return nil, err
		}
		return c.Resources.Resolve(in.Text, c.Agents[in.Agent].Knowledge, facts), nil
	case "new":
		return e.NewSession(s.ctx, collaboration.NewSessionOptions{Agent: in.Agent, Provider: in.Provider,
			Harness: in.Harness, Model: in.Model, Effort: in.Effort,
			Workflow: in.Workflow, Cwd: in.Cwd, Title: in.Text})
	case "usage":
		return e.Events(in.ID)
	case "child":
		return e.NewChild(in.ID, in.Settings, in.Cwd, in.Workflow)
	case "accept":
		session, err := e.GetSession(in.ID)
		if err != nil {
			return nil, err
		}
		settings := session.SessionSettings
		settings.Accepted = true
		return true, s.engine.UpdateSession(in.ID, settings)
	case "session":
		return true, s.engine.UpdateSession(in.ID, in.Settings)
	case "storage":
		return s.storageGrant(in)
	case "skip", "redeliver":
		return true, s.engine.DeliveryAction(in.ID, in.MessageID, in.MemberID, action, in.Risk)
	case "offline", "online", "clear":
		return true, s.engine.Participation(in.ID, in.MemberID, action)
	case "approve", "decline":
		return true, s.engine.Decide(in.ID, in.MessageID, action == "approve")
	case "trigger":
		return true, s.engine.Schedule(in.ID, in.Trigger)
	case "policy":
		return true, s.engine.SetPolicy(in.ID, in.Policy)
	case "ask":
		ids, err := s.verifyUploads(in)
		if err != nil {
			return nil, err
		}
		return true, s.engine.Send(in.ID, in.Agent, in.Text, in.NewTurn, ids...)
	case "interrupt":
		return true, s.engine.Interrupt(in.ID, in.ExecutionID)
	case "member":
		return true, e.SaveAgent(in.ID, in.Agent, in.Member, in.Create)
	case "agent":
		return true, e.SetDefaultAgent(in.ID, in.Agent)
	case "provider":
		return true, e.SwitchProvider(in.ID, in.Agent, in.Provider, in.Harness, in.Model, in.Effort)
	case "withdraw":
		return true, s.engine.Withdraw(in.ID, in.MessageID)
	case "confirm":
		return true, s.engine.Confirm(in.ID, in.ExecutionID)
	case "stop":
		s.engine.Stop(in.ID)
		return true, nil
	case "delete":
		return true, s.engine.DeleteSession(in.ID)
	}
	if s.engine.Active(in.ID) {
		return nil, collaboration.ErrBusy
	}
	switch action {
	case "team":
		return true, e.SetTeam(in.ID, in.Limit, in.Tags)
	case "rename":
		return true, e.RenameSession(in.ID, in.Text)
	case "workflow":
		return true, e.SetWorkflow(in.ID, in.Workflow)
	}
	return nil, errors.New("unknown action")
}
