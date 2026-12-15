package kpi

import (
	"context"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/testdb"
)

// A run with an interrupted assess (no summary) still reports, and a fleet's counts don't take in
// a fleet whose name differs only where the other has an underscore.
func TestByRunSkipsMissingSummariesAndMatchesFleetsExactly(t *testing.T) {
	ctx := context.Background()
	cfg, st, _ := testdb.Open(t)
	e := mf.NewEnv(cfg, st, nil, nil)
	db := st.DB
	for _, q := range []string{
		"insert into runs(label, started_at) values ('r1', now())",
		"insert into migrations(id, fleet, name, path, status) values ('sales_eu/a','sales_eu','a','a','ASSESSED'), ('sales-eu/b','sales-eu','b','b','ASSESSED')",
		`insert into stage_runs(migration_id, stage, run_label, status, summary) values
			('sales_eu/a','assess','r1','assessed','{"class":"easy","hit_rate":0.5}'),
			('sales-eu/b','assess','r1','interrupted',null)`,
		`insert into llm_usage(run_label, migration_id, input_tokens, output_tokens, cached, cost_usd) values
			('r1','sales_eu/a',10,0,false,0.1), ('r1','sales-eu/b',100,0,false,1)`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	rows, err := ByRun(ctx, e, "")
	if err != nil || len(rows) != 1 || rows[0].Migrations != 1 || rows[0].ClassMix["easy"] != 1 {
		t.Fatalf("all fleets: %+v %v", rows, err)
	}
	rows, err = ByRun(ctx, e, "sales_eu")
	if err != nil || len(rows) != 1 || rows[0].LLMTokens != 10 {
		t.Fatalf("fleet sales_eu: %+v %v", rows, err)
	}
}
