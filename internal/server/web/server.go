// Package web serves Loom's embedded workspace.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"

	"loom/internal/server/collaboration"
	"loom/internal/server/knowledge"
)

//go:embed static/*
var assets embed.FS

type server struct {
	store     storageAccess
	scheduler *collaboration.Scheduler
	ctx       context.Context
	host      string
	access    access
	logins    sync.Map // browser token -> expiry time
	mu        sync.Mutex
}

// NewHandler exposes the workspace on the address bound by the server.
func NewHandler(ctx context.Context, scheduler *collaboration.Scheduler, addr *net.TCPAddr, origin string) (http.Handler, error) {
	auth, err := newAccess(scheduler.Engine.Home(), addr.IP, origin)
	if err != nil {
		return nil, err
	}
	store, err := readStorage()
	if err != nil {
		return nil, err
	}
	s := &server{store: store, scheduler: scheduler, access: auth, host: addr.String(), ctx: ctx}
	return s.handler(), nil
}

func (s *server) handler() http.Handler {
	static, _ := fs.Sub(assets, "static")
	files := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' "+s.store.base+"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !s.authorize(w, r) {
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			files.ServeHTTP(w, r)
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
	Import                                                           bool
	Artifacts                                                        []string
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
	case "state", "usage", "machines", "rules", "withdraw", "stop", "interrupt", "steer", "confirm":
	default:
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	e := s.scheduler.Engine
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
		return e.NewSession(s.ctx, collaboration.NewSessionOptions{Agent: in.Agent, Provider: in.Provider, Model: in.Model, Workflow: in.Workflow, Cwd: in.Cwd, Title: in.Text})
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
		return true, s.scheduler.UpdateSession(in.ID, settings)
	case "session":
		return true, s.scheduler.UpdateSession(in.ID, in.Settings)
	case "storage":
		return s.storageGrant(in)
	case "ask":
		for _, id := range in.Artifacts {
			if !validArtifact(id) || s.store.base == "" {
				return nil, errors.New("附件不可用")
			}
		}
		return true, s.scheduler.Start(in.ID, in.Agent, in.Text, in.Artifacts...)
	case "interrupt", "steer":
		return true, s.scheduler.Control(in.ID, in.ExecutionID, strings.TrimSpace(in.Text), action == "interrupt")
	case "member":
		return true, e.SaveAgent(in.ID, in.Agent, in.Member, in.Create)
	case "agent":
		return true, e.SetDefaultAgent(in.ID, in.Agent)
	case "provider":
		return true, e.SwitchProvider(in.ID, in.Agent, in.Provider, in.Harness, in.Model, in.Effort)
	case "withdraw":
		return true, s.scheduler.Withdraw(in.ID, in.MessageID)
	case "confirm":
		return true, s.scheduler.Confirm(in.ID, in.ExecutionID)
	case "stop":
		s.scheduler.Stop(in.ID)
		return true, nil
	case "delete":
		return true, s.scheduler.DeleteSession(in.ID)
	}
	if s.scheduler.Active(in.ID) {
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
