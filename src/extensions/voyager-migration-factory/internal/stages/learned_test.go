package stages

import (
	"reflect"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/rules"
)

func taught(sig, source string, ev map[string]any) rules.Taught {
	return rules.Taught{Rule: rules.Rule{Signature: sig, Scope: "private", MigrationID: "pilot/orders", Source: source, Evidence: ev}}
}

// The test stage ran three times: the first run saved four rules and waited for the agent, and
// the last one, which wrote test.json, started with those four known. The list still has all six.
func TestLearnedConstructsAfterTestRanAgain(t *testing.T) {
	last := []ConstructView{
		{Sig: "sqlserver:proc:pattern=merge+output_param+try_catch", Category: "pattern", Uses: 1, Handled: "with_code"},
		{Sig: "sqlserver:trigger:instead_of:pattern=simple", Category: "pattern", Uses: 1, Handled: "with_code"},
	}
	rt := "round trip of 20 live datetimeoffset values: all equal"
	got := LearnedConstructs(last, []rules.Taught{
		taught("sqlserver:type:datetimeoffset", "auto", map[string]any{"round_trip": rt}),
		taught("sqlserver:fn:sysdatetimeoffset", "auto", map[string]any{"round_trip": "test_sql ran"}),
		taught("sqlserver:feature:rowcount", "auto", nil),
		taught("sqlserver:feature:raise_error", "auto", map[string]any{"tests_passed": true}),
	}, map[string]int{"sqlserver:type:datetimeoffset": 2, "sqlserver:fn:sysdatetimeoffset": 3, "sqlserver:feature:rowcount": 1})
	want := []ConstructView{
		{Sig: "sqlserver:feature:raise_error", Category: "feature", Uses: 0, Handled: "saved", Result: "tests pass: saved as a private rule"},
		{Sig: "sqlserver:feature:rowcount", Category: "feature", Uses: 1, Handled: "saved", Result: "tests pass: saved as a private rule"},
		{Sig: "sqlserver:fn:sysdatetimeoffset", Category: "fn", Uses: 3, Handled: "saved", Result: "test_sql ran: saved as a private rule"},
		last[0], last[1],
		{Sig: "sqlserver:type:datetimeoffset", Category: "type", Uses: 2, Handled: "saved", Result: rt + ": saved as a private rule"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%+v\nwant\n%+v", got, want)
	}
}

func TestLearnedConstructsCornerCases(t *testing.T) {
	// Nothing to list.
	if got := LearnedConstructs(nil, nil, nil); len(got) != 0 || got == nil {
		t.Errorf("empty: %#v", got)
	}
	// The run that saved a rule is also the last one: its own words stay.
	same := LearnedConstructs([]ConstructView{{Sig: "sqlserver:type:x", Category: "type", Uses: 4, Handled: "saved", Result: "said by the run"}},
		[]rules.Taught{taught("sqlserver:type:x", "auto", map[string]any{"round_trip": "other words"})}, nil)
	if len(same) != 1 || same[0].Result != "said by the run" || same[0].Uses != 4 {
		t.Errorf("same run: %+v", same)
	}
	// A code pattern is "with its code" until its review is approved; then it is a rule this
	// migration taught, and the list says who approved it, for which object and on what tests.
	pat := "sqlserver:proc:pattern=merge"
	rv := taught(pat, "review", map[string]any{"test_result": "8 / 8 tests passed", "object": "sales.usp_Upsert"})
	rv.Rule.ApprovedBy = "person:alice"
	approved := LearnedConstructs([]ConstructView{{Sig: pat, Category: "pattern", Uses: 2, Handled: "with_code"}}, []rules.Taught{rv}, nil)
	if len(approved) != 1 || approved[0].Handled != "approved" || approved[0].Result != "approved in review by person:alice, for sales.usp_Upsert: 8 / 8 tests passed" {
		t.Errorf("approved in review: %+v", approved)
	}
	// A construct's rule approved in review carries no test result of its own: what test said
	// while the review was open stays, so a rule approved on a failed or synthetic test says so.
	cr := taught("sqlserver:type:w", "review", nil)
	inbox := []ConstructView{{Sig: "sqlserver:type:w", Category: "type", Uses: 1, Handled: "review", Result: "passed on synthetic values only: in your review inbox"}}
	if got := LearnedConstructs(inbox, []rules.Taught{cr}, nil); got[0].Handled != "approved" || got[0].Result != "approved in review: passed on synthetic values only" {
		t.Errorf("construct approved in review: %+v", got)
	}
	// A review's rule that replaced the one the last run saved is the one in force: its words win.
	saved := []ConstructView{{Sig: "sqlserver:type:w", Category: "type", Uses: 1, Handled: "saved", Result: "round trip: all equal: saved as a private rule"}}
	cr.Rule.Evidence = map[string]any{"round_trip": "round trip of the edited mapping: all equal"}
	if got := LearnedConstructs(saved, []rules.Taught{cr}, nil); got[0].Handled != "approved" || got[0].Result != "approved in review: round trip of the edited mapping: all equal" {
		t.Errorf("review replaced a saved rule: %+v", got)
	}
	// A construct whose draft failed stays in the review inbox: no rule was taught.
	failed := []ConstructView{{Sig: "sqlserver:type:y", Category: "type", Uses: 1, Handled: "review", Result: "failed: boom: in your review inbox"}}
	if got := LearnedConstructs(failed, nil, nil); !reflect.DeepEqual(got, failed) {
		t.Errorf("failed draft: %+v", got)
	}
	// A rule promoted since is still one this migration taught, and says where it went. Once.
	pr := taught("sqlserver:type:z", "auto", nil)
	pr.PromotedTo = "fleet"
	if got := LearnedConstructs(nil, []rules.Taught{pr}, nil); got[0].Handled != "saved" || got[0].Result != "tests pass: saved as a private rule; since promoted to fleet" {
		t.Errorf("promoted: %+v", got)
	}
}
