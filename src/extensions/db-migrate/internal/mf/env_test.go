package mf

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/testdb"
)

// testEnv opens throwaway queue and rule databases on the local Postgres
// (docker compose) and an offline Meko double. It skips when Postgres is not
// running.
func testEnv(t *testing.T) (*Env, *meko.Fake) {
	t.Helper()
	cfg, st, rdb := testdb.Open(t)
	f, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := NewEnv(cfg, st, f, nil)
	e.Rules = rdb
	return e, f
}

// project makes the test project "acme" with its datapacks.
func project(t *testing.T, e *Env) {
	t.Helper()
	if _, err := e.EnsurePacks(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.CreateProject(context.Background(), "acme", ""); err != nil {
		t.Fatal(err)
	}
}

func TestOpsLogReusedAcrossCommands(t *testing.T) {
	ctx := context.Background()
	e, f := testEnv(t)
	project(t, e)
	org, _ := e.Pack(ctx, e.PolicyPack("acme"))

	// A later command (fresh Env, same queue database) reuses the pack's
	// memory-writes conversation instead of creating another.
	e2 := NewEnv(e.Cfg, e.Store, f, nil)
	if _, err := e2.EnsurePacks(ctx, false); err != nil {
		t.Fatal(err)
	}
	org2, _ := e2.Pack(ctx, e.PolicyPack("acme"))
	if org2.Conv != org.Conv {
		t.Fatalf("memory-writes conversation changed: %s → %s", org.Conv, org2.Conv)
	}

	// Operations-log turns go to one conversation in the project's context-gaps, never
	// into the datapack they describe (Meko would extract them as memories).
	e.Command = "db-migrate seed --level 1"
	e.LogOp(ctx, e.PolicyPack("acme"), "Seeded the project's context.", nil)
	e2.Command = "db-migrate context set --scope project concurrency.vcpu_budget 4"
	e2.LogOp(ctx, e.PolicyPack("acme"), "Set concurrency.vcpu_budget = 4.", nil)
	if c, _ := f.ConversationGet(ctx, org.ID, org.Conv); c != nil && len(c.Turns) > 0 {
		t.Fatalf("ops turns written into the policy datapack: %+v", c.Turns)
	}
	if e.opsLogs["acme"] == "" || e.opsLogs["acme"] != e2.opsLogs["acme"] {
		t.Fatalf("operations log not shared across commands: %q vs %q", e.opsLogs["acme"], e2.opsLogs["acme"])
	}
	gaps, _ := e.Pack(ctx, e.GapsPack("acme"))
	conv, err := f.ConversationGet(ctx, gaps.ID, e.opsLogs["acme"])
	if err != nil {
		t.Fatal(err)
	}
	if conv.Title != OpsLogTitle || len(conv.Turns) != 2 {
		t.Fatalf("ops log %q with %d turns", conv.Title, len(conv.Turns))
	}
	last := conv.Turns[1]
	if !strings.HasPrefix(last.Input, "["+e.PolicyPack("acme")+"] db-migrate context set") || last.Metadata["kind"] != "ops" || last.Metadata["datapack"] != e.PolicyPack("acme") {
		t.Fatalf("ops turn %+v", last)
	}

	// A failed write warns instead of failing the command.
	var warned string
	e2.Warn = func(format string, a ...any) { warned = fmt.Sprintf(format, a...) }
	e2.LogOp(ctx, "no/such/pack", "x", nil)
	if warned == "" {
		t.Fatal("LogOp to an unknown pack should warn")
	}
}

func TestEnsureFleetCreatesAndRemembersPack(t *testing.T) {
	ctx := context.Background()
	e, _ := testEnv(t)
	project(t, e)
	p, created, err := e.EnsureFleet(ctx, "acme", "retail")
	if err != nil || !created || p.Name != "db-migrate/acme/fleet/retail" || p.Name != e.FleetPack("retail") || p.Conv == "" {
		t.Fatalf("EnsureFleet: %+v created=%v err=%v", p, created, err)
	}
	// The project can be left out for a fleet that exists; another project's name is refused.
	if _, created, err := e.EnsureFleet(ctx, "", "retail"); err != nil || created {
		t.Fatalf("second EnsureFleet created=%v err=%v", created, err)
	}
	if _, _, err := e.CreateProject(ctx, "other", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.EnsureFleet(ctx, "other", "retail"); err == nil || !strings.Contains(err.Error(), "belongs to project acme") {
		t.Fatalf("a fleet in two projects: %v", err)
	}
	// With two projects, a new fleet must say which one.
	if _, _, err := e.EnsureFleet(ctx, "", "wholesale"); err == nil || !strings.Contains(err.Error(), "which project") {
		t.Fatalf("a new fleet with no project among two: %v", err)
	}
	names, err := e.ManagedPacks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range names {
		found = found || n == e.FleetPack("retail")
	}
	if !found {
		t.Fatalf("ManagedPacks %v is missing the retail fleet", names)
	}
}

// A project's datapacks are filed in its Meko project's folders, the shared rules in theirs;
// a Meko without projects leaves them unfiled and everything else works the same.
func TestProjectDatapacksAreFiledInMeko(t *testing.T) {
	ctx := context.Background()
	e, f := testEnv(t)
	project(t, e)
	if _, _, err := e.EnsureFleet(ctx, "acme", "retail"); err != nil {
		t.Fatal(err)
	}
	for pack, want := range map[string][2]string{
		e.PolicyPack("acme"):     {"DB Migrate acme", FolderPolicy},
		e.GapsPack("acme"):       {"DB Migrate acme", FolderGaps},
		e.FleetPack("retail"):    {"DB Migrate acme", FolderFleets},
		e.Cfg.TranslationsPack(): {SharedProject, "sqlserver"},
	} {
		p, err := e.Pack(ctx, pack)
		if err != nil {
			t.Fatal(err)
		}
		if proj, folder := f.Placement(p.ID); proj != want[0] || folder != want[1] {
			t.Errorf("%s is filed in %q/%q, want %q/%q", pack, proj, folder, want[0], want[1])
		}
	}

	// Deleting the project deletes its datapacks and its Meko project; the shared rules stay.
	deleted, err := e.DeleteProjectPacks(ctx, "acme")
	if err != nil || len(deleted) != 3 {
		t.Fatalf("DeleteProjectPacks: %v %v", deleted, err)
	}
	if _, err := e.Pack(ctx, e.Cfg.TranslationsPack()); err != nil {
		t.Fatalf("the shared rules went with the project: %v", err)
	}
	for _, n := range f.ProjectNames() {
		if n == "DB Migrate acme" {
			t.Fatal("the Meko project outlived the factory's")
		}
	}

	f.SetProjects(false)
	if _, created, err := e.CreateProject(ctx, "plain", ""); err != nil || len(created) != 2 {
		t.Fatalf("a project on a Meko without projects: %v %v", created, err)
	}
	p, _ := e.Pack(ctx, e.PolicyPack("plain"))
	if proj, _ := f.Placement(p.ID); proj != "" {
		t.Fatalf("filed in %q on a Meko without projects", proj)
	}
}

// A project and its fleets need no link to Meko Cloud. Their datapacks are then on this computer,
// where Meko Cloud makes no cluster, so a fleet's target clusters get a datapack of their own, made
// only once Meko is linked: it is always one Meko Cloud holds.
func TestProjectAndFleetNeedNoLink(t *testing.T) {
	ctx := context.Background()
	e, f := testEnv(t)
	f.SetCloud(false, true, 0)
	if _, _, err := e.CreateProject(ctx, "acme", ""); err != nil {
		t.Fatalf("a project on an unlinked Meko: %v", err)
	}
	fp, made, err := e.EnsureFleet(ctx, "acme", "demo")
	if err != nil || !made {
		t.Fatalf("a fleet on an unlinked Meko: %v %v", made, err)
	}
	local, _, _ := f.LocalDatapacks(ctx)
	if !strings.Contains(strings.Join(local, " "), fp.ID) {
		t.Fatalf("the fleet datapack %s isn't on this computer: %v", fp.ID, local)
	}
	if _, _, err := e.EnsureTargets(ctx, "demo"); err == nil || err.Error() != target.NotLinked {
		t.Fatalf("a targets datapack on an unlinked Meko: %v", err)
	}

	f.SetCloud(true, true, 0)
	e.ForgetLink()
	tp, made, err := e.EnsureTargets(ctx, "demo")
	if err != nil || !made || tp.Name != e.TargetsPackIn("acme", "demo") || tp.ID == fp.ID {
		t.Fatalf("EnsureTargets: %+v %v %v", tp, made, err)
	}
	local, _, _ = f.LocalDatapacks(ctx)
	if strings.Contains(strings.Join(local, " "), tp.ID) {
		t.Fatal("the targets datapack was made on this computer")
	}
	if proj, folder := f.Placement(tp.ID); proj != "DB Migrate acme" || folder != FolderTargets {
		t.Fatalf("the targets datapack is filed in %q/%q", proj, folder)
	}
	if again, made, err := e.EnsureTargets(ctx, "demo"); err != nil || made || again.ID != tp.ID {
		t.Fatalf("second EnsureTargets: %+v %v %v", again, made, err)
	}
	// Deleting the project takes the targets datapack too.
	deleted, err := e.DeleteProjectPacks(ctx, "acme")
	if err != nil || !strings.Contains(strings.Join(deleted, " "), tp.Name) {
		t.Fatalf("DeleteProjectPacks: %v %v", deleted, err)
	}
	if err := CheckName("project", "a/b"); err == nil {
		t.Fatal("a project name with a slash passed")
	}
	// A project called translations would own db-migrate/translations/, where the global rules live.
	if err := CheckName("project", "translations"); err == nil {
		t.Fatal("the project name translations passed")
	}
	if err := CheckName("fleet", "translations"); err != nil {
		t.Fatalf("the fleet name translations: %v", err)
	}
}
