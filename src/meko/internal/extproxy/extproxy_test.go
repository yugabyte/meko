package extproxy

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A socket that's gone (the extension stopped, or its home moved) is forgotten, so the next request
// asks where the extension listens again; the browser is told it isn't running.
func TestGoneSocketIsForgotten(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "xp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	gone := 0
	p := New("kode", "Kode", func() string { return filepath.Join(dir, "web.sock") }, slog.New(slog.DiscardHandler))
	p.OnGone = func() { gone++ }
	if p.Available() || gone != 1 {
		t.Fatalf("available with no socket, or not forgotten (%d)", gone)
	}
	req := httptest.NewRequest(http.MethodGet, "/ext/kode/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || gone != 2 {
		t.Fatalf("request to a gone socket: %d, forgotten %d times", rec.Code, gone)
	}
}

// A socket file left by an extension that died refuses connections: it isn't available, and it's
// forgotten; a listening one is available.
func TestALeftOverSocketIsNotAvailable(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "xp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "web.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	gone := 0
	p := New("kode", "Kode", func() string { return sock }, slog.New(slog.DiscardHandler))
	p.OnGone = func() { gone++ }
	if !p.Available() || gone != 0 {
		t.Fatalf("a listening socket isn't available (forgotten %d times)", gone)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		t.Fatalf("not a unix listener: %T", ln)
	}
	ul.SetUnlinkOnClose(false)
	_ = ul.Close()
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("the socket file went with the listener: %v", err)
	}
	if p.Available() || gone != 1 {
		t.Errorf("a left-over socket file is available, or not forgotten (%d)", gone)
	}
}

// Served at the path its release names, the other of its paths sends a browser there, uncached;
// the request goes on with the path it was served under.
func TestServesAtItsPathAndRedirectsTheOther(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "xp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "web.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := r.URL.Path + " " + r.Header.Get(PrefixHeader)
		_, _ = w.Write([]byte(reply)) //nolint:gosec // G705: a test server's plain-text reply
	}), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	at := "/ext/agentk/"
	p := New("kode", "Kode", func() string { return sock }, slog.New(slog.DiscardHandler))
	p.Old, p.Prefix = []string{"agentk"}, func() string { return at }
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	if rec := get("/ext/agentk/p/1"); rec.Code != 200 || rec.Body.String() != "/p/1 /ext/agentk/" {
		t.Errorf("at its old path: %d %q", rec.Code, rec.Body.String())
	}
	rec := get("/ext/kode/p/1?x=1")
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/ext/agentk/p/1?x=1" ||
		rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("the other path: %d %q %q", rec.Code, rec.Header().Get("Location"), rec.Header().Get("Cache-Control"))
	}
	at = "/ext/kode/"
	if rec := get("/ext/kode/p/1"); rec.Code != 200 || rec.Body.String() != "/p/1 /ext/kode/" {
		t.Errorf("after the update: %d %q", rec.Code, rec.Body.String())
	}
	if rec := get("/ext/agentk/x"); rec.Code != http.StatusTemporaryRedirect ||
		rec.Header().Get("Location") != "/ext/kode/x" {
		t.Errorf("the old path after the update: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// A WebSocket ends with the browser session it was upgraded under: signing out closes that
// session's (CloseSession), every session ending closes all of them but this computer's own,
// opened without one (CloseSessions), and a session ended while the upgrade was under way closes it
// as soon as it's tracked.
func TestWebSocketsEndWithTheirSession(t *testing.T) {
	p := New("kode", "Kode", func() string { return "" }, slog.New(slog.DiscardHandler))
	open := func(sess session) net.Conn {
		c, peer := net.Pipe()
		t.Cleanup(func() { _ = peer.Close() })
		return p.track(c, sess)
	}
	tracked := func(c net.Conn) bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		_, ok := p.conns[c]
		return ok
	}
	alice, bob, local := open(session{id: "alice"}), open(session{id: "bob"}), open(session{})

	p.CloseSession("alice")
	if tracked(alice) || !tracked(bob) || !tracked(local) {
		t.Fatalf("after alice signed out: alice %v, bob %v, local %v", tracked(alice), tracked(bob), tracked(local))
	}
	p.CloseSession("") // no session names none of them
	if !tracked(bob) || !tracked(local) {
		t.Fatal(`CloseSession("") closed a connection`)
	}
	p.CloseSessions()
	if tracked(bob) || !tracked(local) {
		t.Fatalf("after every session ended: bob %v, local %v", tracked(bob), tracked(local))
	}

	if late := open(session{id: "carol", valid: func() bool { return false }}); tracked(late) {
		t.Fatal("a WebSocket whose session ended during the upgrade stayed open")
	}
	if live := open(session{id: "dave", valid: func() bool { return true }}); !tracked(live) {
		t.Fatal("a WebSocket with a live session was closed")
	}
}
