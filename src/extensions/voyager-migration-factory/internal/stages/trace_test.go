package stages

import (
	"context"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
)

// A turn Meko doesn't take (Meko Cloud turns away a message quoting SQL it reads as an attack) is
// reported and the work goes on: the review opens and the stage finishes.
func TestRefusedTraceTurnDoesNotFailTheWork(t *testing.T) {
	ctx := context.Background()
	e, f := targetEnv(t)
	var warned string
	e.Warn = func(format string, a ...any) { warned = format }
	m, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample})
	if err != nil {
		t.Fatal(err)
	}
	f.SetTurnError(&meko.ToolError{Tool: "conversation_add_message", Msg: "cloud_call_failed: Meko Cloud's conversation_add_message failed: Forbidden."})

	id, err := openReview(ctx, e, m, "sales.usp_UpsertCustomers", "sqlserver:proc:pattern=merge", "translation",
		map[string]any{"sql": "CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS $$ BEGIN RETURN 1; END $$"})
	if err != nil || id == 0 {
		t.Fatalf("the review should open without its trace turn: %d %v", id, err)
	}
	runID, err := stageRun(ctx, e, m, "translate")
	if err != nil {
		t.Fatal(err)
	}
	if err := finishStage(ctx, e, m, runID, stageTurn{Stage: "translate", Input: "Translate the schema.", Output: "Done.", Status: "ok"}); err != nil {
		t.Fatalf("the stage should finish without its trace turn: %v", err)
	}
	var status, summary string
	_ = e.Store.DB.QueryRow(ctx, "select coalesce(status,''), coalesce(summary,'') from stage_runs where id=$1", runID).Scan(&status, &summary)
	if status != "ok" || !strings.Contains(summary, "not stored in Meko") {
		t.Fatalf("stage run: status %q summary %s", status, summary)
	}
	// It is said, not swallowed: on the migration's activity and in the log.
	var n int
	_ = e.Store.DB.QueryRow(ctx, "select count(*) from events where kind='trace' and migration_id=$1 and message like '%Forbidden%'", m.ID).Scan(&n)
	if n != 2 || warned == "" {
		t.Fatalf("%d trace events (want 2), warned %q", n, warned)
	}

	// With Meko taking turns again, they are stored as before.
	f.SetTurnError(nil)
	runID2, _ := stageRun(ctx, e, m, "apply")
	if err := finishStage(ctx, e, m, runID2, stageTurn{Stage: "apply", Input: "Apply.", Output: "Applied.", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	var msg string
	_ = e.Store.DB.QueryRow(ctx, "select coalesce(message_id,'') from stage_runs where id=$1", runID2).Scan(&msg)
	if msg == "" {
		t.Fatal("a stored turn's id should be on the stage run")
	}
}
