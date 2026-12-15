package orchestrator

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/testdb"
)

// A blocked project starts no stage (Reset and DeleteProject block while they delete), and a
// cancelled migration's stage is stopped and doesn't bring it back when it ends.
func TestBlockAndStop(t *testing.T) {
	ctx := mf.WithProject(mf.WithActor(context.Background(), "person:alice"), "acme")
	cfg, st, rdb := testdb.Open(t)
	fake, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	ts := &tasks.Store{St: st}
	e := mf.NewEnv(cfg, st, fake, &llm.Client{Backend: ts})
	e.Rules, e.Tasks = rdb, ts
	if _, err := e.EnsurePacks(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.CreateProject(ctx, "acme", ""); err != nil {
		t.Fatal(err)
	}
	pol, err := e.Pack(ctx, e.PolicyPack("acme"))
	if err != nil {
		t.Fatal(err)
	}
	rc := runctx.Default()
	rc.Version = 1
	if _, _, err := e.WritePointer(ctx, pol, "", meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "1", "scope": "org"}, Summary: "run context v1"}, "run_context.json", rc); err != nil {
		t.Fatal(err)
	}
	m, err := stages.Submit(ctx, e, stages.SubmitReq{Project: "acme", Fleet: "demo", Dir: "../../demo/fleet/inventory"})
	if err != nil {
		t.Fatal(err)
	}
	status := func() string {
		var s string
		_ = st.DB.QueryRow(ctx, "select status from migrations where id=$1", m.ID).Scan(&s)
		return s
	}
	o := &Orchestrator{Env: e, Tasks: ts, active: map[string]work{}, wake: make(chan struct{}, 1)}

	for _, project := range []string{"", "acme"} {
		unblock := o.Block(project)
		if err := o.cycleProject(ctx, "acme"); err != nil {
			t.Fatal(err)
		}
		if len(o.active) != 0 || status() != stages.Submitted {
			t.Fatalf("blocked %q: a stage started (%v, %s)", project, o.active, status())
		}
		unblock()
	}

	defer o.Block("other")() // another project's block doesn't hold this one
	if err := o.cycleProject(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	o.mu.Lock()
	_, started := o.active[m.ID]
	o.mu.Unlock()
	if !started {
		t.Fatalf("the stage didn't start once unblocked: %s", status())
	}
	// As Factory.Cancel does.
	if _, err := st.DB.Exec(ctx, "update migrations set status='CANCELLED' where id=$1", m.ID); err != nil {
		t.Fatal(err)
	}
	o.Stop(m.ID)
	for i := 0; ; i++ {
		o.mu.Lock()
		n := len(o.active)
		o.mu.Unlock()
		if n == 0 {
			break
		}
		if i > 400 {
			t.Fatal("the stage didn't stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the stage's last writes, after it leaves active
	if s := status(); s != stages.Cancelled {
		t.Fatalf("a cancelled migration came back as %s", s)
	}
}
