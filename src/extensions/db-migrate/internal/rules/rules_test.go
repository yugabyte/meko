package rules

import (
	"strings"
	"testing"
)

func TestRenderType(t *testing.T) {
	seed := map[string]Rule{}
	for _, r := range Seed() {
		seed[strings.TrimPrefix(r.Signature, "sqlserver:type:")] = r
	}
	cases := []struct {
		typ  string
		args []string
		want string
	}{
		{"decimal", []string{"12", "2"}, "numeric(12,2)"},
		{"nvarchar", []string{"100"}, "varchar(100)"},
		{"nvarchar", []string{"max"}, "text"},
		{"varchar", nil, "varchar"},
		{"datetime2", []string{"7"}, "timestamp(6)"},
		{"datetime2", []string{"3"}, "timestamp(3)"},
		{"datetime2", nil, "timestamp"},
		{"money", nil, "numeric(19,4)"},
		{"bit", nil, "boolean"},
	}
	for _, c := range cases {
		if got := seed[c.typ].RenderType(c.args); got != c.want {
			t.Errorf("%s%v → %q, want %q", c.typ, c.args, got, c.want)
		}
	}
}

func TestRenderCall(t *testing.T) {
	r := Rule{PG: "strpos($2, $1)"}
	if got := r.RenderCall([]string{"'-'", "sku"}); got != "strpos(sku, '-')" {
		t.Fatalf("got %q", got)
	}
}

func TestSeedIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Seed() {
		if seen[r.Signature] {
			t.Errorf("duplicate seed rule %s", r.Signature)
		}
		seen[r.Signature] = true
		if r.Scope != "global" || r.Source != "seed" || r.Summary == "" || r.Version != 1 {
			t.Errorf("seed rule %s incomplete: %+v", r.Signature, r)
		}
		if strings.Contains(r.Signature, "datetimeoffset") || strings.Contains(r.Signature, "merge") || strings.Contains(r.Signature, "cursor") {
			t.Errorf("%s must stay unseeded so the demo has something to learn", r.Signature)
		}
	}
	if len(seen) < 50 {
		t.Errorf("expected ~57 seed rules, got %d", len(seen))
	}
}

func TestMarkerScopes(t *testing.T) {
	p := Rule{Signature: "sqlserver:type:x", Scope: "private", Fleet: "demo", MigrationID: "demo/billing", Version: 1}.Marker()
	if p.Attrs["mig"] != "demo/billing" || p.Attrs["fleet"] != "demo" {
		t.Errorf("private marker: %v", p.Attrs)
	}
	g := Rule{Signature: "sqlserver:type:x", Scope: "global", Fleet: "demo", Version: 2}.Marker()
	if _, ok := g.Attrs["fleet"]; ok || g.Attrs["v"] != "2" {
		t.Errorf("global marker must not carry a fleet: %v", g.Attrs)
	}
}

func TestAnonymize(t *testing.T) {
	r := Rule{Summary: "Validated translation for Invoice allocation",
		Guidance: "Loop over Invoice rows by DueDate",
		Example: &Example{TSQL: "UPDATE dbo.[Invoice] SET PaidAmount = @Apply WHERE InvoiceID = @InvoiceID",
			PG: "UPDATE dbo.invoice SET paidamount = p_apply WHERE invoiceid = v_invoiceid"},
		Tests:    []string{"INSERT INTO dbo.invoice ..."},
		Evidence: map[string]any{"migration": "demo/billing", "tests_passed": true}}
	a := Anonymize(r, []string{"Invoice", "PaidAmount", "InvoiceID", "DueDate"})
	all := a.Summary + a.Guidance + a.Example.TSQL + a.Example.PG
	for _, leak := range []string{"Invoice", "invoice", "PaidAmount", "paidamount", "DueDate", "@Apply", "@InvoiceID"} {
		if strings.Contains(all, leak) {
			t.Errorf("anonymized rule still contains %q: %s", leak, all)
		}
	}
	if !strings.Contains(a.Example.TSQL, "UPDATE dbo.") || a.Tests != nil || a.Evidence["migration"] != nil || a.Evidence["tests_passed"] != true {
		t.Errorf("anonymize kept too little or too much: %+v", a)
	}
}

func TestAnonymizeKeepsSQL(t *testing.T) {
	r := Rule{Example: &Example{
		TSQL: "SELECT InvoiceID FROM dbo.[Order] ORDER BY DueDate; WHILE @@FETCH_STATUS = 0 SET @Remaining = 1",
		PG:   "SELECT invoiceid FROM dbo.\"order\" ORDER BY duedate"}}
	a := Anonymize(r, []string{"Order", "InvoiceID", "DueDate", "Remaining"})
	for _, want := range []string{"ORDER BY", "@@FETCH_STATUS", "SELECT", "FROM dbo."} {
		if !strings.Contains(a.Example.TSQL, want) {
			t.Errorf("%q lost from %q", want, a.Example.TSQL)
		}
	}
	for _, gone := range []string{"InvoiceID", "[Order]", "DueDate", "@Remaining"} {
		if strings.Contains(a.Example.TSQL, gone) {
			t.Errorf("%q not anonymized in %q", gone, a.Example.TSQL)
		}
	}
	if !strings.Contains(a.Example.PG, "ORDER BY") || strings.Contains(a.Example.PG, "invoiceid") {
		t.Errorf("PG example: %q", a.Example.PG)
	}
}
