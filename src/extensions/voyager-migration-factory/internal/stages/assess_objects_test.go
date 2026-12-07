package stages

import (
	"os"
	"sort"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/signature"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

// The assessment's objects are the rows translate and test show: every table, then every code
// object in the order translate creates them, each with exactly the constructs that name it.
func TestAssessObjects(t *testing.T) {
	for _, db := range []string{"orders_core", "crm_legacy", "billing"} {
		src, err := os.ReadFile("../../demo/fleet/" + db + "/schema.sql")
		if err != nil {
			t.Fatal(err)
		}
		s := tsql.Parse(string(src))
		sigs := signature.Of(s)
		objs := assessObjects(s, sigs)
		if len(objs) < len(s.Tables)+len(s.Code) {
			t.Fatalf("%s: %d objects for %d tables and %d code objects", db, len(objs), len(s.Tables), len(s.Code))
		}
		for i, tb := range s.Tables {
			if objs[i].Name != tb.Name.String() || objs[i].Kind != "table" {
				t.Errorf("%s: row %d is %+v, want table %s", db, i, objs[i], tb.Name)
			}
		}
		for i, o := range codeOrder(s.Code) {
			got := objs[len(s.Tables)+i]
			if got.Name != o.Name.String() || got.Kind != string(o.Kind) {
				t.Errorf("%s: code row %d is %+v, want %s %s", db, i, got, o.Kind, o.Name)
			}
			if len(got.Sigs) == 0 {
				t.Errorf("%s: %s has no construct", db, got.Name)
			}
		}
		// Every (construct, object) pair of the signatures is on exactly one row, and no other.
		want, have := 0, 0
		for _, sg := range sigs {
			want += len(sg.Objects)
		}
		seen := map[string]bool{}
		for _, o := range objs {
			if seen[o.Name] {
				t.Errorf("%s: %s listed twice", db, o.Name)
			}
			seen[o.Name] = true
			have += len(o.Sigs)
			for _, k := range o.Sigs {
				i := sort.Search(len(sigs), func(i int) bool { return sigs[i].Key >= k })
				if i == len(sigs) || sigs[i].Key != k || sort.SearchStrings(sigs[i].Objects, o.Name) == len(sigs[i].Objects) {
					t.Errorf("%s: %s lists %s, which doesn't name it", db, o.Name, k)
				}
			}
		}
		if want != have {
			t.Errorf("%s: %d construct uses on the rows, the signatures have %d", db, have, want)
		}
	}
}
