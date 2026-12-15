package stages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/rules"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/sandbox"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/scratch"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/signature"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/source"
)

// Object statuses.
const (
	ObjAccepted = "accepted" // rule-backed and tests passed
	ObjApproved = "approved" // a human accepted or edited it
	ObjReview   = "review"   // waiting for the lead
	ObjRejected = "rejected"
	ObjWaiting  = "waiting" // its agent task isn't answered yet
	// ObjDrafted: translate wrote it (an agent's first answer) and nothing has run it yet.
	ObjDrafted = "drafted"
	// ObjNeedsPerson: the factory doesn't attempt it (a guardrail, or policy sends it to a person);
	// the test stage opens its review.
	ObjNeedsPerson = "needs_person"
)

// foundMap implements Resolver over lookup results.
type foundMap map[string]*rules.Found

func (f foundMap) Rule(sig string) *rules.Rule {
	if x := f[sig]; x != nil {
		return &x.Rule
	}
	return nil
}

type translator struct {
	env    *mf.Env
	m      *Migration
	rc     runctx.RunContext
	res    mf.Resolved
	schema *model.Schema
	lk     *rules.Lookup
	found  foundMap
	namer  Namer
	base   *scratch.DB
	mu     sync.Mutex
	opened int // reviews opened this run
	llmObj int // objects translated by the model this run
	// waiting counts constructs and objects whose agent task isn't answered yet.
	waiting int
	// sandboxDSN is the test branch this run tests on; branch its name.
	sandboxDSN string
	branch     string
	amp        *sandbox.AMP
	br         *sandbox.Branch
	ddl        DDLResult // the translated tables, for implement prompts (tablesFor)
	exts       string    // extensions the target offers
	// src reads the live source for round-trip tests (nil for an export).
	src *sql.DB
	// draft is the translate stage: write, don't run. stage is "translate" or "test".
	draft bool
	stage string
	// drafts are the constructs whose rule this run is an agent's untested draft; tested says, per
	// construct, how its drafted rule did in the test stage; failed are the table statements that
	// didn't apply.
	drafts map[string]bool
	// blocked is the table problems that are only a construct waiting for a person: the problem's
	// text, then the construct's signature (see waitsForConstruct).
	blocked map[string]string
	tested  map[string]string
	failed  []string
}

// Translate runs stage 3: it writes the whole PostgreSQL schema without a Postgres to try it on.
// Tables come from rules, and an agent drafts each construct no rule covers and each code object,
// once. Nothing is tested, no rule is saved and no review is opened here: the test stage does all
// three. It needs no target, so it runs whether or not Meko is linked to Meko Cloud. It returns
// the resulting status.
func Translate(ctx context.Context, env *mf.Env, m *Migration) (string, error) {
	return translate(ctx, env, m, true)
}

// Test runs stage 4: it makes the fleet's target cluster if the fleet has none (which needs Meko
// linked to Meko Cloud) and the migration's database in it, then proves the translation on a
// branch of the cluster. Each drafted rule and
// object is run with its tests, a failure goes back to the agent as its next attempt, a rule whose
// tests pass is saved, what still needs a decision goes to a person with its test results, and the
// whole schema must compile. The agent's first answers are translate's drafts: the same question
// is the same agent task. It returns the resulting status.
func Test(ctx context.Context, env *mf.Env, m *Migration) (string, error) {
	if !m.Target.Provisioned() || m.TargetDB == "" {
		if err := provisionTarget(ctx, env, m); err != nil {
			return "", fmt.Errorf("test: make the target cluster: %w", err)
		}
		env.ReleaseCluster(m.ID)
		dsn, err := env.TargetDSN(m.Target)
		if err != nil {
			return "", err
		}
		if _, err := createTargetDB(ctx, env, m, dsn); err != nil {
			return "", fmt.Errorf("test: create the target database: %w", err)
		}
	}
	return translate(ctx, env, m, false)
}

// stageInput is what a translate or test turn says it was asked.
func stageInput(draft bool) string {
	if draft {
		return "Translate the schema to PostgreSQL: tables from rules, an agent's draft for every construct and code object no rule covers. Nothing is tested yet."
	}
	return "Test the translated schema on a branch of the target cluster: run every drafted rule and object with its tests, send failures back to the agent, save the rules that pass, compile the whole schema."
}

