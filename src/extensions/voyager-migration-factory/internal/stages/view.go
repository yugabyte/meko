package stages

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/rules"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/signature"
)

// View is what a translate or a test run made of every object of the schema: its tables, its code
// objects and the constructs that had no rule. Translate writes it as translate.json and test as
// test.json, with the same rows, so the database page shows an object in one stage and then the
// next: how it was written, then how it tested.
type View struct {
	Stage   string       `json:"stage"`
	At      time.Time    `json:"at"`
	Tables  []TableView  `json:"tables"`
	Objects []ObjectView `json:"objects"`
	// Constructs is the constructs that had no rule when this run started. For test that isn't
	// every rule the migration taught: see LearnedConstructs.
	Constructs []ConstructView `json:"constructs"`
	Problems   []string        `json:"problems,omitempty"`
	// Branch is the branch of the target cluster the test ran on; Gate the compile gate's result
	// ("passed", or its error), once it ran.
	Branch string         `json:"branch,omitempty"`
	Gate   string         `json:"gate,omitempty"`
	Counts map[string]int `json:"counts"`
}

// How an object was written.
const (
	WrittenRules  = "rules"  // a table: every construct it uses has a saved rule
	WrittenDraft  = "draft"  // a table: some construct's rule is an agent's draft
	WrittenRule   = "rule"   // a code object: an agent, following its pattern's rule
	WrittenNovel  = "novel"  // a code object: an agent, with no rule for its pattern yet
	WrittenPerson = "person" // a code object: a person wrote or approved it
	WrittenNone   = "none"   // not written: a problem, or it needs a person
)

// TableView is one table. Status is written (translate), tested (it applied on the test branch),
// waiting (it can't be written until a person settles a construct it uses: WaitsFor) or problem.
type TableView struct {
	Name    string   `json:"name"`
	Written string   `json:"written"`
	Uses    []string `json:"uses"`              // its constructs, each with where its rule came from
	Drafted []string `json:"drafted,omitempty"` // the ones whose rule is a draft
	Status  string   `json:"status"`
	Note    string   `json:"note,omitempty"`
	// WaitsFor is the constructs, without the dialect prefix, whose review this table waits for.
	WaitsFor []string `json:"waits_for,omitempty"`
}

// ObjectView is one code object, as its row in the objects table says it.
type ObjectView struct {
	Object     string   `json:"object"`
	Kind       string   `json:"kind"`
	Written    string   `json:"written"`
	Status     string   `json:"status"`
	TestResult string   `json:"test_result,omitempty"`
	Attempts   int      `json:"attempts"`
	Rules      []string `json:"rules,omitempty"`
	ReviewID   int64    `json:"review_id,omitempty"`
	Notes      string   `json:"notes,omitempty"`
}

// ConstructView is a construct no rule covered when the stage started: what the stage did about it.
type ConstructView struct {
	Sig      string `json:"sig"`
	Category string `json:"category"`
	Uses     int    `json:"uses"`
	// Handled is drafted (an agent's rule, used untested), saved (tested and saved as a rule),
	// approved (a person approved its rule in review: LearnedConstructs), review (in the review
	// inbox), person (it comes to a person in test) or with_code (a code pattern: drafted with
	// each object that has it).
	Handled string `json:"handled"`
	Result  string `json:"result,omitempty"`
}

// SavedResult says, for a construct whose rule this migration taught, what the rule rests on: the
// round trip that tested it, or the review that approved it. before is what the test stage said
// of the construct while its review was open, used when the approved rule carries no test result
// of its own.
func SavedResult(r rules.Rule, before string) string {
	if r.Source != "review" {
		if ev, _ := r.Evidence["round_trip"].(string); ev != "" {
			return ev + ": saved as a private rule"
		}
		return "tests pass: saved as a private rule"
	}
	out := "approved in review"
	if r.ApprovedBy != "" {
		out += " by " + r.ApprovedBy
	}
	if o, _ := r.Evidence["object"].(string); o != "" {
		out += ", for " + o
	}
	ev, _ := r.Evidence["test_result"].(string)
	if ev == "" {
		ev, _ = r.Evidence["round_trip"].(string)
	}
	if ev == "" {
		ev = strings.TrimSuffix(before, ": in your review inbox")
	}
	if ev != "" {
		out += ": " + ev
	}
	return out
}

