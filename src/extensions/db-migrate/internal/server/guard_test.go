package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A change from another site's page is refused; one from this origin's pages, or from a client
// that sends no Origin (the CLI, the MCP), goes through. Every response refuses framing.
func TestGuard(t *testing.T) {
	ok := guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	for _, c := range []struct {
		name, method, host string
		hdr                map[string]string
		want               int
	}{
		{"cross-site POST", "POST", "127.0.0.1:17790", map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, 403},
		{"cross-site POST, no fetch metadata", "POST", "127.0.0.1:17790", map[string]string{"Origin": "https://evil.example"}, 403},
		{"form POST from a sibling site", "POST", "localhost:4000", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"same-origin POST", "POST", "127.0.0.1:17790", map[string]string{"Origin": "http://127.0.0.1:17790", "Sec-Fetch-Site": "same-origin"}, 200},
		{"same-origin POST through Meko", "DELETE", "meko.example:8443", map[string]string{"Origin": "https://meko.example:8443", "Sec-Fetch-Site": "same-origin"}, 200},
		{"CLI POST", "POST", "unix", nil, 200},
		{"cross-site GET", "GET", "127.0.0.1:17790", map[string]string{"Sec-Fetch-Site": "cross-site"}, 200},
	} {
		r := httptest.NewRequest(c.method, "/api/reset", strings.NewReader("{}"))
		r.Host = c.host
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		ok.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
		for k, v := range map[string]string{"X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store"} {
			if got := w.Header().Get(k); got != v {
				t.Errorf("%s: %s %q, want %q", c.name, k, got, v)
			}
		}
	}
	w := httptest.NewRecorder()
	ok.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if got := w.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
		t.Errorf("page CSP %q", got)
	}
}

// The TCP listener answers only to this computer's names.
func TestLoopbackOnly(t *testing.T) {
	h := loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for host, want := range map[string]int{"127.0.0.1:17790": 200, "localhost:17790": 200, "[::1]:17790": 200, "LOCALHOST": 200, "evil.example:17790": 403, "10.0.0.5:17790": 403} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %s: %d, want %d", host, w.Code, want)
		}
	}
}

// An unknown API path is a JSON 404, not the UI's page.
func TestUnknownAPIRoute(t *testing.T) {
	h := (&Server{}).Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/nope", nil))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"no such API route"`) || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Errorf("GET /api/nope: %d %s %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/databases/x", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>DB Migrate</title>") {
		t.Errorf("a UI route: %d %q", w.Code, w.Body.String())
	}
}