func translate(ctx context.Context, env *mf.Env, m *Migration, draft bool) (status string, err error) {
	stage := "test"
	if draft {
		stage = "translate"
	}
	ctx, asked := withAsked(ctx)
	defer func() {
		// Only a pass that ran to the end knows every task it asks: one cut short by an error or a
		// stop asked for fewer, and would cancel the rest.
		if err == nil {
			cancelStale(context.WithoutCancel(ctx), env, m.ID, asked.list())
		}
	}()
	runID, err := stageRun(ctx, env, m, stage)
	if err != nil {
		return "", err
	}
	res, err := env.ResolveContext(ctx, m.Fleet, m.ID, stage)
	if err != nil {
		return "", err
	}
	schema, err := loadSchema(m.Path)
	if err != nil {
		return "", err
	}
	t := &translator{env: env, m: m, rc: res.RC, res: res, schema: schema, draft: draft, stage: stage,
		lk:     &rules.Lookup{Env: env, Fleet: m.Fleet, MigrationID: m.ID, Stage: stage},
		namer:  Namer{Preserve: res.RC.Naming == "preserve"},
		drafts: map[string]bool{}, tested: map[string]string{}}

	sigs := signature.Of(schema)
	statuses, found, err := lookupAll(ctx, t.lk, sigs, res.RC, nil)
	if err != nil {
		return "", err
	}
	t.found = found

	// Translations may use the extensions the target offers. Translate has no target to ask, so it
	// uses the list the factory last read from one (or the one Meko Cloud's Postgres ships with):
	// the same words in both stages keep the agent's tasks the same.
	t.exts = targetExtensions(ctx, env, m.Target, draft)
	if !draft {
		// The sandbox: the test branch of the fleet's target cluster, shared with the fleet's other
		// test runs and taken the first time something needs testing (a round that only files tasks
		// doesn't need one).
		if t.amp, err = env.Sandbox(m.Target, res.RC.Sandbox); err != nil {
			return "", err
		}
		defer func() {
			if t.br != nil {
				_ = t.amp.Release(context.Background(), t.br)
			}
		}()
		if m.Live() {
			if t.src, err = env.SourceDB(m.SourceKind, m.SourceConn, m.SourceDBName); err != nil {
				return "", err
			}
			defer t.src.Close()
		}
	}

	// 1. Unknown types, functions and features: create_ddl (or escalate).
	for _, s := range statuses {
		if s.Known || s.Category == string(signature.Pattern) {
			continue
		}
		if err := t.resolveConstruct(ctx, s); err != nil {
			return "", err
		}
	}

	// Tables and code need every type, function and feature rule: while any of those agent tasks is
	// open, yield now (round 1) instead of filing code tasks against an incomplete schema.
	if t.waiting > 0 {
		if err := setStatus(ctx, env, m.ID, Waiting, ""); err != nil {
			return "", err
		}
		what := "re-runs when they're answered, then translates tables and code"
		if !draft {
			what = "re-runs when they're answered, then tests them, the tables and the code"
		}
		return Waiting, finishStage(ctx, env, m, runID, stageTurn{
			Stage:  stage,
			Input:  stageInput(draft),
			Output: fmt.Sprintf("Round 1: %d unknown type, function or feature construct(s) filed as agent tasks; the stage gave its slot back and %s.", t.waiting, what),
			Reasoning: fmt.Sprintf("Unknown-translation policy (org v%d%s): types %s (auto-apply %v), functions %s. Tables and code objects wait for these rules so their tasks see the final target schema.",
				res.OrgVersion, fleetNote(res), res.RC.UnknownTranslation.DataTypes.Strategy, res.RC.UnknownTranslation.DataTypes.AutoApplyIfTestsPass, res.RC.UnknownTranslation.Functions.Strategy),
			Plan:   []string{"File agent tasks for unknown constructs", "Yield the slot", "Re-run when answered"},
			Meta:   map[string]any{"status": Waiting, "waiting_tasks": t.waiting, "round": 1, "sandbox_branch": t.branch, "context_sources": res.Sources},
			Status: "waiting",
		})
	}

	// 2. Deterministic table DDL: applied to a fresh scratch database when testing, only written
	// when drafting.
	ddl := GenerateDDL(schema, t.found, DDLOptions{Namer: t.namer, CollationPolicy: res.RC.CollationPolicy})
	if t.blocked, err = t.waitsForConstruct(ctx, ddl); err != nil {
		return "", err
	}
	var tableSQL []string
	if draft {
		tableSQL = append(append(append(append([]string{}, ddl.Prelude...), ddl.Tables...), ddl.Constraints...), ddl.Indexes...)
	} else {
		if err := t.sandbox(ctx); err != nil {
			return "", err
		}
		t.base, err = scratch.Create(ctx, t.sandboxDSN, scratchDBName("scratch", m))
		if err != nil {
			return "", err
		}
		defer t.base.Drop(context.Background())
		if tableSQL, err = t.applyTables(ctx, &ddl); err != nil {
			return "", err
		}
	}
	t.ddl = ddl

	// 3. Code objects in dependency order.
	codeSQL, err := t.translateCode(ctx)
	if err != nil {
		return "", err
	}

	var open int
	_ = env.Store.DB.QueryRow(ctx, "select count(*) from reviews where migration_id=$1 and status='open'", m.ID).Scan(&open)
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return "", err
	}
	full := assemble(m, res, ddl, tableSQL, codeSQL, draft)
	out := outDir(env, m)
	// The translated tables and code, apart (object_get shows an agent the target tables).
	_ = os.WriteFile(filepath.Join(out, "workbench.json"), mustJSON(map[string]any{"tables": tableSQL, "code": codeSQL}), 0o600)
	prov := t.provenance(ctx, ddl)
	view := t.view(ctx, statuses, ddl)

	if draft {
		// The draft keeps its own files: the test stage writes schema.pg.sql, which apply reads.
		_ = os.WriteFile(filepath.Join(out, "schema.draft.pg.sql"), []byte(full), 0o600)
		_ = os.WriteFile(filepath.Join(out, "translate.json"), mustJSON(view), 0o600)
		status := Translated
		if t.waiting > 0 {
			status = Waiting
		}
		art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-schema.draft.pg.sql", "application/sql", []byte(full))
		if err != nil {
			return "", err
		}
		if err := setStatus(ctx, env, m.ID, status, ""); err != nil {
			return "", err
		}
		summary := fmt.Sprintf("Waiting for %d agent task(s): the stage filed them and gave its slot back; it re-runs once they're answered.", t.waiting)
		if status == Translated {
			summary = fmt.Sprintf("Translated: the whole schema is written and nothing is tested yet. %s The test stage runs it on a branch of the target cluster in Meko Cloud.", view.Summary())
		}
		err = finishStage(ctx, env, m, runID, stageTurn{
			Stage:  stage,
			Input:  stageInput(true),
			Output: summary,
			Reasoning: fmt.Sprintf("Unknown-translation policy (org v%d%s): types %s, procs %s, triggers %s; naming %s; collation_policy %s. A draft is one answer per question and isn't run: testing, retries, saving rules and reviews are the test stage's.",
				res.OrgVersion, fleetNote(res), res.RC.UnknownTranslation.DataTypes.Strategy,
				res.RC.UnknownTranslation.StoredProcedures.Strategy, res.RC.UnknownTranslation.Triggers.Strategy, res.RC.Naming, res.RC.CollationPolicy),
			Plan: []string{"Look up every construct's rule", "Draft a rule for each unknown type and function", "Generate table DDL from rules",
				"Draft each code object with its rules"},
			Meta: map[string]any{"artifacts": map[string]string{"schema_draft_pg_sql": art}, "status": status, "waiting_tasks": t.waiting,
				"rules_used": ddl.RulesUsed, "context_sources": res.Sources, "counts": view.Counts},
			Artifact: art, Status: strings.ToLower(status),
		})
		return status, err
	}

	_ = os.WriteFile(filepath.Join(out, "schema.pg.sql"), []byte(full), 0o600)
	_ = os.WriteFile(filepath.Join(out, "provenance.json"), mustJSON(prov), 0o600)
	_ = os.WriteFile(filepath.Join(out, "test.json"), mustJSON(view), 0o600)

	status, gateErr := NeedsReview, ""
	if t.waiting > 0 {
		status = Waiting
	} else if open == 0 {
		gate, err := scratch.Create(ctx, t.sandboxDSN, scratchDBName("gate", m))
		if err != nil {
			return "", err
		}
		if err := gate.Exec(ctx, full); err != nil {
			status, gateErr = Failed, "compile gate: "+err.Error()
		} else {
			status = Tested
		}
		gate.Drop(context.Background())
	}
	if status == Tested || status == Failed {
		view.Gate = "passed"
		if gateErr != "" {
			view.Gate = gateErr
		}
		_ = os.WriteFile(filepath.Join(out, "test.json"), mustJSON(view), 0o600)
	}
	art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-schema.pg.sql", "application/sql", []byte(full))
	if err != nil {
		return "", err
	}
	provArt, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-provenance.json", "application/json", mustJSON(prov))
	if err != nil {
		return "", err
	}
	if err := setStatus(ctx, env, m.ID, status, gateErr); err != nil {
		return "", err
	}
	var summary string
	switch status {
	case Tested:
		summary = fmt.Sprintf("Tested: whole schema compiled on a fresh scratch database (compile gate passed). %d code object(s) answered by an agent this run (with the matching rules as guidance), %d kept from earlier runs or approvals.", t.llmObj, len(prov.Objects)-t.llmObj)
	case Waiting:
		summary = fmt.Sprintf("Waiting for %d agent task(s): the stage filed them and gave its slot back; it re-runs once they're answered. %d open review(s).", t.waiting, open)
	case NeedsReview:
		summary = fmt.Sprintf("Waiting for the migration lead: %d open review(s) (%d opened this run). The migration releases its slot until they are decided.", open, t.opened)
	default:
		summary = "Compile gate failed: " + gateErr
	}
	summary += "\n\n" + Breakdown(prov, len(schema.Tables))
	if learned := t.learnedRules(ctx); learned != "" {
		summary += "\n" + learned
	}
	err = finishStage(ctx, env, m, runID, stageTurn{
		Stage:  stage,
		Input:  stageInput(false),
		Output: summary,
		Reasoning: fmt.Sprintf("Unknown-translation policy (org v%d%s): types %s (auto-apply %v), procs %s, triggers %s, max_attempts %d; naming %s; collation_policy %s.",
			res.OrgVersion, fleetNote(res), res.RC.UnknownTranslation.DataTypes.Strategy, res.RC.UnknownTranslation.DataTypes.AutoApplyIfTestsPass,
			res.RC.UnknownTranslation.StoredProcedures.Strategy, res.RC.UnknownTranslation.Triggers.Strategy, res.RC.UnknownTranslation.MaxAttempts,
			res.RC.Naming, res.RC.CollationPolicy),
		Plan: []string{"Test each drafted rule on scratch Postgres; save the ones that pass", "Apply the table DDL",
			"Test each code object on scratch Postgres; retry failures with the agent", "Prompt the lead for what still needs a decision", "Run the compile gate"},
		Meta: map[string]any{"artifacts": map[string]string{"schema_pg_sql": art, "provenance": provArt},
			"status": status, "open_reviews": open, "waiting_tasks": t.waiting, "sandbox_branch": t.branch,
			"rules_used": ddl.RulesUsed, "context_sources": res.Sources, "counts": view.Counts},
		Artifact: art, Status: strings.ToLower(status),
	})
	return status, err
}

