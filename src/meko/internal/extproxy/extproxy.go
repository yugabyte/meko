// Package extproxy serves an extension's web UI at /ext/<name>/ on Meko's port: it passes each
// request to the unix socket the extension listens on, with the prefix stripped, and keeps the
// WebSockets it upgrades, so Meko closes them when it stops or the web UI is turned off (CloseAll). An
// extension renamed in Meko is served at one of its paths, the one its page is built for (Prefix), and
// the others redirect there.
//
// The extension trusts every request on its socket (only the user who runs Meko can connect to it),
// so what reaches it is only what Meko let in. The browser's Host and Origin are passed
// as they are, so the extension's own same-origin checks still hold; its Cookie header (the host's
// cookies, none of them the extension's) is dropped, and no X-Forwarded-* headers are added.
package extproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Proxy serves one extension.
type Proxy struct {
	Name  string // its catalog name, as in /ext/<name>/
	Title string // what people call it
	// Old are its names before (Kode's agentk), whose paths it answers too.
	Old []string
	// Prefix, if set, is the path it's served at ("/ext/<name>/" or "/ext/<old name>/"); others of its
	// paths redirect there. Unset, it's /ext/<name>/.
	Prefix func() string
	socket func() string
	// OnGone, if set, hears that the socket it was given is gone or refuses connections (the
	// extension stopped, or its home moved), so the next request asks where it listens again.
	OnGone func()
	log    *slog.Logger
	rp     *httputil.ReverseProxy
	tr     *http.Transport

	mu    sync.Mutex
	conns map[net.Conn]struct{} // the upgraded connections still open
}

// New returns the proxy for an extension whose socket's path socket reports ("" while unknown).
func New(name, title string, socket func() string, log *slog.Logger) *Proxy {
	p := &Proxy{Name: name, Title: title, socket: socket, log: log, conns: map[net.Conn]struct{}{}}
	p.tr = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			path := p.socket()
			if path == "" {
				return nil, errNoSocket
			}
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns: 16, IdleConnTimeout: 90 * time.Second,
	}
	p.rp = &httputil.ReverseProxy{
		Rewrite:   p.rewrite,
		Transport: p.tr,
		// Streams (a log, a long poll) reach the browser as they're written.
		FlushInterval: -1,
		ErrorHandler:  p.unavailable,
	}
	return p
}

var errNoSocket = errors.New("the extension hasn't said where it listens")

// Path is where browsers find it: /ext/<name>/, or its Prefix.
func (p *Proxy) Path() string {
	if p.Prefix != nil {
		if s := p.Prefix(); s != "" {
			return s
		}
	}
	return "/ext/" + p.Name + "/"
}

// Serves reports whether name is its name or one of its old ones, as in /ext/<name>/.
func (p *Proxy) Serves(name string) bool { return name == p.Name || slices.Contains(p.Old, name) }

// Available reports whether the extension answers on its socket: a socket file an extension left
// when it died refuses the connection, and is forgotten as a gone one is.
func (p *Proxy) Available() bool {
	path := p.socket()
	if path == "" {
		return false
	}
	if !Answers(path) {
		p.gone()
		return false
	}
	return true
}

// Answers reports whether something accepts connections on the unix socket at path.
func Answers(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return false
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// NotifyPath is where an extension hears that something it reads from Meko changed: Meko posts
// {"what": "<thing>"} there on its socket (docs/web.md). An extension that doesn't know the path
// answers 404, which is fine.
const NotifyPath = "/_meko/changed"

// NotifyTimeout bounds one notification.
const NotifyTimeout = 5 * time.Second

// Notify tells a running extension that what changed: a POST of {"what": what} to NotifyPath on its
// socket, with no Origin (the extension trusts its socket). It does nothing while the extension
// isn't answering, and reports only failures to reach it.
func (p *Proxy) Notify(ctx context.Context, what string) error {
	if !p.Available() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, NotifyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+NotifyPath,
		strings.NewReader(fmt.Sprintf(`{"what":%q}`, what)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.tr.RoundTrip(req)
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	return nil
}

func (p *Proxy) gone() {
	if p.OnGone != nil {
		p.OnGone()
	}
}

// PrefixHeader names the path Meko served a request under (/ext/kode/), so the extension's page can
// be built for it: its <base href>. An older Meko sends none.
const PrefixHeader = "X-Meko-Prefix"

// rewrite strips the prefix and keeps the browser's Host and Origin. ReverseProxy has already
// removed hop-by-hop headers and any X-Forwarded-* the browser sent, and adds none in this mode.
func (p *Proxy) rewrite(r *httputil.ProxyRequest) {
	prefix := strings.TrimSuffix(p.Path(), "/")
	r.Out.URL.Scheme, r.Out.URL.Host = "http", p.Name
	r.Out.URL.Path = strip(r.In.URL.Path, prefix)
	if r.In.URL.RawPath != "" {
		r.Out.URL.RawPath = strip(r.In.URL.RawPath, prefix)
	}
	r.Out.Host = r.In.Host
	for _, h := range []string{"Cookie", "Authorization", "Forwarded", "X-Real-Ip"} {
		r.Out.Header.Del(h)
	}
}

func strip(path, prefix string) string {
	rest := strings.TrimPrefix(path, prefix)
	if rest == "" || rest[0] != '/' {
		return "/" + rest
	}
	return rest
}

// unavailable answers when the extension can't be reached: a short page for a browser, the API's
// envelope for a script.
func (p *Proxy) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	p.log.Warn("extension unavailable", "extension", p.Name, "error", err)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		p.gone()
	}
	msg := fmt.Sprintf("%s isn't answering. Start it with meko start (or %s start), then reload.", p.Title, p.Name)
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><meta name=viewport content=\"width=device-width\">"+
			"<title>%s</title><body style=\"font:16px system-ui;margin:2rem;max-width:40rem\"><h1>%s</h1><p>%s</p>",
			html.EscapeString(p.Title), html.EscapeString(p.Title)+" isn't running", html.EscapeString(msg))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadGateway)
	_, _ = fmt.Fprintf(w, `{"error":{"code":"EXTENSION_UNAVAILABLE","message":%q}}`, msg)
}