// LearnedConstructs is the test stage's construct list as it stands now: every construct this
// migration taught a rule for, and every one the last test run left without a rule.
//
// A View's Constructs alone don't say it. The test stage starts again from the top each time it
// was waiting for an agent, and a run lists only the constructs that had no rule when it started:
// the ones an earlier run of the same test already saved a rule for are gone from the last run's
// test.json, and so is one a review approved since. The rule table keeps them (taught), so the
// list is made from both. A taught rule is "saved" when its tests passed and policy saved it, and
// "approved" when a person approved it in review (whatever its tests said; for a code pattern,
// the rule is the first object's approved translation, and the pattern's other objects still
// have their own rows in Objects). uses is how many objects use each construct (from the
// assessment); 0 means it isn't known.
func LearnedConstructs(last []ConstructView, taught []rules.Taught, uses map[string]int) []ConstructView {
	out := []ConstructView{}
	at := map[string]int{}
	for _, c := range last {
		at[c.Sig] = len(out)
		out = append(out, c)
	}
	for _, t := range taught {
		sig := t.Rule.Signature
		c := ConstructView{Sig: sig, Category: string(signature.CategoryOf(sig)), Uses: uses[sig]}
		if i, ok := at[sig]; ok {
			c = out[i]
		} else {
			at[sig] = len(out)
			out = append(out, c)
		}
		switch {
		case t.Rule.Source == "review":
			// The rule in force is the one the review approved, whatever a run said before.
			c.Handled, c.Result = "approved", SavedResult(t.Rule, c.Result)
		case c.Handled != "saved" || c.Result == "":
			// The run that saved the rule said what it rests on; any other run didn't know.
			c.Handled, c.Result = "saved", SavedResult(t.Rule, "")
		}
		if t.PromotedTo != "" {
			c.Result += "; since promoted to " + t.PromotedTo
		}
		out[at[sig]] = c
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sig < out[j].Sig })
	return out
}

// ruleWord says where a construct's rule came from, for a table's row.
func (t *translator) ruleWord(sig string) string {
	name := strings.TrimPrefix(sig, signature.Prefix)
	f := t.found[sig]
	switch {
	case f == nil && t.held()[sig]:
		return name + " → no rule yet: waits for your review"
	case f == nil:
		return name + " → no rule"
	case t.drafts[sig] && t.draft:
		return name + " → drafted, not tested"
	case t.drafts[sig]:
		return name + " → drafted, tested here"
	}
	return fmt.Sprintf("%s → %s rule", name, f.Rule.Scope)
}

// held is the constructs some table waits for (the values of blocked).
func (t *translator) held() map[string]bool {
	out := map[string]bool{}
	for _, sig := range t.blocked {
		out[sig] = true
	}
	return out
}