// resolveConstruct handles one unknown type / function / feature signature.
func (t *translator) resolveConstruct(ctx context.Context, s SigStatus) error {
	object := "construct:" + s.Sig
	strat := t.rc.UnknownTranslation.StrategyFor(s.Category, "")
	prev, err := latestReview(ctx, t.env, t.m.ID, object)
	if err != nil {
		return err
	}
	if t.draft {
		return t.draftConstruct(ctx, s, strat, prev)
	}
	if prev != nil && prev.Status == "open" {
		return nil
	}
	if prev != nil && (prev.Status == "accepted" || prev.Status == "edited") {
		return nil // the approval wrote a private rule; it is found next lookup
	}
	if s.Category == string(signature.Escalate) || strat.Strategy == "escalate" {
		if prev == nil || prev.Status == "rejected" { // a rejection is no answer: ask again
			t.opened++
			_, err := openReview(ctx, t.env, t.m, object, s.Sig, ReviewEscalate, map[string]any{
				"notes":   "Guardrail: this construct always needs a human. Used by: " + strings.Join(s.Objects, ", "),
				"objects": s.Objects})
			return err
		}
		return nil
	}
	if strat.Strategy != "create_ddl" {
		t.opened++
		_, err := openReview(ctx, t.env, t.m, object, s.Sig, ReviewEscalate, map[string]any{"notes": "policy " + strat.Strategy})
		return err
	}
	neg := ""
	if prev != nil && prev.Status == "rejected" {
		neg = fmt.Sprintf("A previous proposal was rejected by the migration lead: %v", prev.Proposal["sql"])
	}
	prop, testErr := t.createDDL(ctx, s, neg)
	if errors.Is(testErr, llm.ErrPending) {
		t.waiting++
		return nil
	}
	t.drafts[s.Sig] = true
	if prop == nil {
		t.tested[s.Sig] = "the agent gave no usable answer: in your review inbox"
		t.opened++
		_, err := openReview(ctx, t.env, t.m, object, s.Sig, ReviewCreateDDL, map[string]any{"test_result": "agent failed: " + errString(testErr)})
		return err
	}
	synthetic := !t.m.Live() && s.Category == "type"
	if testErr == nil && strat.AutoApplyIfTestsPass && !synthetic {
		r := *prop
		r.Scope, r.Fleet, r.MigrationID, r.Source, r.Version = "private", t.m.Fleet, t.m.ID, "auto", 1
		if r.Evidence == nil {
			r.Evidence = map[string]any{}
		}
		r.Evidence["tests_passed"], r.Evidence["migration"], r.Evidence["run"], r.Evidence["auto_applied"] = true, t.m.ID, t.env.RunLabel, true
		r.ApprovedBy = "policy:auto_apply_if_tests_pass"
		if _, err := rules.Write(ctx, t.env, t.env.FleetPack(t.m.Fleet), t.m.Conv, r); err != nil {
			return err
		}
		t.found[s.Sig] = &rules.Found{Rule: r, Pack: t.env.FleetPack(t.m.Fleet)}
		t.tested[s.Sig] = SavedResult(r, "")
		return nil
	}
	result := "passed"
	if testErr != nil {
		result = "failed: " + testErr.Error()
	} else if synthetic {
		result = "passed on synthetic values only (no live source); policy sends it to review"
	}
	t.tested[s.Sig] = result + ": in your review inbox"
	t.opened++
	_, err = openReview(ctx, t.env, t.m, object, s.Sig, ReviewCreateDDL, map[string]any{
		"rule": prop, "sql": prop.PG, "prelude": prop.Prelude, "test_result": result, "notes": prop.Guidance,
		"sandbox_branch": t.branch})
	return err
}