// ServeHTTP passes a request on. The caller has checked who sent it. A request on another of its
// paths is sent to the one it's served at, with the rest of the path and the query: a temporary
// redirect, never cached, since which path that is follows the release that runs (an update, or a
// rollback, turns it around). The request goes on with PrefixHeader naming the path it came in on.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	at := p.Path()
	if !strings.HasPrefix(r.URL.Path, at) {
		for _, n := range append([]string{p.Name}, p.Old...) {
			if rest, ok := strings.CutPrefix(r.URL.Path, "/ext/"+n+"/"); ok {
				u := url.URL{Path: at + rest, RawQuery: r.URL.RawQuery}
				w.Header().Set("Cache-Control", "no-store")
				http.Redirect(w, r, u.String(), http.StatusTemporaryRedirect)
				return
			}
		}
	}
	r.Header.Set(PrefixHeader, at)
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		sess, _ := r.Context().Value(sessionKey{}).(session)
		w = &tracking{ResponseWriter: w, track: func(c net.Conn) net.Conn { return p.track(c, sess) }}
	}
	p.rp.ServeHTTP(w, r)
}

type sessionKey struct{}

// session is the browser session a request came in with: id is its key, and valid reports whether
// it's still live.
type session struct {
	id    string
	valid func() bool
}

// WithSession marks r as sent under the browser session id, so a WebSocket it upgrades ends with
// that session (CloseSession, CloseSessions). valid is asked once the connection is tracked: a
// session ended while the upgrade was under way closes it there, since ending a session deletes it
// before it closes its connections.
func WithSession(r *http.Request, id string, valid func() bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionKey{}, session{id: id, valid: valid}))
}

// CloseSession closes the WebSockets upgraded under the session id: that browser signed out.
func (p *Proxy) CloseSession(id string) {
	if id != "" {
		p.closeWhere(func(c *trackedConn) bool { return c.session == id })
	}
}

// CloseSessions closes every WebSocket upgraded under a session: the sessions all ended (a Meko
// Cloud link change). Those opened without one, from this computer, stay open.
func (p *Proxy) CloseSessions() {
	p.closeWhere(func(c *trackedConn) bool { return c.session != "" })
}

func (p *Proxy) closeWhere(match func(*trackedConn) bool) {
	p.mu.Lock()
	var closing []net.Conn
	for c := range p.conns {
		if tc, ok := c.(*trackedConn); ok && match(tc) {
			closing = append(closing, c)
		}
	}
	p.mu.Unlock()
	for _, c := range closing {
		_ = c.Close()
	}
}

// CloseAll closes the WebSockets the proxy upgraded: a server's shutdown doesn't, since
// they're hijacked from its server, so without this one would outlive meko ui stop.
func (p *Proxy) CloseAll() {
	p.mu.Lock()
	closing := make([]net.Conn, 0, len(p.conns))
	for c := range p.conns {
		closing = append(closing, c)
	}
	p.mu.Unlock()
	for _, c := range closing {
		_ = c.Close()
	}
}

func (p *Proxy) track(c net.Conn, sess session) net.Conn {
	tc := &trackedConn{Conn: c, session: sess.id}
	tc.done = func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.conns, tc)
	}
	p.mu.Lock()
	p.conns[tc] = struct{}{}
	p.mu.Unlock()
	// Tracked first, then checked: a session ended meanwhile was either deleted before this check
	// or closes this connection after it.
	if sess.valid != nil && !sess.valid() {
		_ = tc.Close()
	}
	return tc
}

// tracking hands the proxy's hijacked connection to track.
type tracking struct {
	http.ResponseWriter
	track func(net.Conn) net.Conn
}

func (t *tracking) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(t.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	return t.track(c), rw, nil
}

func (t *tracking) Unwrap() http.ResponseWriter { return t.ResponseWriter }

type trackedConn struct {
	net.Conn
	session string // the browser session it was upgraded under, or "" for none
	once    sync.Once
	done    func()
}

func (c *trackedConn) Close() error {
	c.once.Do(c.done)
	return c.Conn.Close()
}

// RedirectToSlash sends /ext/<name> to /ext/<name>/, so the page's relative URLs resolve.
func RedirectToSlash(w http.ResponseWriter, r *http.Request) {
	u := url.URL{Path: r.URL.Path + "/", RawQuery: r.URL.RawQuery}
	http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
}