// view builds the stage's View from this run's lookups and table DDL and the objects table.
func (t *translator) view(ctx context.Context, statuses []SigStatus, ddl DDLResult) View {
	v := View{Stage: t.stage, At: time.Now().UTC(), Branch: t.branch, Problems: ddl.Problems, Counts: map[string]int{},
		Tables: []TableView{}, Objects: []ObjectView{}, Constructs: []ConstructView{}}
	uses := map[string][]string{} // object name -> the signatures it uses
	for _, s := range statuses {
		for _, o := range s.Objects {
			uses[o] = append(uses[o], s.Sig)
		}
	}
	for _, tb := range t.schema.Tables {
		name := tb.Name.String()
		row := TableView{Name: name, Written: WrittenRules, Status: "written", Uses: []string{}}
		if !t.draft {
			row.Status = "tested"
		}
		for _, sig := range uses[name] {
			row.Uses = append(row.Uses, t.ruleWord(sig))
			if t.drafts[sig] && t.found[sig] != nil { // a draft the table was written with
				row.Drafted = append(row.Drafted, strings.TrimPrefix(sig, signature.Prefix))
			}
		}
		if len(row.Drafted) > 0 {
			row.Written = WrittenDraft
		}
		target := t.namer.Name(tb.Name)
		// A problem of the table's own outranks waiting for a construct: it needs its own decision.
		for _, p := range ddl.Problems {
			if !(strings.HasPrefix(p, name+".") || strings.HasPrefix(p, name+":") || strings.Contains(firstLine(p), " "+target+" ") || strings.Contains(firstLine(p), " "+target+"(")) {
				continue
			}
			sig := t.blocked[p]
			if sig == "" {
				row.Status, row.Note, row.WaitsFor = "problem", p, nil
				break
			}
			if row.Status != "waiting" {
				row.Status, row.Note = "waiting", p
			}
			if w := strings.TrimPrefix(sig, signature.Prefix); !slices.Contains(row.WaitsFor, w) {
				row.WaitsFor = append(row.WaitsFor, w)
			}
		}
		v.Tables = append(v.Tables, row)
		v.Counts["tables"]++
		switch {
		case row.Status == "waiting":
			v.Counts["tables_waiting"]++
		case row.Status == "problem":
			v.Counts["tables_problem"]++
		case row.Written == WrittenDraft:
			v.Counts["tables_draft"]++
		}
	}
	rows, err := t.env.Store.DB.Query(ctx, `select object, kind, status, coalesce(test_result,''), coalesce(rule_refs,'[]'), attempts,
		coalesce(review_id,0), coalesce(notes,'') from objects where migration_id=$1 order by seq`, t.m.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var o ObjectView
			var refs string
			if rows.Scan(&o.Object, &o.Kind, &o.Status, &o.TestResult, &refs, &o.Attempts, &o.ReviewID, &o.Notes) != nil {
				continue
			}
			_ = json.Unmarshal([]byte(refs), &o.Rules)
			o.Written = WrittenNovel
			for _, r := range o.Rules {
				if strings.Contains(r, ":pattern=") && !strings.Contains(r, "no rule") {
					o.Written = WrittenRule
				}
			}
			switch o.Status {
			case ObjApproved:
				o.Written = WrittenPerson
			case ObjNeedsPerson:
				o.Written = WrittenNone
			}
			v.Objects = append(v.Objects, o)
			v.Counts["objects"]++
			v.Counts["written_"+o.Written]++
			v.Counts["status_"+o.Status]++
		}
	}
	for _, s := range statuses {
		if s.Known {
			continue
		}
		c := ConstructView{Sig: s.Sig, Category: s.Category, Uses: len(s.Objects), Result: t.tested[s.Sig]}
		switch {
		case s.Category == string(signature.Pattern):
			c.Handled = "with_code"
		case t.found[s.Sig] != nil && t.draft:
			c.Handled = "drafted"
		case t.found[s.Sig] != nil:
			c.Handled = "saved"
		case t.drafts[s.Sig] && !t.draft:
			c.Handled = "review"
		default:
			c.Handled = "person"
		}
		v.Constructs = append(v.Constructs, c)
		v.Counts["constructs_"+c.Handled]++
	}
	return v
}

// Summary says in a sentence what a translate run wrote, for its turn.
func (v View) Summary() string {
	c := v.Counts
	parts := []string{fmt.Sprintf("%d table(s) written from rules", c["tables"]-c["tables_problem"]-c["tables_waiting"])}
	if n := c["tables_draft"]; n > 0 {
		parts[0] += fmt.Sprintf(" (%d of them with a rule an agent drafted)", n)
	}
	if n := c["tables_waiting"]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d table(s) waiting for the review of a construct they use", n))
	}
	if n := c["tables_problem"]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d table(s) with a problem", n))
	}
	if n := c["written_"+WrittenRule] + c["written_"+WrittenNovel]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d code object(s) drafted by an agent (%d following a rule, %d with no rule yet)", n, c["written_"+WrittenRule], c["written_"+WrittenNovel]))
	}
	if n := c["written_"+WrittenPerson]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d approved by a person earlier", n))
	}
	if n := c["written_"+WrittenNone]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d that need a person", n))
	}
	return strings.Join(parts, "; ") + "."
}