// draftConstruct is resolveConstruct for the translate stage: it asks the agent for the rule, as
// the test stage will, and uses the answer untested for this run's tables and code when the test
// stage would use it once it passes (the policy auto-applies it). Nothing is saved and no review is
// opened: a construct that needs a person says so on the page and gets its review in test.
func (t *translator) draftConstruct(ctx context.Context, s SigStatus, strat runctx.Strategy, prev *Review) error {
	if prev != nil && (prev.Status == "open" || prev.Status == "accepted" || prev.Status == "edited") {
		return nil
	}
	if s.Category == string(signature.Escalate) || strat.Strategy != "create_ddl" {
		return nil
	}
	neg := ""
	if prev != nil && prev.Status == "rejected" {
		neg = fmt.Sprintf("A previous proposal was rejected by the migration lead: %v", prev.Proposal["sql"])
	}
	prop, err := t.createDDL(ctx, s, neg)
	if errors.Is(err, llm.ErrPending) {
		t.waiting++
		return nil
	}
	if prop == nil {
		return nil
	}
	t.drafts[s.Sig] = true
	synthetic := !t.m.Live() && s.Category == "type"
	if strat.AutoApplyIfTestsPass && !synthetic {
		r := *prop
		r.Scope, r.Fleet, r.MigrationID, r.Source, r.Version = "private", t.m.Fleet, t.m.ID, "draft", 1
		t.found[s.Sig] = &rules.Found{Rule: r, Pack: t.env.FleetPack(t.m.Fleet)}
	}
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// usages collects example usages of a signature for the prompt.
func (t *translator) usages(sig string) []string {
	var out []string
	name := strings.TrimPrefix(sig, signature.Prefix)
	kind, item, _ := strings.Cut(name, ":")
	for _, tb := range t.schema.Tables {
		for _, c := range tb.Columns {
			switch {
			case kind == "type" && c.Type.Name == item:
				out = append(out, fmt.Sprintf("column %s.%s %s", tb.Name, c.Name, c.Type))
			case kind == "fn" && strings.Contains(strings.ToLower(c.Default+c.Computed), item+"("):
				out = append(out, fmt.Sprintf("column %s.%s default/computed %s%s", tb.Name, c.Name, c.Default, c.Computed))
			case kind == "feature" && item == "ci_collation" && strings.Contains(strings.ToUpper(c.Collation), "_CI_"):
				out = append(out, fmt.Sprintf("column %s.%s COLLATE %s", tb.Name, c.Name, c.Collation))
			}
		}
	}
	for _, o := range t.schema.Code {
		for _, s := range signature.ForObject(o) {
			if s == sig {
				src := o.Source
				if len(src) > 1500 {
					src = src[:1500] + "\n..."
				}
				out = append(out, fmt.Sprintf("%s %s:\n%s", o.Kind, o.Name, src))
			}
		}
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// createDDLSystem is the create_ddl agent's system prompt; %s is the target's available extensions.
const createDDLSystem = `You are DB Migrate's create_ddl agent. You translate one SQL Server construct to PostgreSQL 18 and propose a reusable translation rule. The target is a Postgres cluster in Meko Cloud; extensions available there: %s (no others can be created). The factory tests your rule itself as soon as you reply (and sends any failure back as the next attempt): don't test it beforehand. Reply with a single JSON object and nothing else.`

// usefulExtensions are the extensions a translation might reach for; the prompt names the ones the
// target actually has.
var usefulExtensions = []string{"btree_gist", "citext", "fuzzystrmatch", "hstore", "intarray", "ltree", "pg_trgm", "pgcrypto", "tablefunc", "unaccent", "uuid-ossp"}

// defaultExtensions are the useful extensions Meko Cloud's Postgres offers, as read from its
// clusters: what a prompt says before the factory has a cluster of its own to ask.
const defaultExtensions = "fuzzystrmatch, hstore, pg_trgm, pgcrypto, tablefunc, unaccent"

// targetExtensions lists which useful extensions the target offers, for the prompts. The test
// stage asks the migration's cluster and remembers the answer; the translate stage, which has no
// cluster, uses what was last remembered (or defaultExtensions). The same list in both stages
// keeps a prompt, and so its agent task, the same: a draft is then the test stage's first answer.
func targetExtensions(ctx context.Context, env *mf.Env, target mf.Target, draft bool) string {
	known := defaultExtensions
	var saved string
	if env.Store.DB.QueryRow(ctx, "select value from settings where key='target_extensions'").Scan(&saved) == nil && saved != "" {
		known = saved
	}
	if draft {
		return known
	}
	dsn, err := env.TargetDSN(target)
	if err != nil {
		return known
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return known
	}
	defer conn.Close(ctx)
	var list string
	if err := conn.QueryRow(ctx, `select coalesce(string_agg(name, ', ' order by name), 'none') from pg_available_extensions where name = any($1)`,
		usefulExtensions).Scan(&list); err != nil {
		return known
	}
	if list != saved {
		_, _ = env.Store.DB.Exec(ctx, "insert into settings(key, value) values('target_extensions', $1) on conflict(key) do update set value=excluded.value", list)
	}
	return list
}

// createDDL asks the model for a rule for an unknown type/function/feature
// and tests it on scratch Postgres. It returns the rule and the test error. Drafting, it returns
// the first answer that parses, untested.
func (t *translator) createDDL(ctx context.Context, s SigStatus, negative string) (*rules.Rule, error) {
	var schemaHint, testHint string
	switch s.Category {
	case "type":
		schemaHint = `{"pg": "<postgres type template; use $1,$2 for the source type's arguments, $p1 for fractional-second precision clamped to 6>", "pg_max": "<type when the first arg is MAX, or empty>", "prelude": ["<statements needed first, e.g. CREATE EXTENSION IF NOT EXISTS ltree>"], "samples": ["<3 SQL literals valid for the postgres type, representing typical source values>"], "guidance": "<how values and semantics differ, for future migrations>", "summary": "<one line>"}`
		testHint = "The rule is tested by creating a column of that type and inserting your samples."
	case "fn":
		schemaHint = `{"pg": "<postgres expression template using $1,$2,... for the call's arguments, or empty if no single-expression mapping exists>", "test_sql": "<a SELECT statement that exercises the template with literal arguments>", "guidance": "<how to translate this function in code, including edge cases>", "summary": "<one line>"}`
		testHint = "The rule is tested by running test_sql."
	default:
		schemaHint = `{"guidance": "<how to translate this construct in PostgreSQL, precise and reusable>", "example_tsql": "<short T-SQL snippet>", "example_pg": "<equivalent PostgreSQL>", "test_sql": "<optional standalone PostgreSQL statement(s) demonstrating the PostgreSQL side, or empty>", "summary": "<one line>"}`
		testHint = "If test_sql is given it must run standalone on an empty database."
	}
	prompt := fmt.Sprintf("Construct: %s (category %s)\nUsages in database %s:\n- %s\n\n%s\nReturn JSON exactly in this shape:\n%s",
		s.Sig, s.Category, t.m.Name, strings.Join(t.usages(s.Sig), "\n- "), testHint, schemaHint)
	if negative != "" {
		prompt += "\n\n" + negative + "\nPropose something different."
	}
	var lastErr error
	for attempt := 1; attempt <= max(t.rc.UnknownTranslation.MaxAttempts, 1); attempt++ {
		resp, err := complete(ctx, t.env, t.m, t.stage, llm.Request{Kind: llm.KindDraftDDL, Purpose: "create_ddl " + s.Sig,
			Model: t.rc.Models.Translate, System: fmt.Sprintf(createDDLSystem, t.exts), Prompt: prompt, Schema: schemaHint, Object: "construct:" + s.Sig, Signature: s.Sig})
		if err != nil {
			return nil, err
		}
		var p struct {
			PG       string   `json:"pg"`
			PGMax    string   `json:"pg_max"`
			Prelude  []string `json:"prelude"`
			Samples  []string `json:"samples"`
			TestSQL  string   `json:"test_sql"`
			Guidance string   `json:"guidance"`
			Summary  string   `json:"summary"`
			ExTSQL   string   `json:"example_tsql"`
			ExPG     string   `json:"example_pg"`
		}
		if err := llm.JSON(resp.Text, &p); err != nil {
			lastErr = err
			prompt += "\n\nYour previous reply was not valid JSON. Reply with JSON only."
			continue
		}
		r := &rules.Rule{Kind: "rule", Signature: s.Sig, Category: s.Category, Action: rules.Map, PG: p.PG, PGMax: p.PGMax,
			Prelude: p.Prelude, Guidance: p.Guidance, Summary: p.Summary}
		if s.Category == "feature" || p.PG == "" {
			r.Action = rules.Guidance
		}
		if p.ExTSQL != "" {
			r.Example = &rules.Example{TSQL: p.ExTSQL, PG: p.ExPG}
		}
		if t.draft {
			// The translate stage has no Postgres: the answer is used as it is, and tested in test.
			return r, nil
		}
		var evidence string
		lastErr, evidence = t.testConstruct(ctx, s, r, p.Samples, p.TestSQL)
		r.Evidence = map[string]any{"round_trip": evidence, "sandbox_branch": t.branch}
		if lastErr == nil {
			r.Tests = append(r.Tests, p.TestSQL)
			r.Tests = append(r.Tests, p.Samples...)
			return r, nil
		}
		prompt += fmt.Sprintf("\n\nAttempt %d failed on PostgreSQL 18: %v\nFix it and reply with the full JSON again.", attempt, lastErr)
		if attempt == max(t.rc.UnknownTranslation.MaxAttempts, 1) {
			return r, lastErr
		}
	}
	return nil, lastErr
}

// sandbox takes the fleet's test branch on first use: the first run of the fleet makes it.
func (t *translator) sandbox(ctx context.Context) error {
	if t.br != nil {
		return nil
	}
	br, err := t.amp.Acquire(ctx, t.m.Fleet, func(reason string) { t.env.SetWaiting(ctx, t.m.ID, reason) })
	if err != nil {
		return fmt.Errorf("sandbox branch: %w", err)
	}
	t.br, t.sandboxDSN, t.branch = br, br.DSN, br.Name
	t.env.Store.Emit(ctx, "stage", t.m.ID, "test: testing on branch "+br.Name+" of the target cluster")
	return nil
}

func (t *translator) testConstruct(ctx context.Context, s SigStatus, r *rules.Rule, samples []string, testSQL string) (error, string) {
	if err := t.sandbox(ctx); err != nil {
		return err, ""
	}
	db, err := scratch.Create(ctx, t.sandboxDSN, scratchDBName("ddl", t.m))
	if err != nil {
		return err, ""
	}
	defer db.Drop(context.Background())
	stmts := append([]string{}, r.Prelude...)
	switch s.Category {
	case "type":
		if r.PG == "" {
			return fmt.Errorf("no postgres type proposed"), ""
		}
		var args []string
		name := strings.TrimPrefix(s.Sig, signature.Prefix+"type:")
	outer:
		for _, tb := range t.schema.Tables {
			for _, c := range tb.Columns {
				if c.Type.Name == name {
					args = c.Type.Args
					break outer
				}
			}
		}
		pgType := r.RenderType(args)
		stmts = append(stmts, "CREATE TEMP TABLE db_migrate_rt (v "+pgType+")")
		for _, smp := range samples {
			stmts = append(stmts, "INSERT INTO db_migrate_rt VALUES ("+smp+")")
		}
		stmts = append(stmts, "SELECT v FROM db_migrate_rt")
		if err := db.Try(ctx, stmts...); err != nil {
			return err, "the drafted samples failed"
		}
		if t.src == nil {
			return nil, fmt.Sprintf("%d drafted sample values inserted into %s (synthetic: no live source)", len(samples), pgType)
		}
		return t.roundTrip(ctx, db, name, pgType, r.Prelude)
	default:
		stmts = append(stmts, testSQL)
	}
	return db.Try(ctx, stmts...), "test_sql ran"
}

// valueShape is the form of a source value with the value itself left out, as round-trip errors
// go to the model, reviews and traces: digits become 9, letters a, the rest stays, so
// 13:45:30:123 is 99:99:99:999. Long values are cut.
func valueShape(v string) string {
	var b strings.Builder
	n := 0
	for _, r := range v {
		if n == 40 {
			b.WriteString("…")
			break
		}
		switch {
		case unicode.IsDigit(r):
			b.WriteByte('9')
		case unicode.IsLetter(r):
			b.WriteByte('a')
		default:
			b.WriteRune(r)
		}
		n++
	}
	return b.String()
}

// errCode is a Postgres error's SQLSTATE, whose message can quote the value it refused.
func errCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "SQLSTATE " + pgErr.Code
	}
	return err.Error()
}

// roundTrip reads real values of every column of the source type over the read-only login, inserts
// each into a column of the drafted PostgreSQL type, reads it back and compares what it means:
// epoch milliseconds for temporal types (so a mapping that drops a DATETIMEOFFSET's offset fails),
// exact decimals for numbers, text for strings.
func (t *translator) roundTrip(ctx context.Context, db *scratch.DB, srcType, pgType string, prelude []string) (error, string) {
	samples, err := source.Samples(ctx, t.src, srcType, 20)
	if err != nil {
		return err, ""
	}
	if len(samples) == 0 {
		return nil, "no non-null " + srcType + " values in the source to round-trip"
	}
	tx, err := db.Conn.Begin(ctx)
	if err != nil {
		return err, ""
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, p := range prelude {
		if _, err := tx.Exec(ctx, p); err != nil {
			return err, ""
		}
	}
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE db_migrate_src (i int, v "+pgType+")"); err != nil {
		return err, ""
	}
	var bad []string
	for i, smp := range samples {
		if _, err := tx.Exec(ctx, "INSERT INTO db_migrate_src VALUES ($1, $2::text::"+pgType+")", i, smp.Literal); err != nil {
			bad = append(bad, fmt.Sprintf("sample %d (%s) rejected: %s", i+1, valueShape(smp.Literal), errCode(err)))
			break
		}
		var got string
		if err := tx.QueryRow(ctx, "SELECT "+source.PGProbe(srcType, "v")+" FROM db_migrate_src WHERE i=$1", i).Scan(&got); err != nil {
			bad = append(bad, fmt.Sprintf("sample %d (%s) read back: %s", i+1, valueShape(smp.Literal), errCode(err)))
			break
		}
		if !source.Same(srcType, smp.Probe, got) {
			bad = append(bad, fmt.Sprintf("sample %d (%s) read back as %s, source says %s", i+1, valueShape(smp.Literal), valueShape(got), valueShape(smp.Probe)))
		}
	}
	ev := fmt.Sprintf("round trip of %d live %s values from %s through %s on test branch %s", len(samples), srcType, t.m.SourceDBName, pgType, t.branch)
	if len(bad) > 0 {
		if len(bad) > 3 {
			bad = append(bad[:3], fmt.Sprintf("… %d more", len(bad)-3))
		}
		return fmt.Errorf("round trip with live source values failed: %s", strings.Join(bad, "; ")), ev + ": FAILED"
	}
	return nil, ev + ": all equal"
}

// waitsForConstruct picks, from the table problems, the ones that are only a construct waiting for
// a person: a column, default, check or index that couldn't be written because a construct has no
// rule yet, while a review that ends in a rule for it is the person's to decide. That is a
// create_ddl review (accepting it saves the rule); a construct that always goes to a person
// (escalate) gets no rule from its review, so its tables keep their own DDL review. In test the
// review is open (resolveConstruct opened it before the tables were made). In translate no review
// exists yet: it is one test will open, for a construct translate could only draft. Such a problem
// gets no review of its own (one construct used by three columns would otherwise ask for four
// decisions), and its table says what it waits for. Once the construct has a rule the next run
// writes the table with it.
func (t *translator) waitsForConstruct(ctx context.Context, ddl DDLResult) (map[string]string, error) {
	out := map[string]string{}
	holds := map[string]bool{}
	for p, sig := range ddl.Missing {
		if _, seen := holds[sig]; !seen {
			prev, err := latestReview(ctx, t.env, t.m.ID, "construct:"+sig)
			if err != nil {
				return nil, err
			}
			cat := string(signature.CategoryOf(sig))
			makesRule := cat != string(signature.Escalate) && t.rc.UnknownTranslation.StrategyFor(cat, "").Strategy == "create_ddl"
			switch {
			case prev != nil && prev.Status == "open":
				holds[sig] = prev.Kind == ReviewCreateDDL
			case t.draft:
				// Test asks for the rule again and reviews it, unless a review already settled it.
				holds[sig] = makesRule && (prev == nil || prev.Status == "rejected")
			}
		}
		if holds[sig] {
			out[p] = sig
		}
	}
	return out, nil
}

// applyTables applies prelude, tables, FKs and indexes to the base scratch
// database, raising a ddl_problem review for anything not translatable.
func (t *translator) applyTables(ctx context.Context, ddl *DDLResult) ([]string, error) {
	var applied []string
	for _, stmt := range append(append(append(append([]string{}, ddl.Prelude...), ddl.Tables...), ddl.Constraints...), ddl.Indexes...) {
		if err := t.base.Exec(ctx, stmt); err != nil {
			ddl.Problems = append(ddl.Problems, fmt.Sprintf("%s\n  -> %v", firstLine(stmt), err))
			t.failed = append(t.failed, stmt)
			continue
		}
		applied = append(applied, stmt)
	}
	for _, p := range ddl.Problems {
		if t.blocked[p] != "" {
			continue // the construct's own review settles it: not a second thing to decide
		}
		object := "ddl:" + firstLine(p)
		prev, err := latestReview(ctx, t.env, t.m.ID, object)
		if err != nil {
			return nil, err
		}
		switch {
		case prev == nil || prev.Status == "rejected":
			t.opened++
			if _, err := openReview(ctx, t.env, t.m, object, "", ReviewDDL, map[string]any{"notes": p}); err != nil {
				return nil, err
			}
		case prev.Status == "edited":
			// The lead supplied replacement SQL for this statement.
			if sql, _ := prev.Proposal["sql"].(string); sql != "" {
				if err := t.base.Exec(ctx, sql); err != nil {
					return nil, fmt.Errorf("edited DDL for %s does not apply: %w", object, err)
				}
				applied = append(applied, sql)
			}
		}
	}
	return applied, nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(l) > 120 {
		l = l[:120]
	}
	return l
}

// kindOrder sorts code objects so dependencies come first.
var kindOrder = map[model.CodeKind]int{model.Function: 0, model.View: 1, model.Procedure: 2, model.Trigger: 3}

// codeOrder is the code objects in the order they are created. Assess lists them in it too, so an
// object has the same row in every stage.
func codeOrder(code []model.CodeObject) []model.CodeObject {
	objs := append([]model.CodeObject(nil), code...)
	sort.SliceStable(objs, func(i, j int) bool { return kindOrder[objs[i].Kind] < kindOrder[objs[j].Kind] })
	return objs
}

type objRow struct {
	Status string
	SQL    string
}

func (t *translator) objRow(ctx context.Context, name string) (*objRow, error) {
	r := &objRow{}
	err := t.env.Store.DB.QueryRow(ctx, "select status, coalesce(pg_sql,'') from objects where migration_id=$1 and object=$2", t.m.ID, name).Scan(&r.Status, &r.SQL)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return nil, nil
		}
		return nil, err
	}
	return r, nil
}

