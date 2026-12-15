package stages

import (
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
)

func TestTimeCopiesAtStyle121(t *testing.T) {
	if got := loadExpr("time", "t"); !strings.Contains(got, ", 121)") {
		t.Errorf("loadExpr(time) = %q, want style 121", got)
	}
	kind, _, _ := fingerprints(model.Column{Name: "t", Type: model.DataType{Name: "time"}}, "t")
	if kind == "non-null count" {
		t.Errorf("time is compared by count only")
	}
}

func TestSourceTableEscapesBrackets(t *testing.T) {
	if got := sourceTable(model.Name{Schema: "dbo", Object: "a]b"}); got != "[dbo].[a]]b]" {
		t.Errorf("sourceTable = %q", got)
	}
	if got := (Namer{}).raw("Order'ID"); got != "order'id" {
		t.Errorf("raw = %q", got)
	}
	if got := (Namer{Preserve: true}).raw("OrderID"); got != "OrderID" {
		t.Errorf("raw preserve = %q", got)
	}
}
