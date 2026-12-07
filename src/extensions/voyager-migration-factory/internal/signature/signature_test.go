package signature

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

var update = flag.Bool("update", false, "rewrite golden files")

func render(sigs []Sig) string {
	var b strings.Builder
	for _, s := range sigs {
		fmt.Fprintf(&b, "%s\t%s\t%s\n", s.Key, s.Category, strings.Join(s.Objects, ","))
	}
	return b.String()
}

// TestSampleGolden pins the signatures of every sample database: the demo's (demo/fleet), the one
// that ships in the binary (internal/samples) and the tests' own (testdata/samples).
func TestSampleGolden(t *testing.T) {
	var files []string
	for _, root := range []string{"../../demo/fleet", "../samples", "../../testdata/samples"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == "schema.sql" {
				files = append(files, p)
			}
			return err
		})
		if err != nil {
			t.Fatalf("%s: %v", root, err)
		}
	}
	if len(files) == 0 {
		t.Fatal("no samples found")
	}
	for _, f := range files {
		db := filepath.Base(filepath.Dir(f))
		t.Run(db, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			s := tsql.Parse(string(src))
			if len(s.Unparsed) > 0 {
				t.Fatalf("unparsed batches: %+v", s.Unparsed)
			}
			got := render(Of(s))
			golden := filepath.Join("testdata", db+".golden")
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("missing golden file (run go test -update): %v", err)
			}
			if got != string(want) {
				t.Errorf("signatures changed for %s\n--- got\n%s--- want\n%s", db, got, want)
			}
		})
	}
}

// TestPatternStableAcrossNaming checks that renaming objects, columns and
// variables, and changing case and formatting, keeps the signature.
func TestPatternStableAcrossNaming(t *testing.T) {
	a := `CREATE PROCEDURE [dbo].[usp_A] @x int, @out money OUTPUT AS
BEGIN
  CREATE TABLE #t (id int);
  DECLARE c CURSOR LOCAL FOR SELECT id FROM #t;
  OPEN c; CLOSE c; DEALLOCATE c;
END`
	b := `create procedure Billing.SettleThings
    @Receipt INT,
    @Left MONEY out
as begin
    create table #work (n int)
    declare cur cursor fast_forward for select n from #work
    open cur
    close cur deallocate cur
end`
	ka := PatternKey(tsql.Parse(a).Code[0])
	kb := PatternKey(tsql.Parse(b).Code[0])
	if ka != kb || ka != "sqlserver:proc:pattern=cursor+output_param+temp_table" {
		t.Fatalf("pattern keys differ: %q vs %q", ka, kb)
	}
}

func TestEscalationsHaveNoPattern(t *testing.T) {
	o := model.CodeObject{Kind: model.View, Tags: []string{"cross_db"}}
	if k := PatternKey(o); k != "" {
		t.Fatalf("cross_db view should escalate, got %q", k)
	}
	for _, k := range []string{"sqlserver:clr:assembly", "sqlserver:feature:linked_server", "sqlserver:unparseable", "sqlserver:function:clr"} {
		if CategoryOf(k) != Escalate {
			t.Errorf("%s should be an escalation", k)
		}
	}
}