func (t *translator) saveObj(ctx context.Context, o model.CodeObject, seq int, status, sql, tests, result, notes, conf string, refs []string, attempts int, reviewID int64) error {
	refsJSON, _ := json.Marshal(refs)
	sigs, _ := json.Marshal(signature.ForObject(o))
	_, err := t.env.Store.DB.Exec(ctx, `insert into objects(migration_id, object, kind, status, pg_sql, tests, test_result, rule_refs, notes,
		confidence, attempts, signatures, review_id, seq) values($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,nullif($13,0),$14)
		on conflict(migration_id, object) do update set status=excluded.status, pg_sql=excluded.pg_sql, tests=excluded.tests,
		test_result=excluded.test_result, rule_refs=excluded.rule_refs, notes=excluded.notes, confidence=excluded.confidence,
		attempts=excluded.attempts, signatures=excluded.signatures, review_id=excluded.review_id, seq=excluded.seq`,
		t.m.ID, o.Name.String(), string(o.Kind), status, sql, tests, result, string(refsJSON), notes, conf, attempts, string(sigs), reviewID, seq)
	return err
}

// translateCode translates every code object and returns the SQL that is
// part of the schema (accepted, approved, or provisionally applied).
func (t *translator) translateCode(ctx context.Context) ([]string, error) {
	var out []string
	for seq, o := range codeOrder(t.schema.Code) {
		sql, err := t.translateObject(ctx, o, seq)
		if err != nil {
			return nil, err
		}
		if sql != "" {
			out = append(out, sql)
		}
	}
	return out, nil
}

