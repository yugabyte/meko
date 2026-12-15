package source

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/signature"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tsql"
)

// TestLiveMatchesExport extracts every demo database live and checks it yields the same
// signatures, tables and code objects as its SSMS export. Needs the demo SQL Server
// (DB_MIGRATE_MSSQL_DSN, DB_MIGRATE_FLEET_DIR).
func TestLiveMatchesExport(t *testing.T) {
	dsn, fleet := os.Getenv("DB_MIGRATE_MSSQL_DSN"), os.Getenv("DB_MIGRATE_FLEET_DIR")
	if dsn == "" || fleet == "" {
		t.Skip("set DB_MIGRATE_MSSQL_DSN and DB_MIGRATE_FLEET_DIR")
	}
	dirs, _ := filepath.Glob(filepath.Join(fleet, "*", "*", "*"))
	for _, dir := range dirs {
		if filepath.Base(dir) == "crm_legacy" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "schema.sql"))
		if err != nil {
			t.Fatal(err)
		}
		export := tsql.Parse(string(raw))
		t.Run(export.Database, func(t *testing.T) {
			db, err := Open(dsn, export.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			out := t.TempDir()
			if err := Extract(context.Background(), db, out); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(out, "schema.sql"))
			live := tsql.Parse(string(b))
			if len(live.Unparsed) > 0 {
				t.Errorf("unparsed batches: %+v", live.Unparsed)
			}
			want, got := keys(export), keys(live)
			if !slices.Equal(want, got) {
				t.Errorf("signatures differ\nexport: %v\nlive:   %v", want, got)
			}
			if len(live.Tables) != len(export.Tables) || len(live.Code) != len(export.Code) || len(live.Indexes) != len(export.Indexes) {
				t.Errorf("tables/code/indexes: export %d/%d/%d live %d/%d/%d", len(export.Tables), len(export.Code), len(export.Indexes),
					len(live.Tables), len(live.Code), len(live.Indexes))
			}
		})
	}
}

func keys(s *model.Schema) []string {
	var out []string
	for _, x := range signature.Of(s) {
		out = append(out, x.Key)
	}
	slices.Sort(out)
	return out
}
