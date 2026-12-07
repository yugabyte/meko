package samples

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

// The shipped sample is a small database: 2 tables, a view and a multi-statement table-valued
// function, and stats well under 5 MB.
func TestSubscriptions(t *testing.T) {
	if !Has(Default) {
		t.Fatalf("no %s in %v", Default, Names())
	}
	b, err := File(Default, "schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	s := tsql.Parse(string(b))
	kinds := map[model.CodeKind]int{}
	for _, o := range s.Code {
		kinds[o.Kind]++
	}
	if s.Database != "Subscriptions" || len(s.Tables) != 2 || len(s.Indexes) != 0 ||
		kinds[model.View] != 1 || kinds[model.Procedure] != 0 || kinds[model.Function] != 1 || kinds[model.Trigger] != 0 {
		t.Fatalf("database %s: %d tables, %d indexes, code %v", s.Database, len(s.Tables), len(s.Indexes), kinds)
	}
	b, err = File(Default, "stats.json")
	if err != nil {
		t.Fatal(err)
	}
	var st model.Stats
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	var rows, kb int64
	for _, t := range st.Tables {
		rows += t.Rows
		kb += t.DataKB + t.IndexKB
	}
	if len(st.Tables) != 2 || rows != 1204 || kb != 80 || kb >= 5*1024 {
		t.Fatalf("stats: %d tables, %d rows, %d KB", len(st.Tables), rows, kb)
	}
	for _, f := range []string{"README.md", "export_stats.sql"} {
		if _, err := File(Default, f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// Install writes the folder, writes a changed or missing file again, and leaves a person's own
// files alone.
func TestInstall(t *testing.T) {
	root := t.TempDir()
	if err := Install(root); err != nil {
		t.Fatal(err)
	}
	dir := Dir(root, Default)
	schema := filepath.Join(dir, "schema.sql")
	want, _ := File(Default, "schema.sql")
	if got, err := os.ReadFile(schema); err != nil || string(got) != string(want) {
		t.Fatalf("schema.sql: %v", err)
	}
	_ = os.WriteFile(schema, []byte("edited"), 0o644)
	_ = os.Remove(filepath.Join(dir, "README.md"))
	mine := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(mine, []byte("mine"), 0o644)
	got, err := Ensure(root, Default)
	if err != nil || got != dir {
		t.Fatalf("Ensure = %s, %v", got, err)
	}
	if b, _ := os.ReadFile(schema); string(b) != string(want) {
		t.Fatal("an edited schema.sql was not written again")
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal("a missing README.md was not written again")
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Fatal("a person's own file was touched")
	}
	if _, err := Ensure(root, "nope"); err == nil {
		t.Fatal("Ensure of an unknown sample succeeded")
	}
}