func (t *translator) translateObject(ctx context.Context, o model.CodeObject, seq int) (string, error) {
	name := o.Name.String()
	row, err := t.objRow(ctx, name)
	if err != nil {
		return "", err
	}
	prev, err := latestReview(ctx, t.env, t.m.ID, name)
	if err != nil {
		return "", err
	}
	if t.draft {
		return t.draftObject(ctx, o, seq, row, prev)
	}
	// Decided earlier: reuse.
	if row != nil && (row.Status == ObjApproved || row.Status == ObjAccepted) && row.SQL != "" {
		if err := t.base.Exec(ctx, row.SQL); err != nil {
			return "", fmt.Errorf("re-applying %s: %w", name, err)
		}
		return row.SQL, nil
	}
	if prev != nil && prev.Status == "open" {
		if sql, _ := prev.Proposal["sql"].(string); sql != "" {
			if t.base.Exec(ctx, sql) == nil {
				return sql, nil // provisional, so dependents can compile
			}
		}
		return "", nil
	}

	pattern := signature.PatternKey(o)
	if pattern == "" { // CLR, cross-database, linked server: guardrail
		if prev == nil || prev.Status == "rejected" {
			t.opened++
			id, err := openReview(ctx, t.env, t.m, name, escalationSig(o), ReviewEscalate, map[string]any{
				"notes": "Guardrail: " + escalationReason(o) + ". The factory does not attempt this; provide a hand-written PostgreSQL version with `meko db-migrate review edit`.",
				"tsql":  o.Source})
			if err != nil {
				return "", err
			}
			return "", t.saveObj(ctx, o, seq, ObjReview, "", "", "", "escalated", "", nil, 0, id)
		}
		return "", nil
	}
	strat := t.rc.UnknownTranslation.StrategyFor("pattern", string(o.Kind))
	patRule := t.found[pattern]
	if patRule == nil && strat.Strategy == "escalate" {
		if prev == nil || prev.Status == "rejected" {
			t.opened++
			id, err := openReview(ctx, t.env, t.m, name, pattern, ReviewEscalate, map[string]any{
				"notes": "Run-context policy sends unknown " + string(o.Kind) + " patterns straight to a human (strategy escalate).", "tsql": o.Source})
			if err != nil {
				return "", err
			}
			return "", t.saveObj(ctx, o, seq, ObjReview, "", "", "", "policy escalate", "", nil, 0, id)
		}
		return "", nil
	}

	modelName := t.rc.Models.Translate
	if patRule == nil {
		modelName = t.rc.Models.Novel
	}
	neg := t.negatives(ctx, pattern, prev)
	res, err := t.implement(ctx, o, modelName, neg)
	if errors.Is(err, llm.ErrPending) {
		t.waiting++
		return "", t.saveObj(ctx, o, seq, ObjWaiting, "", "", "", "waiting for an agent task answer", "", t.ruleRefs(o), res.attempts, 0)
	}
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.llmObj++
	t.mu.Unlock()
	refs := t.ruleRefs(o)
	result := res.result.String() // "n / m tests passed", with the failures
	if res.result.Total == 0 && res.testErr != nil {
		result = "failed: " + res.testErr.Error()
	}
	if patRule != nil && res.testErr == nil {
		if err := t.base.Exec(ctx, res.SQL); err != nil {
			result = "failed on apply: " + err.Error()
		} else {
			return res.SQL, t.saveObj(ctx, o, seq, ObjAccepted, res.SQL, res.Tests, result, res.Notes, res.Confidence, refs, res.attempts, 0)
		}
	}
	// Unknown pattern (or a rule-backed attempt that failed): prompt the lead.
	t.opened++
	id, err := openReview(ctx, t.env, t.m, name, pattern, ReviewImplement, map[string]any{
		"tsql": o.Source, "sql": res.SQL, "tests_sql": res.Tests, "tests": res.TestList, "test_result": result,
		"tests_passed": res.result.Passed, "tests_total": res.result.Total, "failures": res.result.Failures,
		"history": res.history, "notes": res.Notes, "sandbox_branch": t.branch,
		"confidence": res.Confidence, "attempts": res.attempts, "model": modelName, "rules_used": refs,
		"signatures": signature.ForObject(o)})
	if err != nil {
		return "", err
	}
	if err := t.saveObj(ctx, o, seq, ObjReview, res.SQL, res.Tests, result, res.Notes, res.Confidence, refs, res.attempts, id); err != nil {
		return "", err
	}
	if res.testErr == nil && t.base.Exec(ctx, res.SQL) == nil {
		return res.SQL, nil
	}
	return "", nil
}

// draftObject is translateObject for the translate stage: the agent's first answer for the object,
// kept as written. Nothing runs it, no review is opened, and an object the factory doesn't attempt
// (a guardrail, or a policy that sends its kind to a person) is only marked: test opens its review.
func (t *translator) draftObject(ctx context.Context, o model.CodeObject, seq int, row *objRow, prev *Review) (string, error) {
	// Decided earlier (a re-run after a review): keep it.
	if row != nil && (row.Status == ObjApproved || row.Status == ObjAccepted) && row.SQL != "" {
		return row.SQL, nil
	}
	if prev != nil && prev.Status == "open" {
		sql, _ := prev.Proposal["sql"].(string)
		return sql, nil
	}
	pattern := signature.PatternKey(o)
	if pattern == "" { // CLR, cross-database, linked server: guardrail
		return "", t.saveObj(ctx, o, seq, ObjNeedsPerson, "", "", "", "Guardrail: "+escalationReason(o)+". The factory does not attempt this: it needs a hand-written PostgreSQL version, asked for in test.", "", nil, 0, 0)
	}
	strat := t.rc.UnknownTranslation.StrategyFor("pattern", string(o.Kind))
	patRule := t.found[pattern]
	if patRule == nil && strat.Strategy == "escalate" {
		return "", t.saveObj(ctx, o, seq, ObjNeedsPerson, "", "", "", "Policy sends unknown "+string(o.Kind)+" patterns straight to a person (strategy escalate): asked for in test.", "", nil, 0, 0)
	}
	modelName := t.rc.Models.Translate
	if patRule == nil {
		modelName = t.rc.Models.Novel
	}
	res, err := t.implement(ctx, o, modelName, t.negatives(ctx, pattern, prev))
	if errors.Is(err, llm.ErrPending) {
		t.waiting++
		return "", t.saveObj(ctx, o, seq, ObjWaiting, "", "", "", "waiting for an agent task answer", "", t.ruleRefs(o), res.attempts, 0)
	}
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.llmObj++
	t.mu.Unlock()
	if strings.TrimSpace(res.SQL) == "" {
		return "", t.saveObj(ctx, o, seq, ObjDrafted, "", "", "", "the agent gave no usable answer; test asks again", "", t.ruleRefs(o), res.attempts, 0)
	}
	return res.SQL, t.saveObj(ctx, o, seq, ObjDrafted, res.SQL, res.Tests, "", res.Notes, res.Confidence, t.ruleRefs(o), res.attempts, 0)
}

func escalationSig(o model.CodeObject) string {
	if o.FunctionKind == "clr" {
		return signature.Prefix + "function:clr"
	}
	for _, tg := range o.Tags {
		if signature.EscalateTags[tg] {
			return signature.Prefix + "feature:" + tg
		}
	}
	return ""
}

func escalationReason(o model.CodeObject) string {
	if o.FunctionKind == "clr" {
		return "CLR function (EXTERNAL NAME)"
	}
	var tags []string
	for _, tg := range o.Tags {
		if signature.EscalateTags[tg] {
			tags = append(tags, tg)
		}
	}
	return "uses " + strings.Join(tags, ", ")
}

// negatives collects rejected attempts for this pattern (Meko + this object).
func (t *translator) negatives(ctx context.Context, pattern string, prev *Review) []string {
	var out []string
	if prev != nil && prev.Status == "rejected" {
		out = append(out, fmt.Sprintf("Rejected for this object (%s): %v", prev.Proposal["decision_note"], prev.Proposal["sql"]))
	}
	fp, err := t.env.Pack(ctx, t.env.FleetPack(t.m.Fleet))
	if err != nil {
		return out
	}
	so, err := t.env.Monitor.Search(ctx, mf.SearchReq{Pack: fp, Purpose: "negative_examples", Key: pattern,
		Query: "[mf:reject sig=" + pattern + "]", Kind: "reject", MigrationID: t.m.ID, Fleet: t.m.Fleet, Stage: t.stage,
		Match: func(mk meko.Marker) bool { return mk.Attrs["sig"] == pattern }})
	if err != nil {
		return out
	}
	t.env.Monitor.Outcome(ctx, so, fmt.Sprintf("%d negative examples", len(so.Exact)), nil)
	for _, h := range so.Exact {
		b, err := t.env.Artifact(ctx, fp, h.Marker.Attrs["art"])
		if err == nil {
			out = append(out, "Previously rejected translation (do not repeat it): "+string(b))
		}
	}
	return out
}

func (t *translator) ruleRefs(o model.CodeObject) []string {
	var refs []string
	for _, s := range signature.ForObject(o) {
		if f := t.found[s]; f != nil {
			ref := fmt.Sprintf("%s → %s v%d (%s", s, f.Rule.Scope, max(f.Rule.Version, 1), f.Rule.Source)
			if from, _ := f.Rule.Evidence["learned_in"].(string); from != "" && from != t.m.ID {
				ref += ", learned in " + from
			}
			if f.Rule.ApprovedBy != "" {
				ref += ", approved by " + f.Rule.ApprovedBy
			}
			refs = append(refs, ref+")")
		} else {
			refs = append(refs, s+" → no rule")
		}
	}
	return refs
}

type implResult struct {
	SQL        string         `json:"sql"`
	TestList   []scratch.Test `json:"tests"`
	Notes      string         `json:"notes"`
	Confidence string         `json:"confidence"`
	// Tests is the test list as one script, for display and the objects table.
	Tests    string             `json:"-"`
	attempts int                `json:"-"`
	testErr  error              `json:"-"`
	result   scratch.TestResult `json:"-"`
	history  []string           `json:"-"`
}

