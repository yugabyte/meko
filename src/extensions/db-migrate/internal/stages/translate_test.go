package stages

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/signature"
)

// A round-trip failure says which sample failed, its shape and the SQLSTATE: never the value,
// which the Postgres message quotes.
func TestRoundTripErrorsCarryNoValues(t *testing.T) {
	const v = "alice@example.com"
	err := fmt.Errorf("insert: %w", &pgconn.PgError{Code: "22P02", Message: `invalid input syntax for type uuid: "` + v + `"`})
	msg := fmt.Sprintf("sample %d (%s) rejected: %s", 1, valueShape(v), errCode(err))
	if strings.Contains(msg, v) || strings.Contains(msg, "alice") || strings.Contains(msg, "example") {
		t.Errorf("the value leaks: %s", msg)
	}
	if !strings.Contains(msg, "aaaaa@aaaaaaa.aaa") || !strings.Contains(msg, "SQLSTATE 22P02") {
		t.Errorf("message lacks the shape or the code: %s", msg)
	}
	if got := valueShape("13:45:30:123"); got != "99:99:99:999" {
		t.Errorf("valueShape = %q", got)
	}
}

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

// A rejected escalate review is no answer: the next test pass opens it again.
func TestRejectedEscalateReviewReopens(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	if _, _, err := e.EnsureFleet(ctx, "acme", "demo"); err != nil {
		t.Fatal(err)
	}
	const sig = "sqlserver:clr:assembly"
	if _, err := e.Store.DB.Exec(ctx, "insert into reviews(migration_id, object, signature, kind, status, proposal) values('f/db',$1,$2,$3,'rejected','{}')",
		"construct:"+sig, sig, ReviewEscalate); err != nil {
		t.Fatal(err)
	}
	tr := &translator{env: e, m: &Migration{ID: "f/db", Fleet: "demo"}, rc: runctx.Default()}
	if err := tr.resolveConstruct(ctx, SigStatus{Sig: sig, Category: string(signature.Escalate), Objects: []string{"asm"}}); err != nil {
		t.Fatal(err)
	}
	prev, err := latestReview(ctx, e, "f/db", "construct:"+sig)
	if err != nil {
		t.Fatal(err)
	}
	if prev == nil || prev.Status != "open" || prev.Kind != ReviewEscalate {
		t.Errorf("latest review = %+v, want a new open escalate review", prev)
	}
}
