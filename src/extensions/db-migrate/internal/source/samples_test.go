package source

import (
	"strings"
	"testing"
)

func TestSamplesQuery(t *testing.T) {
	q := samplesQuery("int", "[dbo].[t]", "[c]", 5)
	i := strings.Index(q, "order by checksum(")
	if i < 0 || !strings.Contains(q[i:], ")) x") || !strings.Contains(q[:i], "(select top (5)") {
		t.Errorf("the ordered branch is not its own derived table: %s", q)
	}
	if !strings.Contains(q, "min([c])") || !strings.Contains(q, "max([c])") {
		t.Errorf("int has no min and max: %s", q)
	}
	for _, typ := range []string{"xml", "geography", "ntext"} {
		q := samplesQuery(typ, "[dbo].[t]", "[c]", 5)
		for _, bad := range []string{"min(", "max(", "checksum(", "group by"} {
			if strings.Contains(q, bad) {
				t.Errorf("%s: %q in %s", typ, bad, q)
			}
		}
	}
	if q := samplesQuery("bit", "[dbo].[t]", "[c]", 5); strings.Contains(q, "min(") || !strings.Contains(q, "checksum(") {
		t.Errorf("bit: %s", q)
	}
}

func TestTimeLiteralStyle(t *testing.T) {
	if lit, _ := sourceExprs("time", "c"); !strings.Contains(lit, ", 121)") {
		t.Errorf("time literal %q is not style 121", lit)
	}
}
