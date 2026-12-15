package factory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
)

const sampleDir = "../../demo/fleet/inventory"

// A project has its own policy, fleets and listings; another project sees none of them, and
// deleting one leaves the other, and the shared rules, alone.
func TestProjectsKeepTheirOwn(t *testing.T) {
	alice := mf.WithActor(context.Background(), "person:alice")
	f, fake := targetFactory(t) // has project "acme"
	if _, err := f.CreateProject(alice, "retail", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateProject(alice, "retail", "", ""); err == nil {
		t.Fatal("a second project of the same name was made")
	}
	if _, err := f.SetPolicy(alice, "project", "retail", "", "concurrency.worker_slots", "9"); err != nil {
		t.Fatal(err)
	}
	// A project made from another's policy starts with it; the first project keeps the default.
	if _, err := f.CreateProject(alice, "copy", "", "retail"); err != nil {
		t.Fatal(err)
	}
	for project, want := range map[string]int{"retail": 9, "copy": 9} {
		pol, err := f.Policy(alice, project, "")
		if err != nil || pol.RC.Concurrency.WorkerSlots != want {
			t.Fatalf("policy of %s: slots %d, %v", project, pol.RC.Concurrency.WorkerSlots, err)
		}
	}
	if pol, _ := f.Policy(alice, "copy", ""); pol.OrgVersion != 1 {
		t.Fatalf("a copied policy starts at v%d", pol.OrgVersion)
	}

	if _, err := stages.Submit(alice, f.Env, stages.SubmitReq{Project: "retail", Fleet: "stores", Dir: sampleDir}); err != nil {
		t.Fatal(err)
	}
	// With several projects a new fleet must say whose it is; an existing one already does.
	if _, err := stages.Submit(alice, f.Env, stages.SubmitReq{Fleet: "new", Dir: sampleDir}); err == nil || !strings.Contains(err.Error(), "which project") {
		t.Fatalf("a new fleet with no project: %v", err)
	}
	if _, err := stages.Submit(alice, f.Env, stages.SubmitReq{Project: "copy", Fleet: "stores", Dir: sampleDir}); err == nil || !strings.Contains(err.Error(), "belongs to project retail") {
		t.Fatalf("a fleet in a second project: %v", err)
	}
	if _, err := stages.Submit(alice, f.Env, stages.SubmitReq{Fleet: "stores", Name: "again", Dir: sampleDir}); err != nil {
		t.Fatal(err)
	}

	ps, err := f.Projects(alice)
	if err != nil || len(ps) != 3 {
		t.Fatalf("projects: %d %v", len(ps), err)
	}
	for _, p := range ps {
		want := map[string]int{"retail": 2}[p.Name]
		if p.Databases != want {
			t.Errorf("project %s lists %d databases, want %d", p.Name, p.Databases, want)
		}
	}
	if ms, _ := f.Migrations(alice, "copy", ""); len(ms) != 0 {
		t.Fatalf("project copy sees %d migrations of retail", len(ms))
	}
	d, err := f.Project(alice, "retail")
	if err != nil || len(d.FleetList) != 1 || d.FleetList[0].Count != 2 || len(d.Packs) != 3 || d.Packs[1].Name != "db-migrate/retail/fleet/stores" {
		t.Fatalf("project retail: %+v %v", d, err)
	}

	// Only a person deletes a project.
	var po ErrPersonOnly
	if _, err := f.DeleteProject(mf.WithActor(context.Background(), "agent:claude-code"), "retail"); !errors.As(err, &po) {
		t.Fatalf("an agent deleted a project: %v", err)
	}
	if _, err := f.DeleteProject(alice, "retail"); err != nil {
		t.Fatal(err)
	}
	if ms, _ := f.Migrations(alice, "", ""); len(ms) != 0 {
		t.Fatalf("%d migrations outlived their project", len(ms))
	}
	if _, err := f.Env.Pack(alice, f.Env.Cfg.TranslationsPack()); err != nil {
		t.Fatalf("the shared rules went with the project: %v", err)
	}
	if _, err := f.Policy(alice, "copy", ""); err != nil {
		t.Fatalf("project copy lost its policy: %v", err)
	}
	for _, n := range fake.ProjectNames() {
		if n == "DB Migrate retail" {
			t.Fatal("the Meko project outlived the factory's")
		}
	}
	// The fleet's name is free again.
	if _, err := stages.Submit(alice, f.Env, stages.SubmitReq{Project: "copy", Fleet: "stores", Dir: sampleDir}); err != nil {
		t.Fatal(err)
	}
}

// A connection a project submitted from is kept for it, without showing its password, and a
// later submission names it.
func TestSavedConnections(t *testing.T) {
	ctx := context.Background()
	f, _ := targetFactory(t)
	e := f.Env
	const dsn = "sqlserver://reader:s3cret@sql.example.com:1433"
	if got, err := e.UseConnection(ctx, "acme", "", dsn, "acme-sql"); err != nil || got != dsn {
		t.Fatalf("UseConnection: %q %v", got, err)
	}
	cs, err := e.Connections(ctx, "acme")
	if err != nil || len(cs) != 1 || cs[0].Name != "acme-sql" || strings.Contains(cs[0].Masked, "s3cret") || !strings.Contains(cs[0].Masked, "reader:") {
		t.Fatalf("connections: %+v %v", cs, err)
	}
	if got, err := e.UseConnection(ctx, "acme", "", "saved:acme-sql", ""); err != nil || got != dsn {
		t.Fatalf("saved: %q %v", got, err)
	}
	if _, err := e.UseConnection(ctx, "acme", "", "saved:other", ""); err == nil {
		t.Fatal("a connection nobody saved was found")
	}
	if err := e.DeleteConnection(ctx, "acme", "acme-sql"); err != nil {
		t.Fatal(err)
	}
	if cs, _ := e.Connections(ctx, "acme"); len(cs) != 0 {
		t.Fatalf("%d connections after delete", len(cs))
	}
}

// A fleet's context requests are its own: sales_eu doesn't take in sales-eu's.
func TestGapsMatchFleetsExactly(t *testing.T) {
	ctx := context.Background()
	f, _ := targetFactory(t)
	if _, err := f.Env.Store.DB.Exec(ctx, `insert into gaps(key, pack, purpose, lookup_key, status, migrations, project)
		values ('k1','p','rule_lookup','x','open','["sales-eu/b"]','acme'), ('k2','p','rule_lookup','y','open','["sales_eu/a"]','acme')`); err != nil {
		t.Fatal(err)
	}
	gs, err := f.Gaps(ctx, "open", "", "sales_eu")
	if err != nil || len(gs) != 1 || gs[0].Key != "k2" {
		t.Fatalf("gaps of sales_eu: %+v %v", gs, err)
	}
}
