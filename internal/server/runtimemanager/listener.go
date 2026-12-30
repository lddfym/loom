package runtimemanager

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

type Endpoints map[string]*Endpoint

var runtimeName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

func Configure(raw string) (Endpoints, error) {
	var tokens map[string]string
	if err := json.Unmarshal([]byte(raw), &tokens); err != nil || len(tokens) == 0 {
		return nil, errors.New("set LOOM_RUNTIME_TOKENS to a JSON object of runtime names and tokens")
	}
	endpoints := Endpoints{}
	used := map[string]bool{}
	for name, token := range tokens {
		if !runtimeName.MatchString(name) {
			return nil, fmt.Errorf("invalid runtime name %q", name)
		}
		if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") || used[token] {
			return nil, fmt.Errorf("runtime %q needs a unique token of at least 32 characters", name)
		}
		used[token] = true
		endpoints[name] = New(name, token)
	}
	return endpoints, nil
}

// Serve only the task protocol on this listener. The browser and session
// APIs always use their own listener.
func (endpoints Endpoints) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ep := endpoints[r.Header.Get("X-Loom-Runtime")]
	if ep == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ep.ServeHTTP(w, r)
}

func (endpoints Endpoints) Listen(listen string) (func(), error) {
	ln, err := runtimeListener(listen, os.Getenv("LOOM_RUNTIME_CERT"), os.Getenv("LOOM_RUNTIME_KEY"))
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: endpoints, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second}
	fmt.Fprintln(os.Stderr, "Loom runtime API ·", ln.Addr())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "runtime API:", err)
		}
	}()
	return func() {
		_ = srv.Close()
		for _, ep := range endpoints {
			ep.shutdown()
		}
		<-done
	}, nil
}

func runtimeListener(addr, cert, key string) (net.Listener, error) {
	if cert != "" || key != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, err
		}
		return tls.Listen("tcp", addr, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("non-loopback runtime listener requires LOOM_RUNTIME_CERT and LOOM_RUNTIME_KEY")
	}
	return net.Listen("tcp", addr)
}
