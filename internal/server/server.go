// Package server assembles the API service without local executable adapters.
package server

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/storage"
	"loom/internal/server/collaboration"
	"loom/internal/server/config"
	"loom/internal/server/knowledge"
	"loom/internal/server/policies/context/recent"
	"loom/internal/server/policies/context/sender"
	"loom/internal/server/policies/coordination/owner"
	"loom/internal/server/policies/interaction/hybrid"
	"loom/internal/server/policies/interaction/standard"
	"loom/internal/server/runtimemanager"
	"loom/internal/server/store"
	"loom/internal/server/transport/http"
	"loom/internal/server/transport/mcp"
	"loom/internal/server/transport/webapi"
)

func newHandler(ctx context.Context, eng *collaboration.Engine, addr *net.TCPAddr, origin string) (http.Handler, error) {
	web, err := webapi.NewHandler(ctx, eng, addr, origin)
	if err != nil {
		return nil, err
	}
	origin = strings.TrimSuffix(origin, "/")
	return httptransport.Routes(addr.String(), func() string { return origin }, web, mcptransport.New(eng, eng.SendTools())), nil
}

func Run(args []string) int {
	flags := flag.NewFlagSet("loom-server", flag.ContinueOnError)
	home := flags.String("home", config.HomeFromEnv(), "server data directory")
	host := flags.String("host", "0.0.0.0", "IPv4 listen address")
	port := flags.Int("port", 7331, "listen port (0 for automatic)")
	origin := flags.String("origin", "", "allowed external HTTP(S) origin for a reverse proxy")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil || flags.NArg() != 0 {
		return 2
	}
	ip := net.ParseIP(*host).To4()
	if ip == nil {
		fmt.Fprintln(os.Stderr, "--host must be an IPv4 address")
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "loom-server:", err); return 1 }
	var endpoints runtimemanager.Endpoints
	raw, listen := os.Getenv("LOOM_RUNTIME_TOKENS"), os.Getenv("LOOM_RUNTIME_LISTEN")
	os.Unsetenv("LOOM_RUNTIME_TOKENS")
	if raw != "" || listen != "" {
		var err error
		endpoints, err = runtimemanager.Configure(raw)
		if err != nil {
			return fail(err)
		}
		if listen == "" {
			listen = "127.0.0.1:7443"
		}
	}
	names := make([]string, 0, len(endpoints))
	runners := map[string]protocol.Executor{}
	for name, ep := range endpoints {
		names = append(names, name)
		runners[name] = ep
	}
	cfg, err := config.LoadServer(*home, names)
	if err != nil {
		return fail(err)
	}
	st, err := store.New(cfg.Home)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	eng := collaboration.New(ctx, cfg, st, runners, knowledge.NewWorkflows(cfg.Paths.Workflows),
		recent.Policy{}, hybrid.Policy{},
		collaboration.WithInteraction(standard.Policy{}),
		collaboration.WithContextSelection(sender.Policy{}),
		collaboration.WithCoordination(owner.Policy{}),
	)

	scheduler := eng.Scheduler
	defer scheduler.Close()

	catalog, err := eng.Catalog()
	if err != nil {
		return fail(err)
	}
	eng.ConfigureMachines(catalog)
	storageURL, key := os.Getenv("LOOM_STORAGE_URL"), os.Getenv("LOOM_STORAGE_TOKEN")
	if storageURL != "" && key == "" {
		return fail(errors.New("missing LOOM_STORAGE_TOKEN"))
	}
	for _, endpoint := range endpoints {
		if storageURL != "" {
			endpoint.Storage = &storage.Access{URL: storageURL, Writer: storage.RuntimeKey(key)}
			endpoint.ReadGrant = func(id string) string {
				return storage.Grant(key, "GET /v1/artifacts/"+id+"/content", time.Now().Add(30*time.Minute))
			}
		}
		if err := endpoint.Bind(cfg.Home); err != nil {
			return fail(err)
		}
		endpoint.Reconcile = func(reports []protocol.Frame) ([]protocol.Frame, error) {
			return scheduler.Reconcile(endpoint.Name(), reports)
		}
		endpoint.OnRecoveryChange(func() {
			if err := scheduler.Restore(); err != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "恢复调度失败", err)
			}
		})
	}
	if len(endpoints) > 0 {
		closeListener, err := endpoints.Listen(listen)
		if err != nil {
			return fail(err)
		}
		defer closeListener()
	}

	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: *port})
	if err != nil {
		return fail(err)
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)
	handler, err := newHandler(ctx, eng, addr, *origin)
	if err != nil {
		return fail(err)
	}
	if err := scheduler.Restore(); err != nil {
		return fail(err)
	}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case at := <-ticker.C:
				if err := eng.Tick(at); err != nil {
					fmt.Fprintln(os.Stderr, "计划处理失败", err)
				}
			}
		}
	}()
	if ip.IsUnspecified() {
		fmt.Printf("Loom · listening on %s · http://127.0.0.1:%d\n", addr, addr.Port)
	} else {
		fmt.Printf("Loom · http://%s\n", addr)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		deadline, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := srv.Shutdown(deadline); err != nil {
			_ = srv.Close()
		}
	}()
	err = srv.Serve(ln)
	cancel()
	<-stopped
	if !errors.Is(err, http.ErrServerClosed) {
		return fail(err)
	}
	return 0
}
