// Package review records the migration lead's decisions on the factory's
// prompts. Accepting writes a private rule (the learning); rejecting writes a
// negative example so the same translation is never proposed again.
package review

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/rules"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/signature"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/stages"
)

// List returns reviews with the given status ("" for all).
func List(ctx context.Context, env *mf.Env, status, fleet string) ([]stages.Review, error) {
	rows, err := env.Store.DB.Query(ctx, `select v.id, v.migration_id, v.object, coalesce(v.signature,''), v.kind, v.status, v.proposal, v.created_at
		from reviews v join migrations m on m.id = v.migration_id
		where ($1='' or v.status=$1) and ($2='' or m.fleet=$2) order by v.id`, status, fleet)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stages.Review
	for rows.Next() {
		var r stages.Review
		var prop []byte
		if err := rows.Scan(&r.ID, &r.MigrationID, &r.Object, &r.Signature, &r.Kind, &r.Status, &prop, &r.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(prop, &r.Proposal)
		out = append(out, r)
	}
	return out, rows.Err()
}

func get(ctx context.Context, env *mf.Env, id int64) (*stages.Review, error) {
	rs, err := List(ctx, env, "", "")
	if err != nil {
		return nil, err
	}
	for i := range rs {
		if rs[i].ID == id {
			return &rs[i], nil
		}
	}
	return nil, fmt.Errorf("no review #%d", id)
}

// Decision is accept, edit or reject.
type Decision struct {
	ID     int64
	Action string // accept | edit | reject
	File   string // replacement SQL for edit (from a file)
	SQL    string // replacement SQL for edit (inline)
	Note   string
	// SaveRule makes an edit a rule even when a rule already covers the signature (it is written as
	// this migration's private rule, and becomes the next version of the fleet's when promoted).
	SaveRule bool
}

// Decide records a decision and its learning. It returns a one-line summary.
func Decide(ctx context.Context, env *mf.Env, d Decision) (string, error) {
	r, err := get(ctx, env, d.ID)
	if err != nil {
		return "", err
	}
	if r.Status != "open" {
		return "", fmt.Errorf("review #%d is already %s", r.ID, r.Status)
	}
	m, err := stages.LoadMigration(ctx, env, r.MigrationID)
	if err != nil {
		return "", err
	}
	fleetPack := env.FleetPack(m.Fleet)
	actor := mf.Actor(ctx)
	if !mf.IsPerson(actor) {
		return "", fmt.Errorf("review decisions are a person's: %s may not decide", actor)
	}
	approver := mf.Name(actor)
	sql, _ := r.Proposal["sql"].(string)
	if d.Action == "edit" {
		if d.SQL != "" {
			sql = d.SQL
		} else {
			b, err := os.ReadFile(d.File)
			if err != nil {
				return "", fmt.Errorf("edit needs replacement SQL (--sql or --file): %w", err)
			}
			sql = string(b)
		}
		r.Proposal["sql"] = sql
	}
	status := map[string]string{"accept": "accepted", "edit": "edited", "reject": "rejected"}[d.Action]
	if status == "" {
		return "", fmt.Errorf("unknown action %q", d.Action)
	}
	r.Proposal["decision_note"] = d.Note
	var summary, ruleID string
	negative := false // a negative example memory was written

	switch {
	case d.Action == "reject":
		if r.Signature != "" && sql != "" {
			mk := meko.Marker{Kind: "reject", Attrs: map[string]string{"sig": r.Signature, "mig": meko.SafeValue(m.ID)},
				Summary: "Rejected translation for " + r.Object + ": " + d.Note}
			p, err := env.Pack(ctx, fleetPack)
			if err != nil {
				return "", err
			}
			if _, _, err := env.WritePointer(ctx, p, m.Conv, mk, "rejected.json", map[string]any{
				"signature": r.Signature, "object": r.Object, "sql": sql, "note": d.Note, "rejected_by": approver}); err != nil {
				return "", err
			}
			negative = true
		}
		_, _ = env.Store.DB.Exec(ctx, "update objects set status='rejected' where migration_id=$1 and object=$2", m.ID, r.Object)
		summary = fmt.Sprintf("Rejected #%d (%s); stored as a negative example — the next run proposes something different.", r.ID, r.Object)

	case (r.Kind == stages.ReviewImplement || r.Kind == stages.ReviewCreateDDL) && r.Signature != "" && !learns(ctx, env, m, r, d):
		// A rule already covers this signature: the decision approves this object, no second rule.
		if r.Kind == stages.ReviewImplement {
			if _, err := env.Store.DB.Exec(ctx, `update objects set status='approved', pg_sql=$3 where migration_id=$1 and object=$2`, m.ID, r.Object, sql); err != nil {
				return "", err
			}
		}
		covered := "an existing rule"
		if c, _ := rules.Covering(ctx, env, m.Fleet, m.ID, r.Signature); c != nil {
			covered = fmt.Sprintf("the %s rule v%d", c.Scope, c.V)
		}
		summary = fmt.Sprintf("%s #%d (%s): approved for %s; %s is already covered by %s, so no new rule.",
			capitalize(status), r.ID, r.Object, m.ID, r.Signature, covered)

	case r.Kind == stages.ReviewImplement:
		rule := rules.Rule{Kind: "rule", Signature: r.Signature, Category: "pattern", Action: rules.Guidance, Version: 1,
			Scope: "private", Fleet: m.Fleet, MigrationID: m.ID, Source: "review", ApprovedBy: approver,
			Example:  &rules.Example{TSQL: str(r.Proposal["tsql"]), PG: sql},
			Guidance: strings.TrimSpace(str(r.Proposal["notes"]) + " " + d.Note),
			Summary:  "Validated translation for " + describePattern(r.Signature) + " (approved by " + approver + ")",
			Evidence: map[string]any{"tests_passed": testsPassed(r.Proposal),
				"test_result": r.Proposal["test_result"], "migration": m.ID, "object": r.Object, "attempts": r.Proposal["attempts"],
				"model": r.Proposal["model"], "edited": d.Action == "edit"},
			SourceTrace: "conversation:" + m.Conv}
		if t := str(r.Proposal["tests_sql"]); t != "" {
			rule.Tests = []string{t}
		}
		ruleID, err = rules.Write(ctx, env, fleetPack, m.Conv, rule)
		if err != nil {
			return "", err
		}
		if _, err := env.Store.DB.Exec(ctx, `update objects set status='approved', pg_sql=$3 where migration_id=$1 and object=$2`, m.ID, r.Object, sql); err != nil {
			return "", err
		}
		summary = fmt.Sprintf("%s #%d (%s); learned private rule %s for %s.", capitalize(status), r.ID, r.Object, ruleID, r.Signature)

	case r.Kind == stages.ReviewCreateDDL:
		var rule rules.Rule
		b, _ := json.Marshal(r.Proposal["rule"])
		_ = json.Unmarshal(b, &rule)
		if rule.Signature == "" {
			rule = rules.Rule{Signature: r.Signature, Category: string(signature.CategoryOf(r.Signature)), Action: rules.Map}
		}
		if d.Action == "edit" {
			rule.PG = strings.TrimSpace(sql)
		}
		rule.Kind, rule.Version, rule.Scope, rule.Fleet, rule.MigrationID = "rule", 1, "private", m.Fleet, m.ID
		rule.Source, rule.ApprovedBy = "review", approver
		if rule.Summary == "" {
			rule.Summary = "Validated mapping for " + r.Signature
		}
		ruleID, err = rules.Write(ctx, env, fleetPack, m.Conv, rule)
		if err != nil {
			return "", err
		}
		summary = fmt.Sprintf("%s #%d; learned private rule %s for %s.", capitalize(status), r.ID, ruleID, r.Signature)

	default: // escalate, ddl_problem: the human owns it
		if strings.HasPrefix(r.Object, "construct:") || strings.HasPrefix(r.Object, "ddl:") {
			summary = fmt.Sprintf("%s #%d (%s): handled by the migration lead.", capitalize(status), r.ID, r.Object)
		} else {
			if _, err := env.Store.DB.Exec(ctx, `insert into objects(migration_id, object, kind, status, pg_sql, notes)
				values($1,$2,'escalated','approved',$3,$4) on conflict(migration_id, object) do update set status='approved', pg_sql=excluded.pg_sql, notes=excluded.notes`,
				m.ID, r.Object, sql, "hand-written by "+approver+": "+d.Note); err != nil {
				return "", err
			}
			if sql == "" {
				summary = fmt.Sprintf("%s #%d: %s is excluded from the translated schema (no SQL provided).", capitalize(status), r.ID, r.Object)
			} else {
				summary = fmt.Sprintf("%s #%d: hand-written SQL for %s will be used.", capitalize(status), r.ID, r.Object)
			}
		}
	}

	prop, _ := json.Marshal(r.Proposal)
	if _, err := env.Store.DB.Exec(ctx, `update reviews set status=$2, decided_at=now(), decision_note=$3, rule_memory_id=nullif($4,''), proposal=$5,
		decided_by=$6 where id=$1`, r.ID, status, d.Note, ruleID, string(prop), approver); err != nil {
		return "", err
	}
	env.Store.Emit(ctx, "review", m.ID, fmt.Sprintf("review #%d %s by %s", r.ID, status, approver))
	if ruleID != "" && r.Signature != "" {
		// An accepted fix resolves the matching context request right away.
		_, _ = env.Store.DB.Exec(ctx, `update gaps set status='resolved', resolved_by=$2, resolved_run=$3
			where lookup_key=$1 and status='open'`, r.Signature, ruleID, env.RunLabel)
		markGapsDirty(ctx, env, r.Signature)
	}
	fp, err := env.Pack(ctx, fleetPack)
	if err == nil {
		out := summary + "\nDecided by " + approver + "."
		if d.Note != "" {
			out += " Note: " + d.Note
		}
		_, _ = env.Meko.AddMessage(ctx, fp.ID, m.Conv, meko.Turn{
			Input: stages.TurnHeader(m, fmt.Sprintf("Review decision #%d", r.ID), "") + " · by " + approver +
				fmt.Sprintf("\nThe migration lead decides on %s (%s).", r.Object, r.Kind),
			Output: out,
			Metadata: map[string]any{"kind": "review_decision", "review_id": r.ID, "decision": status, "approved_by": approver,
				"rule_memory_id": ruleID, "migration_id": m.ID, "fleet": m.Fleet, "source_database": m.SourceDB, "object": r.Object, "signature": r.Signature},
		})
	}
	if ruleID != "" || negative {
		env.LogOp(ctx, fleetPack, fmt.Sprintf("Review #%d %s for %s (%s). %s", r.ID, status, m.ID, r.Object, summary),
			map[string]any{"migration_id": m.ID, "review_id": r.ID, "rule_memory_id": ruleID, "signature": r.Signature})
	}
	return summary, env.Monitor.Flush(ctx, nil)
}

func markGapsDirty(ctx context.Context, env *mf.Env, sig string) {
	gs, err := env.Monitor.Gaps(ctx, "where lookup_key=$1", sig)
	if err != nil {
		return
	}
	for _, g := range gs {
		env.Monitor.MarkDirty(g.Key)
	}
}

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func describePattern(sig string) string {
	return strings.TrimPrefix(sig, signature.Prefix)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// learns says whether a decision writes a rule: always when no rule covers the signature yet, and
// for an edit the person asked to save as a rule; otherwise the existing rule stays the one.
func learns(ctx context.Context, env *mf.Env, m *stages.Migration, r *stages.Review, d Decision) bool {
	if d.Action == "edit" && d.SaveRule {
		return true
	}
	c, err := rules.Covering(ctx, env, m.Fleet, m.ID, r.Signature)
	return err != nil || c == nil
}

// testsPassed says whether a proposal's tests all passed ("n / n tests passed", or "passed").
func testsPassed(p map[string]any) bool {
	res := str(p["test_result"])
	if strings.HasPrefix(res, "passed") {
		return true
	}
	var n, m int
	if _, err := fmt.Sscanf(res, "%d / %d tests passed", &n, &m); err == nil {
		return m > 0 && n == m
	}
	return false
}
