package stages

import (
	"context"
	"reflect"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/testdb"
)

// Which table problems are held for a construct's review, and so get no review of their own.
func TestWaitsForConstruct(t *testing.T) {
	ctx := context.Background()
	cfg, st, _ := testdb.Open(t)
	env := mf.NewEnv(cfg, st, nil, nil)
	const typ, fn, clr = "sqlserver:type:datetimeoffset", "sqlserver:fn:sysdatetimeoffset", "sqlserver:clr:assembly"
	ddl := DDLResult{Missing: map[string]string{"t.a: no type rule": typ, "t.b: no type rule": typ, "t.c: default": fn, "t.d: clr": clr}}
	review := func(sig, kind, status string) {
		t.Helper()
		if _, err := st.DB.Exec(ctx, "insert into reviews(migration_id, object, signature, kind, status, proposal) values('f/db',$1,$2,$3,$4,'{}')",
			"construct:"+sig, sig, kind, status); err != nil {
			t.Fatal(err)
		}
	}
	waits := func(draft bool) map[string]string {
		t.Helper()
		tr := &translator{env: env, m: &Migration{ID: "f/db"}, draft: draft, rc: runctx.Default()}
		got, err := tr.waitsForConstruct(ctx, ddl)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	both := map[string]string{"t.a: no type rule": typ, "t.b: no type rule": typ, "t.c: default": fn}

	// Translate, no review yet: the constructs test will ask about hold their tables. One that
	// always goes to a person gets no rule from its review: its problem stays a problem.
	if got := waits(true); !reflect.DeepEqual(got, both) {
		t.Errorf("translate, nothing reviewed: %v", got)
	}
	// Test, no review open: nothing is held (a missing rule with nobody deciding it is a problem).
	if got := waits(false); len(got) != 0 {
		t.Errorf("test, no review: %v", got)
	}
	// Test, the type's review open: every column of the type is held, the rest are not. An open
	// review that ends in no rule (escalate) holds nothing.
	review(typ, ReviewCreateDDL, "open")
	review(clr, ReviewEscalate, "open")
	if got := waits(false); !reflect.DeepEqual(got, map[string]string{"t.a: no type rule": typ, "t.b: no type rule": typ}) {
		t.Errorf("test, the type in review: %v", got)
	}
	if got := waits(true); !reflect.DeepEqual(got, both) {
		t.Errorf("translate again, the type in review: %v", got)
	}
	// Accepted: the rule exists from then on. If the problem is still there, it is a real one.
	review(typ, ReviewCreateDDL, "accepted")
	if got := waits(false); len(got) != 0 {
		t.Errorf("test, the type accepted: %v", got)
	}
	if got := waits(true); !reflect.DeepEqual(got, map[string]string{"t.c: default": fn}) {
		t.Errorf("translate, the type accepted: %v", got)
	}
	// Rejected: test asks the agent again and reviews the answer, so translate holds; in test the
	// new review isn't open until that answer is in.
	review(typ, ReviewCreateDDL, "rejected")
	if got := waits(true); !reflect.DeepEqual(got, both) {
		t.Errorf("translate, the type rejected: %v", got)
	}
	if got := waits(false); len(got) != 0 {
		t.Errorf("test, the type rejected: %v", got)
	}
}
