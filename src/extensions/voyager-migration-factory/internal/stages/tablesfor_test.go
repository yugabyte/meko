package stages

import (
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/rules"
)

func TestRefersTo(t *testing.T) {
	src := strings.ToLower(strings.NewReplacer("[", "", "]", "").Replace(
		"MERGE [fulfil].[Warehouse] AS tgt USING fulfil.WarehouseStaging AS src ON 1=1; DELETE FROM Shipment;"))
	cases := []struct {
		n    model.Name
		want bool
	}{
		{model.Name{Schema: "fulfil", Object: "Warehouse"}, true},        // bracketed, qualified
		{model.Name{Schema: "fulfil", Object: "WarehouseStaging"}, true}, // qualified
		{model.Name{Schema: "dbo", Object: "Shipment"}, true},            // bare, after FROM
		{model.Name{Schema: "fulfil", Object: "Ware"}, false},            // a prefix is not a match
		{model.Name{Schema: "fulfil", Object: "Staging"}, false},
	}
	for _, c := range cases {
		if got := refersTo(src, c.n); got != c.want {
			t.Errorf("refersTo(%s) = %v, want %v", c.n, got, c.want)
		}
	}
}

func TestTablesFor(t *testing.T) {
	wh := &model.Table{Name: model.Name{Schema: "fulfil", Object: "Warehouse"}}
	sh := &model.Table{Name: model.Name{Schema: "fulfil", Object: "Shipment"},
		Constraints: []model.Constraint{{Kind: model.ForeignKey, RefTable: wh.Name}}}
	st := &model.Table{Name: model.Name{Schema: "fulfil", Object: "WarehouseStaging"}}
	tr := &translator{schema: &model.Schema{Tables: []*model.Table{wh, sh, st}}, ddl: DDLResult{
		Tables: []string{"CREATE SCHEMA IF NOT EXISTS fulfil;", "CREATE TABLE fulfil.warehouse (\n  name varchar(100) NOT NULL\n);",
			"CREATE TABLE fulfil.shipment (\n  shippedat timestamptz NOT NULL\n);", "CREATE TABLE fulfil.warehousestaging (\n  code varchar(10) NOT NULL\n);"},
		Constraints: []string{"ALTER TABLE fulfil.shipment ADD CONSTRAINT fk FOREIGN KEY (warehouseid) REFERENCES fulfil.warehouse (warehouseid)"}}}
	got := tr.tablesFor(model.CodeObject{Source: "UPDATE s SET s.Status = 'CANCELLED' FROM fulfil.[Shipment] AS s"})
	for _, w := range []string{"CREATE TABLE fulfil.shipment", "NOT NULL", "ALTER TABLE fulfil.shipment", "CREATE TABLE fulfil.warehouse ("} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "warehousestaging") || strings.Contains(got, "CREATE SCHEMA") {
		t.Errorf("unrelated DDL included:\n%s", got)
	}
	if all := tr.tablesFor(model.CodeObject{Source: "SELECT 1"}); !strings.Contains(all, "warehousestaging") {
		t.Errorf("no match should give every table:\n%s", all)
	}
}

func TestValidatedTests(t *testing.T) {
	ok := rules.Rule{Category: "pattern", Tests: []string{"-- t1\nSELECT 1;"}, Evidence: map[string]any{"tests_passed": true}}
	if validatedTests(ok) == "" {
		t.Error("passing tests of a pattern rule should be shown")
	}
	for name, r := range map[string]rules.Rule{
		"near pass": {Category: "pattern", Tests: ok.Tests, Evidence: map[string]any{"tests_passed": false}},
		"edited":    {Category: "pattern", Tests: ok.Tests, Evidence: map[string]any{"tests_passed": true, "edited": true}},
		"type rule": {Category: "type", Tests: ok.Tests, Evidence: map[string]any{"tests_passed": true}},
		"no tests":  {Category: "pattern", Evidence: map[string]any{"tests_passed": true}},
	} {
		if validatedTests(r) != "" {
			t.Errorf("%s: tests shown, want none", name)
		}
	}
}