func testsScript(tests []scratch.Test) string {
	var b strings.Builder
	for i, t := range tests {
		name := t.Name
		if name == "" {
			name = fmt.Sprintf("test %d", i+1)
		}
		fmt.Fprintf(&b, "-- %s\n%s\n\n", name, strings.TrimSpace(t.SQL))
	}
	return strings.TrimSpace(b.String())
}

const implementSystem = `You are DB Migrate's translate agent. You translate one SQL Server object to PostgreSQL 18 (SQL or PL/pgSQL) so that it behaves the same.
Rules you are given are validated organizational knowledge: follow them.
Requirements:
- "sql" creates exactly this object with CREATE OR REPLACE, schema-qualified, using the exact identifiers from the target DDL (lower-case, unquoted unless reserved).
- Procedures that return result sets become functions returning TABLE; OUTPUT parameters become INOUT parameters of a PROCEDURE.
- Triggers become a trigger function plus CREATE TRIGGER (drop the trigger first with DROP TRIGGER IF EXISTS).
- "tests" is a list of independent tests, each {"name": "<what it checks>", "sql": "<statements>"}. Each test inserts the minimal fixture rows it needs, then exercises the object in a DO block (or CALL / SELECT) that RAISEs EXCEPTION when a result differs from what the original T-SQL would produce. Write 4-12 tests covering normal cases and edge cases (NULLs, empty input, rounding, boundaries). Tests run one by one in savepoints of a transaction that is rolled back: never COMMIT or ROLLBACK.
Don't test your answer yourself: the factory runs your SQL and your tests on a branch of the target as soon as you reply, and sends any failure back to you as the next attempt.
Reply with a single JSON object: {"sql": "...", "tests": [{"name": "...", "sql": "..."}], "notes": "<what changed semantically and why>", "confidence": "high|medium|low"}`

const implementSchema = `{"sql": "<CREATE OR REPLACE ... for this object>", "tests": [{"name": "<what it checks>", "sql": "<fixture rows + DO block that RAISEs EXCEPTION on a wrong result>"}], "notes": "<semantic differences>", "confidence": "high|medium|low"}`

// tablesFor gives an implement prompt the translated DDL of the tables the object refers to, and of
// the tables those reference through foreign keys: column types, NOT NULL, defaults, identity, keys,
// checks and foreign keys, so the agent's tests can build fixtures the target accepts. When the source
// names no table it can match, every table is given. It depends only on the object and this run's
// table DDL, so an object's prompt (and its agent task's cache key) is the same in every round.
func (t *translator) tablesFor(o model.CodeObject) string {
	src := strings.ToLower(strings.NewReplacer("[", "", "]", "", `"`, "").Replace(o.Source))
	byTarget := map[string]*model.Table{}
	want := map[string]bool{}
	for _, tb := range t.schema.Tables {
		target := t.namer.Name(tb.Name)
		byTarget[target] = tb
		if refersTo(src, tb.Name) {
			want[target] = true
		}
	}
	for changed := true; changed; { // foreign-key parents, transitively
		changed = false
		for target := range want {
			for _, c := range byTarget[target].Constraints {
				if p := t.namer.Name(c.RefTable); c.Kind == model.ForeignKey && byTarget[p] != nil && !want[p] {
					want[p], changed = true, true
				}
			}
		}
	}
	all := len(want) == 0
	tableOf := func(stmt, prefix string) string {
		if !strings.HasPrefix(stmt, prefix) {
			return ""
		}
		if f := strings.Fields(strings.TrimPrefix(stmt, prefix)); len(f) > 0 {
			return strings.TrimSuffix(f[0], "(")
		}
		return ""
	}
	var b strings.Builder
	for _, stmt := range t.ddl.Tables {
		if name := tableOf(stmt, "CREATE TABLE "); name != "" && (all || want[name]) {
			b.WriteString(terminate(stmt) + "\n")
		}
	}
	for _, stmt := range t.ddl.Constraints {
		if name := tableOf(stmt, "ALTER TABLE "); name != "" && (all || want[name]) {
			b.WriteString(terminate(stmt) + "\n")
		}
	}
	return b.String()
}

// validatedTests are a pattern rule's tests when they validated its example: all of them passed and
// the example is the SQL they ran against (not a person's later edit). Otherwise "".
func validatedTests(r rules.Rule) string {
	if r.Category != "pattern" || len(r.Tests) == 0 || r.Evidence["tests_passed"] != true || r.Evidence["edited"] == true {
		return ""
	}
	return strings.Join(r.Tests, "\n\n")
}

// refersTo says whether T-SQL source (lower-cased, brackets and quotes removed) names a table: by
// schema-qualified name, or by bare name right after FROM, JOIN, INTO, UPDATE, MERGE, USING or TABLE.
func refersTo(src string, n model.Name) bool {
	obj := regexp.QuoteMeta(strings.ToLower(n.Object))
	if n.Schema != "" && regexp.MustCompile(`(^|[^a-z0-9_.])`+regexp.QuoteMeta(strings.ToLower(n.Schema))+`\.`+obj+`($|[^a-z0-9_])`).MatchString(src) {
		return true
	}
	return regexp.MustCompile(`\b(from|join|into|update|merge|using|table)\s+` + obj + `($|[^a-z0-9_.])`).MatchString(src)
}

func (t *translator) implement(ctx context.Context, o model.CodeObject, modelName string, negatives []string) (implResult, error) {
	ddl := t.tablesFor(o)
	var rulesText strings.Builder
	for _, s := range signature.ForObject(o) {
		f := t.found[s]
		if f == nil {
			fmt.Fprintf(&rulesText, "- %s: NO RULE YET (novel construct; translate carefully and explain in notes)\n", s)
			continue
		}
		fmt.Fprintf(&rulesText, "- %s [%s rule v%d]: %s", s, f.Rule.Scope, max(f.Rule.Version, 1), f.Rule.Summary)
		if f.Rule.PG != "" {
			fmt.Fprintf(&rulesText, " | template: %s", f.Rule.PG)
		}
		if f.Rule.Guidance != "" {
			fmt.Fprintf(&rulesText, " | guidance: %s", f.Rule.Guidance)
		}
		if f.Rule.Example != nil {
			fmt.Fprintf(&rulesText, "\n  example T-SQL: %s\n  example PostgreSQL: %s", f.Rule.Example.TSQL, f.Rule.Example.PG)
		}
		if tests := validatedTests(f.Rule); tests != "" {
			fmt.Fprintf(&rulesText, "\n  tests that passed with this example (adapt them to this object and its tables):\n%s", tests)
		}
		rulesText.WriteString("\n")
	}
	prompt := fmt.Sprintf("Object: %s %s\nNaming policy: %s\n\nT-SQL source:\n%s\n\nTarget PostgreSQL tables this object uses (already created, with their constraints; fixtures must satisfy them; other translated objects of this database are created before this one in dependency order):\n%s\nRules for this object's constructs:\n%s",
		o.Kind, o.Name, t.rc.Naming, o.Source, ddl, rulesText.String())
	if len(negatives) > 0 {
		prompt += "\nNegative examples:\n- " + strings.Join(negatives, "\n- ") + "\n"
	}
	var best implResult
	maxAttempts := max(t.rc.UnknownTranslation.MaxAttempts, 1)
	reviewAt := t.rc.UnknownTranslation.ReviewIfPassRate
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		resp, err := complete(ctx, t.env, t.m, t.stage, llm.Request{Kind: llm.KindDraftImpl,
			Purpose: fmt.Sprintf("implement %s (attempt %d)", o.Name, attempt), Model: modelName, System: implementSystem + "\nExtensions available on the target: " + t.exts + ".",
			Prompt: prompt, Schema: implementSchema, Object: o.Name.String(), Signature: signature.PatternKey(o)})
		if err != nil {
			return best, err // ErrPending: the stage yields and comes back
		}
		var r implResult
		if err := llm.JSON(resp.Text, &r); err != nil || strings.TrimSpace(r.SQL) == "" {
			best.history = append(best.history, fmt.Sprintf("attempt %d: reply was not the requested JSON", attempt))
			if best.SQL == "" {
				best.testErr, best.attempts = fmt.Errorf("reply was not the requested JSON"), attempt
			}
			prompt += "\n\nYour previous reply was not valid JSON with a non-empty \"sql\" and a \"tests\" list. Reply with JSON only."
			continue
		}
		r.attempts = attempt
		r.Tests = testsScript(r.TestList)
		if t.draft {
			// The translate stage has no Postgres: the first answer that parses is the draft.
			r.history = append(best.history, fmt.Sprintf("attempt %d (%s): drafted, not tested yet", attempt, resp.AnsweredBy))
			return r, nil
		}
		r.result = t.base.TryEach(ctx, r.SQL, r.TestList)
		r.history = append(best.history, fmt.Sprintf("attempt %d (%s): %s", attempt, resp.AnsweredBy, r.result))
		if !r.result.OK() {
			r.testErr = fmt.Errorf("%s", r.result.String())
		}
		if best.SQL == "" || r.result.Rate() >= best.result.Rate() {
			best = r
		} else {
			best.history = r.history
		}
		if r.result.OK() {
			return r, nil
		}
		if r.result.Setup == "" && r.result.Rate() >= reviewAt && reviewAt > 0 {
			// Near pass: a person or their agent closes the gap faster than another attempt.
			best.history = append(best.history, fmt.Sprintf("%.0f%% passed (>= review_if_pass_rate %.0f%%): to review with this attempt", r.result.Rate()*100, reviewAt*100))
			return best, nil
		}
		prompt += fmt.Sprintf("\n\nAttempt %d failed on PostgreSQL 18:\n%s\nYour SQL was:\n%s\nFix the problem and reply with the full JSON again.", attempt, r.result, r.SQL)
	}
	if best.SQL != "" {
		best.history = append(best.history, fmt.Sprintf("max_attempts (%d) reached: to review with the best attempt", maxAttempts))
	}
	return best, nil
}

