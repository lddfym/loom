// Package httptransport owns the shared listener boundary. Each protocol
// authenticates its own caller after the same host and origin checks.
package httptransport

import (
	"net"
	"net/http"
	"strings"
)

func Routes(host string, external func() string, web, tools http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		var next http.Handler
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/"):
			next = web
		case r.URL.Path == "/mcp" && tools != nil:
			next = tools
		default:
			http.NotFound(w, r)
			return
		}
		local := host
		if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			local = addr.String()
		}
		origin := r.Header.Get("Origin")
		direct := r.Host == local && (origin == "" || origin == "http://"+local)
		proxyOrigin := external()
		proxy := proxyOrigin != "" && (proxyOrigin == "http://"+r.Host || proxyOrigin == "https://"+r.Host) && (origin == "" || origin == proxyOrigin)
		if len(r.Header.Values("Origin")) > 1 || (!direct && !proxy) {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}
