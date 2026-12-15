package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// guard is what every response goes through, as Present's server does it: a change (any method
// but GET and HEAD) only from this origin's own pages, no framing, and nothing under /api/ kept by
// a cache. Meko's proxy at /ext/db-migrate/ passes the browser's Host and Origin on, so the check
// holds there and on DB_MIGRATE_ADDR alike. The CLI and the MCP send no Origin and pass.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store") // a handler may still set its own
		} else {
			h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameSite(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cross-origin request refused."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameSite reports whether a browser's request came from no other site's page: Sec-Fetch-Site,
// when sent, is same-origin or none, and an Origin, when sent, is this host. Meko's own check
// (SameSite in src/meko/internal/server/local.go), here since DB Migrate is a module of its own.
func sameSite(r *http.Request) bool {
	if site := r.Header.Values("Sec-Fetch-Site"); len(site) > 0 && site[0] != "same-origin" && site[0] != "none" {
		return false
	}
	if o := r.Header.Values("Origin"); len(o) > 0 {
		u, err := url.Parse(o[0])
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

// loopbackOnly refuses a request on the TCP listener whose Host isn't this computer's, so a page
// on another site can't reach it under its own name (DNS rebinding).
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "DB Migrate answers only at localhost, 127.0.0.1 or [::1]."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackHost(host string) bool {
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	switch strings.ToLower(strings.Trim(name, "[]")) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