// Provenance records how each part of the schema was produced.
type Provenance struct {
	Migration   string            `json:"migration"`
	GeneratedAt time.Time         `json:"generated_at"`
	RunLabel    string            `json:"run_label"`
	Context     []string          `json:"context_sources"`
	TableRules  map[string]string `json:"table_rules"`
	Problems    []string          `json:"ddl_problems,omitempty"`
	// Waiting is the table pieces not written yet because a construct they use is in review.
	Waiting []string        `json:"ddl_waiting,omitempty"`
	Objects []ObjProvenance `json:"objects"`
}

type ObjProvenance struct {
	Object     string   `json:"object"`
	Kind       string   `json:"kind"`
	Status     string   `json:"status"`
	Rules      []string `json:"rules"`
	Attempts   int      `json:"attempts"`
	TestResult string   `json:"test_result,omitempty"`
	Confidence string   `json:"confidence,omitempty"`
	ReviewID   int64    `json:"review_id,omitempty"`
}

func (t *translator) provenance(ctx context.Context, ddl DDLResult) Provenance {
	p := Provenance{Migration: t.m.ID, GeneratedAt: time.Now().UTC(), RunLabel: t.env.RunLabel, Context: t.res.Sources,
		TableRules: ddl.RulesUsed}
	for _, pr := range ddl.Problems {
		if t.blocked[pr] != "" {
			p.Waiting = append(p.Waiting, pr)
		} else {
			p.Problems = append(p.Problems, pr)
		}
	}
	rows, err := t.env.Store.DB.Query(ctx, `select object, kind, status, coalesce(rule_refs,'[]'), attempts, coalesce(test_result,''),
		coalesce(confidence,''), coalesce(review_id,0) from objects where migration_id=$1 order by seq`, t.m.ID)
	if err != nil {
		return p
	}
	defer rows.Close()
	for rows.Next() {
		var o ObjProvenance
		var refs []byte
		if rows.Scan(&o.Object, &o.Kind, &o.Status, &refs, &o.Attempts, &o.TestResult, &o.Confidence, &o.ReviewID) == nil {
			_ = json.Unmarshal(refs, &o.Rules)
			p.Objects = append(p.Objects, o)
		}
	}
	return p
}

func assemble(m *Migration, res mf.Resolved, ddl DDLResult, tables, code []string, draft bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-- PostgreSQL schema for %s, generated by DB Migrate\n-- run context org v%d", m.ID, res.OrgVersion)
	if res.FleetVersion > 0 {
		fmt.Fprintf(&b, ", fleet override v%d", res.FleetVersion)
	}
	if draft {
		b.WriteString("\n-- DRAFT: written by the translate stage and not run on Postgres yet. The test stage tests it and writes schema.pg.sql\n\n")
	} else {
		b.WriteString("; see provenance.json for the rule behind every object\n\n")
	}
	for _, s := range append(append([]string{}, tables...), code...) {
		b.WriteString(terminate(s) + "\n\n")
	}
	return b.String()
}

// terminate makes sure a statement (or block) ends with a semicolon so
// statements can be concatenated into one script.
func terminate(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasSuffix(s, ";") {
		s += ";"
	}
	return s
}

// objectSource says, in words, how a code object's SQL was produced.
var objectSource = map[string]string{
	ObjAccepted:    "drafted with its rule, tests passed",
	ObjApproved:    "approved by the migration lead",
	ObjReview:      "waiting for review",
	ObjRejected:    "rejected",
	ObjWaiting:     "waiting for an agent task",
	ObjDrafted:     "drafted, not tested yet",
	ObjNeedsPerson: "needs a person",
}

// Breakdown summarizes where every object of the translated schema came
// from, for the translate turn: table rules by scope, then each code object.
func Breakdown(p Provenance, tables int) string {
	var b strings.Builder
	scopes := map[string]int{}
	for _, v := range p.TableRules {
		scope, _, _ := strings.Cut(v, " ")
		scopes[scope]++
	}
	order := []string{"private", "fleet", "global"}
	var other []string
	for sc := range scopes {
		if !slices.Contains(order, sc) {
			other = append(other, sc)
		}
	}
	sort.Strings(other)
	var parts []string
	for _, sc := range append(order, other...) {
		if scopes[sc] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", scopes[sc], sc))
		}
	}
	fmt.Fprintf(&b, "Tables: %d, generated from %d rules", tables, len(p.TableRules))
	if len(parts) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(parts, ", "))
	}
	b.WriteString(".")
	if len(p.Problems) > 0 {
		fmt.Fprintf(&b, " %d DDL problem(s).", len(p.Problems))
	}
	if len(p.Waiting) > 0 {
		fmt.Fprintf(&b, " %d column(s) or expression(s) wait for the review of a construct they use.", len(p.Waiting))
	}
	if len(p.Objects) == 0 {
		return b.String()
	}
	counts := map[string]int{}
	for _, o := range p.Objects {
		counts[o.Status]++
	}
	var cs []string
	for _, st := range []string{ObjAccepted, ObjApproved, ObjReview, ObjRejected} {
		if counts[st] > 0 {
			cs = append(cs, fmt.Sprintf("%d %s", counts[st], objectSource[st]))
		}
	}
	fmt.Fprintf(&b, "\nCode objects: %d (%s):", len(p.Objects), strings.Join(cs, "; "))
	for _, o := range p.Objects {
		src := objectSource[o.Status]
		if src == "" {
			src = o.Status
		}
		fmt.Fprintf(&b, "\n- %s (%s): %s", o.Object, o.Kind, src)
		for _, r := range o.Rules {
			if strings.Contains(r, ":pattern=") && !strings.Contains(r, "no rule") {
				fmt.Fprintf(&b, "; follows %s", strings.TrimPrefix(r, signature.Prefix))
			}
		}
		if o.ReviewID > 0 {
			fmt.Fprintf(&b, ", review #%d", o.ReviewID)
		}
	}
	return b.String()
}

// learnedRules lists the rules learned for this migration so far (agent
// mappings it tested and auto-applied, and reviewed translations), so the
// translate turn shows what the factory added to its context.
func (t *translator) learnedRules(ctx context.Context) string {
	fp, err := t.env.Pack(ctx, t.env.FleetPack(t.m.Fleet))
	if err != nil {
		return ""
	}
	rows, err := t.env.Rules.DB.Query(ctx, `select sig, source from rules
		where pack_id=$1 and migration_id=$2 and scope='private' and source in ('auto','review') order by created_at`, fp.ID, t.m.ID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var sig, src string
		if rows.Scan(&sig, &src) != nil {
			continue
		}
		how := "agent, tested and auto-applied"
		if src == "review" {
			how = "agent, approved in review"
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", sig, how))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("Rules learned for this migration (private): %s.", strings.Join(parts, "; "))
}
