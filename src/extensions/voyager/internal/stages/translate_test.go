package stages

import (
	"context"
	"testing"
)

// A translate pass that fails early asked for nothing, and leaves the open tasks open.
func TestFailedTranslateKeepsOpenTasks(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	if _, err := e.Store.DB.Exec(ctx, `insert into agent_tasks(kind, cache_key, migration_id, model, system, prompt, status)
		values('translate','k1','f/db','m','s','p','open')`); err != nil {
		t.Fatal(err)
	}
	if _, err := translate(ctx, e, &Migration{ID: "f/db", Fleet: "demo", Path: t.TempDir() + "/missing"}, true); err == nil {
		t.Fatal("translate of a missing schema succeeded")
	}
	var status string
	if err := e.Store.DB.QueryRow(ctx, "select status from agent_tasks where cache_key='k1'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "open" {
		t.Errorf("task is %s after a failed pass, want open", status)
	}
}
