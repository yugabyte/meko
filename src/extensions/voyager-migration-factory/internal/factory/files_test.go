package factory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/samples"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/stages"
)

// A batch is checked whole before any of it is queued: one bad folder queues nothing.
func TestSubmitBatchWithABadFolderQueuesNothing(t *testing.T) {
	ctx := mf.WithProject(context.Background(), "acme")
	f, _ := targetFactory(t)
	missing := filepath.Join(t.TempDir(), "crm")
	_, err := f.Submit(ctx, []stages.SubmitReq{
		{Fleet: "demo", Dir: "../../demo/fleet/inventory"},
		{Fleet: "demo", Sample: samples.Default},
		{Fleet: "demo", Dir: missing},
	})
	if err == nil || !strings.Contains(err.Error(), missing+": no such folder. Nothing was submitted.") {
		t.Fatalf("batch with a missing folder: %v", err)
	}
	ms, err := f.Migrations(ctx, "", "")
	if err != nil || len(ms) != 0 {
		t.Fatalf("queued %d migration(s): %v", len(ms), err)
	}
}

// A database read from schema files is finished once its schema is applied: its migrate and verify
// pips are skipped, and the fleet and project count it as finished.
func TestFilesDatabaseFinishesAtApply(t *testing.T) {
	ctx := mf.WithProject(context.Background(), "acme")
	f, _ := targetFactory(t)
	ids, err := f.Submit(ctx, []stages.SubmitReq{{Fleet: "sample", Sample: samples.Default}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Env.Store.DB.Exec(ctx, "update migrations set status=$2, stage_detail='apply done' where id=$1", ids[0], stages.Applied); err != nil {
		t.Fatal(err)
	}
	ms, err := f.Migrations(ctx, "acme", "")
	if err != nil || len(ms) != 1 {
		t.Fatalf("%v %v", ms, err)
	}
	m := ms[0]
	if !m.Finished || m.Origin != "export" || strings.Join(m.Pips, " ") != "done done done done done skipped skipped" {
		t.Fatalf("row %+v", m)
	}
	fv, err := f.Fleets(ctx, "acme")
	if err != nil || len(fv) != 1 || fv[0].Finished != 1 {
		t.Fatalf("fleets %+v %v", fv, err)
	}
	ps, err := f.Projects(ctx)
	if err != nil || len(ps) != 1 || ps[0].Finished != 1 {
		t.Fatalf("projects %+v %v", ps, err)
	}
	sv, err := f.Samples()
	if err != nil || len(sv) != 1 || !sv[0].Default || sv[0].Objects != "2 tables, 1 view, 1 function" || sv[0].Holds.Rows != 1204 {
		t.Fatalf("samples %+v %v", sv, err)
	}
}

// What stages.Submit would refuse later is refused before the batch queues anything: a fleet of
// another project, a project that doesn't exist, a saved connection the project hasn't got.
func TestSubmitBatchChecksProjectAndConnection(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	f, _ := targetFactory(t)
	if _, _, err := f.Env.CreateProject(ctx, "other", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Submit(ctx, []stages.SubmitReq{{Project: "other", Fleet: "theirs", Sample: samples.Default}}); err != nil {
		t.Fatal(err)
	}
	ok := stages.SubmitReq{Project: "acme", Fleet: "demo", Dir: "../../demo/fleet/inventory"}
	for want, bad := range map[string]stages.SubmitReq{
		"fleet theirs belongs to project other": {Project: "acme", Fleet: "theirs", Dir: "../../demo/fleet/hr_lite"},
		"no saved connection nope":              {Project: "acme", Fleet: "demo", Connection: "saved:nope", Database: "Shop"},
		"fleet name \"x\"":                      {Project: "acme", Fleet: "x", Sample: samples.Default},
	} {
		_, err := f.Submit(ctx, []stages.SubmitReq{ok, bad})
		if err == nil || !strings.Contains(err.Error(), want) || !strings.HasSuffix(err.Error(), "Nothing was submitted.") {
			t.Errorf("batch with %q: %v", want, err)
		}
	}
	ms, _ := f.Migrations(ctx, "acme", "")
	if len(ms) != 0 {
		t.Fatalf("queued %d migration(s) in acme", len(ms))
	}
}
