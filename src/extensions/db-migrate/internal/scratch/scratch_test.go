package scratch

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestWithDB(t *testing.T) {
	got, err := WithDB("postgres://u:p%23ss@h:5432/postgres?sslmode=disable", "db_migrate_demo_x")
	if err != nil || got != "postgres://u:p%23ss@h:5432/db_migrate_demo_x?sslmode=disable" {
		t.Fatalf("encoded password: %q %v", got, err)
	}
	// An unescaped '#' starts a URL fragment: refuse instead of staying on the original database.
	if got, err := WithDB("postgres://u:p#ss@h:5432/postgres?sslmode=disable", "db_migrate_demo_x"); err == nil {
		t.Fatalf("an unescaped # must be an error, got %q", got)
	}
}

// Each test runs on the candidate alone: a passing test's rows don't reach the next one, and a
// test that runs no SQL fails. Needs a Postgres (DB_MIGRATE_TEST_PG, a connection URL).
func TestTryEachIsolatesTests(t *testing.T) {
	url := os.Getenv("DB_MIGRATE_TEST_PG")
	if url == "" {
		t.Skip("set DB_MIGRATE_TEST_PG")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	r := (&DB{Conn: c}).TryEach(ctx, "create table db_migrate_tt(i int primary key)", []Test{
		{Name: "one", SQL: "insert into db_migrate_tt values (1)"},
		{Name: "two", SQL: "insert into db_migrate_tt values (1)"},
		{Name: "count", SQL: "do $$ begin if (select count(*) from db_migrate_tt) <> 0 then raise exception 'rows leaked'; end if; end $$"},
		{Name: "empty", SQL: "   "},
		{Name: "comment", SQL: "-- nothing"},
	})
	if r.Setup != "" || r.Passed != 3 || len(r.Failures) != 2 {
		t.Fatalf("got %s", r)
	}
	for i, want := range []string{"empty: ", "comment: "} {
		if !strings.HasPrefix(r.Failures[i], want) {
			t.Errorf("failure %d = %q, want %s...", i, r.Failures[i], want)
		}
	}
}
