package meko

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A tool that changes something is retried only when the server didn't do the request (429, 503,
// or it couldn't be reached): after a 500 it may have, so a create never runs twice. A read is
// retried after any of them.
func TestCallRetries(t *testing.T) {
	defer func(d time.Duration) { retryDelay = d }(retryDelay)
	retryDelay = time.Millisecond
	var calls, fails, status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls <= fails {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": map[string]any{"content": []map[string]any{{"type": "text", "text": `{"ok": true}`}}}})
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/mcp", Token: "test-token", HTTP: srv.Client()}
	for _, tc := range []struct {
		tool   string
		status int
		calls  int
		ok     bool
	}{
		{"amp_cluster_create", http.StatusInternalServerError, 1, false},
		{"amp_cluster_create", http.StatusServiceUnavailable, 2, true},
		{"datapack_create", http.StatusTooManyRequests, 2, true},
		{"datapack_list", http.StatusInternalServerError, 2, true},
		{"memory_get_by_id", http.StatusBadGateway, 2, true},
	} {
		calls, fails, status = 0, 1, tc.status
		_, err := c.Call(context.Background(), tc.tool, nil)
		if calls != tc.calls || (err == nil) != tc.ok {
			t.Errorf("%s after HTTP %d: %d calls, err %v; want %d calls, ok %v", tc.tool, tc.status, calls, err, tc.calls, tc.ok)
		}
	}
	// Nothing listening: the request never reached a server, so even a create is retried.
	srv.Close()
	start := time.Now()
	if _, err := c.Call(context.Background(), "memory_add", nil); err == nil {
		t.Fatal("memory_add with no server succeeded")
	}
	if time.Since(start) < 5*time.Millisecond {
		t.Error("a dial error wasn't retried")
	}
}
