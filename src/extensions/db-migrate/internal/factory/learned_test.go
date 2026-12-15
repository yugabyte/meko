package factory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/rules"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
)

// A database's page lists every rule the database taught, from the rule table, whatever the last
// test run wrote: the run that saved a rule isn't always the one whose test.json is on disk.
func TestMigrationListsTheRulesItTaught(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	f, _ := targetFactory(t)
	f.Tasks = &tasks.Store{St: f.Env.Store}
	id := planned(t, f, stages.NeedsReview)
	pack := f.Env.FleetPack("demo")
	save := func(sig, mig, scope, source string, ev map[string]any) string {
		t.Helper()
		r := rules.Rule{Signature: sig, Category: "type", Scope: scope, Fleet: "demo", MigrationID: mig, Action: "map", PG: "text", Source: source, Evidence: ev, Summary: sig}
		mid, err := rules.Write(ctx, f.Env, pack, "", r)
		if err != nil {
			t.Fatal(err)
		}
		return mid
	}
	save("sqlserver:type:first", id, "private", "auto", map[string]any{"round_trip": "old words"})
	save("sqlserver:type:first", id, "private", "auto", map[string]any{"round_trip": "round trip of 20 values: all equal"}) // a newer version replaces it
	promoted := save("sqlserver:type:second", id, "private", "auto", nil)
	save("sqlserver:proc:pattern=merge", id, "private", "review", map[string]any{"test_result": "8 / 8 tests passed"})
	save("sqlserver:type:theirs", "demo/other", "private", "auto", nil) // another database's: not this one's to list
	save("sqlserver:type:fleets", "", "fleet", "promotion", nil)        // the fleet's: used here, not taught here
	if _, err := rules.Promote(ctx, f.Env, promoted, "fleet", nil); err != nil {
		t.Fatal(err)
	}

	// Before test has run there is no list.
	d, err := f.Migration(ctx, id)
	if err != nil || d.TestConstructs != nil {
		t.Fatalf("before test: %+v, %v", d.TestConstructs, err)
	}
	// The last test run started with the two types known, so its file names only what was left.
	last := stages.View{Stage: "test", Constructs: []stages.ConstructView{
		{Sig: "sqlserver:proc:pattern=merge", Category: "pattern", Uses: 1, Handled: "with_code"},
		{Sig: "sqlserver:trigger:pattern=simple", Category: "pattern", Uses: 2, Handled: "with_code"},
	}}
	dir := f.Env.Cfg.Path("out", "demo", d.Name)
	b, _ := json.Marshal(last)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if d, err = f.Migration(ctx, id); err != nil {
		t.Fatal(err)
	}
	got := map[string]stages.ConstructView{}
	for _, c := range d.TestConstructs {
		got[c.Sig] = c
	}
	want := map[string][2]string{
		"sqlserver:type:first":             {"saved", "round trip of 20 values: all equal: saved as a private rule"},
		"sqlserver:type:second":            {"saved", "tests pass: saved as a private rule; since promoted to fleet"},
		"sqlserver:proc:pattern=merge":     {"approved", "approved in review: 8 / 8 tests passed"},
		"sqlserver:trigger:pattern=simple": {"with_code", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("listed %d constructs, want %d: %+v", len(got), len(want), d.TestConstructs)
	}
	for sig, w := range want {
		if c := got[sig]; c.Handled != w[0] || c.Result != w[1] {
			t.Errorf("%s: %q %q, want %q %q", sig, c.Handled, c.Result, w[0], w[1])
		}
	}
	// Promoted again, it says where it is now. A private rule that a wider rule another database
	// taught covers wasn't promoted: it is still listed, with nothing said of a promotion.
	fleetRule, err := rules.ListLearned(ctx, f.Env, "sig=$1 and scope='fleet'", "sqlserver:type:second")
	if err != nil || len(fleetRule) != 1 {
		t.Fatalf("the promoted rule: %+v, %v", fleetRule, err)
	}
	// (As Promote does to global, whose datapack this factory doesn't have.)
	global := save("sqlserver:type:second", "", "global", "promotion", map[string]any{"promoted_from": "fleet:" + fleetRule[0].MemoryID})
	if err := rules.Supersede(ctx, f.Env, fleetRule[0].MemoryID, global); err != nil {
		t.Fatal(err)
	}
	covered := save("sqlserver:type:fleets", id, "private", "auto", nil)
	theirs, _ := rules.ListLearned(ctx, f.Env, "sig=$1 and scope='fleet'", "sqlserver:type:fleets")
	if err := rules.Supersede(ctx, f.Env, covered, theirs[0].MemoryID); err != nil {
		t.Fatal(err)
	}
	if d, err = f.Migration(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, c := range d.TestConstructs {
		switch c.Sig {
		case "sqlserver:type:second":
			if c.Result != "tests pass: saved as a private rule; since promoted to global" {
				t.Errorf("promoted twice: %q", c.Result)
			}
		case "sqlserver:type:fleets":
			if c.Handled != "saved" || c.Result != "tests pass: saved as a private rule" {
				t.Errorf("covered by the fleet's rule: %+v", c)
			}
		}
	}
	if len(d.TestConstructs) != 5 {
		t.Errorf("listed %d constructs, want 5: %+v", len(d.TestConstructs), d.TestConstructs)
	}
	// The rule table failing leaves the page with the last run's list, not an error.
	if _, err := f.Env.Rules.DB.Exec(ctx, "alter table rules rename to rules_gone"); err != nil {
		t.Fatal(err)
	}
	if d, err = f.Migration(ctx, id); err != nil || d.TestConstructs != nil {
		t.Errorf("with no rule table: %+v, %v", d.TestConstructs, err)
	}
	if _, err := f.Env.Rules.DB.Exec(ctx, "alter table rules_gone rename to rules"); err != nil {
		t.Fatal(err)
	}
	if got["sqlserver:trigger:pattern=simple"].Uses != 2 {
		t.Errorf("a construct of the last run lost its uses: %+v", got["sqlserver:trigger:pattern=simple"])
	}
}

// Promote takes only rules of the fleet at the scope below the one asked for: a rule already at
// that scope isn't superseded by itself.
func TestPromoteChecksTheRuleScope(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	f, _ := targetFactory(t)
	f.Tasks = &tasks.Store{St: f.Env.Store}
	id := planned(t, f, stages.NeedsReview)
	pack := f.Env.FleetPack("demo")
	save := func(sig, scope string) string {
		t.Helper()
		r := rules.Rule{Signature: sig, Category: "type", Scope: scope, Fleet: "demo", MigrationID: id, Action: "map", PG: "text", Source: "auto", Summary: sig}
		mid, err := rules.Write(ctx, f.Env, pack, "", r)
		if err != nil {
			t.Fatal(err)
		}
		return mid
	}
	fleetRule := save("sqlserver:type:already", "fleet")
	if _, err := f.Promote(ctx, "fleet", "demo", []string{fleetRule}, false); err == nil {
		t.Fatal("a fleet rule was promoted to fleet")
	}
	if ls, _ := rules.ListLearned(ctx, f.Env, "memory_id=$1 and superseded_by is null", fleetRule); len(ls) != 1 {
		t.Fatal("the fleet rule was superseded")
	}
	private := save("sqlserver:type:new", "private")
	if _, err := f.Promote(ctx, "fleet", "other", []string{private}, false); err == nil {
		t.Fatal("a rule of fleet demo was promoted in another fleet")
	}
	if _, err := f.Promote(ctx, "fleet", "demo", []string{private}, false); err != nil {
		t.Fatal(err)
	}
	if ls, _ := rules.ListLearned(ctx, f.Env, "sig=$1 and scope='fleet' and superseded_by is null", "sqlserver:type:new"); len(ls) != 1 {
		t.Fatalf("the promoted rule: %+v", ls)
	}
}
