package cli

import (
	"context"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/meko/internal/config"
	"github.com/yugabyte/meko/src/meko/internal/paths"
	"github.com/yugabyte/meko/src/meko/internal/server"
	"github.com/yugabyte/meko/src/meko/internal/store"
)

// A link change made with no server running ends the browsers' sessions too.
func TestEndSessions(t *testing.T) {
	ctx := context.Background()
	l := paths.New(t.TempDir())
	if err := endSessions(ctx, l); err != nil {
		t.Fatalf("no database yet: %v", err)
	}
	st, err := store.Open(l.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = st.CreateSession(ctx, "sha", time.Now().Add(time.Hour), "", ""); err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	if err = endSessions(ctx, l); err != nil {
		t.Fatal(err)
	}
	if st, err = store.Open(l.DB); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if ok, err := st.SessionValid(ctx, "sha", time.Now()); ok || err != nil {
		t.Fatalf("session still valid after endSessions: %v", err)
	}
}

// meko ui opens this computer's own address while remote access asks other computers to sign in,
// so the owner here never meets the sign-in page; else the server's link. Both the sign-in mode
// and the port are the running server's (its status), whatever config.toml says.
func TestLocalUILink(t *testing.T) {
	remote := func(signin string) server.StatusReply {
		return server.StatusReply{Port: 7123,
			Web: &server.WebStatus{URL: "https://my-meko.example:7123", Access: config.AccessRemote, SignIn: signin}}
	}
	link := "https://my-meko.example:7123/"
	if got := localUILink(remote(config.SignInCloud), link); got != "http://127.0.0.1:7123/" {
		t.Errorf("remote with sign-in: %q", got)
	}
	// A port from --port or the service's MEKO_PORT is the one the server reports.
	moved := remote(config.SignInCloud)
	moved.Port = 9555
	if got := localUILink(moved, link); got != "http://127.0.0.1:9555/" {
		t.Errorf("server on another port: %q", got)
	}
	for _, signin := range []string{config.SignInNone, ""} { // "" is an older Meko, with no sign-in
		if got := localUILink(remote(signin), link); got != link {
			t.Errorf("remote without sign-in (%q): %q", signin, got)
		}
	}
	local := server.StatusReply{Port: 7123,
		Web: &server.WebStatus{URL: "http://127.0.0.1:7123", Access: config.AccessLocal, SignIn: config.SignInCloud}}
	if got := localUILink(local, local.Web.URL+"/"); got != local.Web.URL+"/" {
		t.Errorf("local access: %q", got)
	}
}
