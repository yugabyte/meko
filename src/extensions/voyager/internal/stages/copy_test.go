package stages

import (
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager/internal/model"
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
