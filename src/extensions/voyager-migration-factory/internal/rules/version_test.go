package rules

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/testdb"
)

// A second rule for a signature in the same scope is the next version and supersedes the first; a
// lookup (and Covering) then sees only the new one. Other scopes and migrations are untouched.
func TestWriteVersionsSupersede(t *testing.T) {
	ctx := context.Background()
	cfg, st, rdb := testdb.Open(t)
	f, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	env := mf.NewEnv(cfg, st, f, nil)
	env.Rules = rdb
	if _, err := env.EnsurePacks(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.CreateProject(ctx, "acme", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.EnsureFleet(ctx, "acme", "demo"); err != nil {
		t.Fatal(err)
	}
	const sig = "sqlserver:proc:pattern=merge"
	fleet := env.FleetPack("demo")
	w := func(scope, mig, summary string) string {
		id, err := Write(ctx, env, fleet, "", Rule{Signature: sig, Category: "pattern", Version: 1, Scope: scope, Fleet: "demo", MigrationID: mig, Summary: summary, Source: "review"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	f1 := w("fleet", "", "first")
	f2 := w("fleet", "", "second")
	p1 := w("private", "demo/a", "private a")
	w("private", "demo/b", "private b")

	all, err := ListLearned(ctx, env, "sig=$1", sig)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Learned{}
	for _, l := range all {
		got[l.MemoryID] = l
	}
	if got[f1].Superseded != f2 || got[f2].Superseded != "" || got[f2].V != 2 {
		t.Fatalf("fleet versions: first %+v, second %+v", got[f1], got[f2])
	}
	if got[p1].Superseded != "" || got[p1].V != 1 {
		t.Fatalf("a private rule of another migration was versioned: %+v", got[p1])
	}
	c, err := Covering(ctx, env, "demo", "demo/c", sig)
	if err != nil || c == nil || c.MemoryID != f2 {
		t.Fatalf("Covering for another migration = %+v, %v; want the fleet v2 %s", c, err, f2)
	}
	if c, _ := Covering(ctx, env, "demo", "demo/a", sig); c == nil || c.MemoryID != p1 {
		t.Fatalf("Covering for demo/a = %+v; want its private rule %s", c, p1)
	}
	if c, _ := Covering(ctx, env, "demo", "demo/a", "sqlserver:proc:pattern=none"); c != nil {
		t.Fatalf("Covering for an unknown signature = %+v; want nil", c)
	}
}
