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

	"loom/internal/collaboration"
	"loom/internal/knowledge"
)

//go:embed static/*
var assets embed.FS

type server struct {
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
	s := &server{scheduler: scheduler, access: auth, host: addr.String(), ctx: ctx}
	return s.handler(), nil
}

func (s *server) handler() http.Handler {
	static, _ := fs.Sub(assets, "static")
	files := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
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
	Review                                          collaboration.Review
	ID, Text, Agent, Provider, Model, Workflow, Cwd string
	Member                                          collaboration.AgentState
	Task                                            collaboration.Task
	Create                                          bool
	Limit                                           int
	Tags                                            []string
	Catalog                                         collaboration.Catalog
}

func (s *server) action(action string, in request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, s.ctx.Err()
	}
	e := s.scheduler.Engine
	switch action {
	case "state":
		return s.state(in.ID)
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
		facts, err := knowledge.Conditions(in.Task.Conditions)
		if err != nil {
			return nil, err
		}
		return c.Resources.Resolve(in.Text, c.Agents[in.Agent].Knowledge, facts), nil
	case "new":
		return e.NewSession(s.ctx, collaboration.NewSessionOptions{Agent: in.Agent, Provider: in.Provider, Model: in.Model, Workflow: in.Workflow, Cwd: in.Cwd, Title: in.Text})
	case "usage":
		return e.Events(in.ID)
	case "child":
		return e.NewChild(in.ID, in.Task, in.Cwd, in.Workflow)
	case "task":
		return true, s.scheduler.SetTask(in.ID, in.Task)
	case "ask":
		return true, s.scheduler.Start(in.ID, in.Agent, in.Text)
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
	case "member":
		return true, e.SaveAgent(in.ID, in.Agent, in.Member, in.Create)
	case "team":
		return true, e.SetTeam(in.ID, in.Limit, in.Tags)
	case "rename":
		return true, e.RenameSession(in.ID, in.Text)
	case "agent":
		return true, e.SetDefaultAgent(in.ID, in.Agent)
	case "provider":
		return true, e.SwitchProvider(in.ID, in.Agent, in.Provider, in.Model)
	case "workflow":
		return true, e.SetWorkflow(in.ID, in.Workflow)
	}
	return nil, errors.New("unknown action")
}
