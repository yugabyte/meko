// Package stages implements the factory's per-migration stages: assess, plan, translate, test,
// apply, migrate and verify. Each stage reads context through the mf monitor, writes one Meko
// conversation turn with reasoning and plan, and stores its outputs as artifacts. Only the stages
// from test on need the target, and so Meko linked to Meko Cloud.
package stages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/llm"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/store"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

// Migration statuses.
const (
	Submitted   = "SUBMITTED"
	Assessed    = "ASSESSED"
	Planned     = "PLANNED"
	Translating = "TRANSLATING"
	NeedsReview = "NEEDS_REVIEW"
	// Translated: the schema is written and nothing is tested yet. A database waits here for Meko
	// to be linked to Meko Cloud, and for Postgres cores, before test.
	Translated = "TRANSLATED"
	Testing    = "TESTING"
	// Tested: every object passed its tests or a person's review, and the whole schema compiled.
	Tested = "TESTED"
	Failed = "FAILED"
	// Waiting: translate or test filed agent tasks and gave its slot back; it re-runs once they're
	// answered. Which of the two is the migration's last stage (StageOf).
	Waiting = "WAITING"
	// Held: a hard migration held until easy and medium ones are done and a person releases it.
	Held      = "HELD"
	Applying  = "APPLYING"
	Applied   = "APPLIED"
	Migrating = "MIGRATING"
	Migrated  = "MIGRATED"
	Verifying = "VERIFYING"
	Verified  = "VERIFIED"
	Cancelled = "CANCELLED"
)

// StageOf is the stage a migration last started, from its stage_detail ("test running", "translate
// done"): where a WAITING, NEEDS_REVIEW or FAILED migration stands.
func StageOf(detail string) string {
	stage, _, _ := strings.Cut(detail, " ")
	return stage
}

type Migration struct {
	ID       string
	Fleet    string
	Name     string
	Path     string
	Status   string
	Class    string
	HitRate  float64
	Priority int
	Conv     string
	SourceDB string // database name in the export (USE [..])
	// SourceKind and SourceConn are the live source's connection as the submission gave it (a URL or
	// an env: reference; "" for an export); SourceDBName is the database on it. TargetDB is the
	// migration's database in its target cluster.
	SourceKind   string
	SourceConn   string
	Target       mf.Target // the cluster this migration goes to
	SourceDBName string
	TargetDB     string
	Released     bool
}

// Live says the migration reads a live source (not only an export).
func (m *Migration) Live() bool { return m.SourceConn != "" }

// ID builds a migration id.
func ID(fleet, name string) string { return fleet + "/" + name }

func LoadMigration(ctx context.Context, env *mf.Env, id string) (*Migration, error) {
	m := &Migration{}
	var tgt string
	err := env.Store.DB.QueryRow(ctx, `select id, fleet, name, path, status, coalesce(class,''), coalesce(hit_rate,0),
		priority, coalesce(conversation_id,''), coalesce(source_db,''), coalesce(source_kind,''), coalesce(source_dsn,''), coalesce(target,'{}'), coalesce(source_db_name,''),
		coalesce(target_db,''), released from migrations where id=$1`, id).
		Scan(&m.ID, &m.Fleet, &m.Name, &m.Path, &m.Status, &m.Class, &m.HitRate, &m.Priority, &m.Conv, &m.SourceDB,
			&m.SourceKind, &m.SourceConn, &tgt, &m.SourceDBName, &m.TargetDB, &m.Released)
	if err != nil {
		return nil, fmt.Errorf("migration %s: %w", id, err)
	}
	_ = json.Unmarshal([]byte(tgt), &m.Target)
	return m, nil
}

func setStatus(ctx context.Context, env *mf.Env, id, status, lastErr string) error {
	_, err := env.Store.DB.Exec(ctx, `update migrations set status=$2, last_error=nullif($3,''), updated_at=now(), run_label=$4 where id=$1`,
		id, status, lastErr, env.RunLabel)
	return err
}

// SetStatus is exported for the orchestrator.
func SetStatus(ctx context.Context, env *mf.Env, id, status, lastErr string) error {
	return setStatus(ctx, env, id, status, lastErr)
}

func loadSchema(path string) (*model.Schema, error) {
	b, err := os.ReadFile(filepath.Join(path, "schema.sql"))
	if err != nil {
		return nil, err
	}
	return tsql.Parse(string(decodeText(b))), nil
}

// decodeText returns a file's text as UTF-8. SSMS saves scripts as "Unicode text" by default:
// UTF-16 little-endian with a byte-order mark. A file with a UTF-16 mark (either byte order) is
// decoded, a UTF-8 mark is dropped, and anything else is taken as UTF-8 (or ANSI) as it is.
func decodeText(b []byte) []byte {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		big := b[0] == 0xFE
		b = b[2:]
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			if big {
				u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
			} else {
				u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
			}
		}
		return []byte(string(utf16.Decode(u)))
	}
	return b
}

// loadStats reads stats.json, the rows and size of each table. It is optional: with no stats.json
// it returns nil and no error, and the plan says size and copy time were not estimated.
func loadStats(path string) (*model.Stats, error) {
	b, err := os.ReadFile(filepath.Join(path, "stats.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stats.json: %w", err)
	}
	return parseStats(decodeText(b))
}

// parseStats parses stats.json.
func parseStats(b []byte) (*model.Stats, error) {
	var s model.Stats
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// outDir is where human-readable outputs land locally.
func outDir(env *mf.Env, m *Migration) string {
	d := env.Cfg.Path("out", m.Fleet, m.Name)
	_ = os.MkdirAll(d, 0o755)
	return d
}

// stageRun opens a stage_runs row.
func stageRun(ctx context.Context, env *mf.Env, m *Migration, stage string) (int64, error) {
	var id int64
	err := env.Store.DB.QueryRow(ctx, `insert into stage_runs(migration_id, stage, run_label, status) values($1,$2,$3,'running') returning id`,
		m.ID, stage, env.RunLabel).Scan(&id)
	return id, err
}

// turnInput is the "request" side of a stage turn.
type stageTurn struct {
	Stage     string
	Input     string
	Output    string
	Reasoning string
	Plan      []string
	Meta      map[string]any
	Artifact  string
	Status    string
}

// finishStage writes the stage turn to the migration's Meko conversation,
// attaches search totals and LLM token usage, and closes the stage run.
func finishStage(ctx context.Context, env *mf.Env, m *Migration, runID int64, t stageTurn) error {
	totals, err := env.Monitor.FlushStageLog(ctx, m.ID, t.Stage)
	if err != nil {
		return err
	}
	if t.Meta == nil {
		t.Meta = map[string]any{}
	}
	t.Meta["stage"] = t.Stage
	t.Meta["migration_id"] = m.ID
	t.Meta["fleet"] = m.Fleet
	t.Meta["source_database"] = m.SourceDB
	t.Meta["run_label"] = env.RunLabel
	t.Meta["context_search"] = totals
	var in, out int
	var cost float64
	_ = env.Store.DB.QueryRow(ctx, `select coalesce(sum(input_tokens),0), coalesce(sum(output_tokens),0), coalesce(sum(cost_usd),0)
		from llm_usage where migration_id=$1 and stage=$2 and run_label=$3 and not cached`, m.ID, t.Stage, env.RunLabel).Scan(&in, &out, &cost)
	t.Meta["llm_tokens"] = map[string]any{"input": in, "output": out, "cost_usd": cost}
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return err
	}
	t.Output += fmt.Sprintf("\n\nRules from the rule table: %d. Context searches: %d (%d good, %d poor); Meko saved ~%d input tokens.",
		totals.TableHits, totals.Searches, totals.Good, totals.Poor, totals.TokensSaved)
	input := TurnHeader(m, stageTitle(t.Stage), env.RunLabel) + "\n" + t.Input
	msgID := traceTurn(ctx, env, m, fp.ID, t.Stage+" turn", meko.Turn{Input: input, Output: t.Output, Reasoning: t.Reasoning, Plan: t.Plan, Metadata: t.Meta})
	if msgID == "" {
		t.Meta["trace"] = "not stored in Meko"
	}
	if in+out > 0 {
		_ = env.Meko.TrackTokens(ctx, fp.ID, m.Conv, "mixed", "Voyager Migration Factory "+t.Stage, in, out)
	}
	summary, _ := json.Marshal(t.Meta)
	_, err = env.Store.DB.Exec(ctx, `update stage_runs set finished_at=now(), status=$2, message_id=$3, artifact_hash=$4, summary=$5 where id=$1`,
		runID, t.Status, msgID, t.Artifact, string(summary))
	return err
}

// traceTurn adds a turn to the migration's trace in Meko and returns its id, "" if Meko didn't take
// it. The trace is the record of the work, not part of it: a migration whose schema translated and
// tested doesn't fail because its record couldn't be written. A turn that isn't stored is reported
// on the migration's activity and in the log, with Meko's reason, and the work goes on; what the
// turn would have said is still in the factory (the stage's summary, the review, the outputs). Meko
// Cloud turns away a message that quotes SQL it reads as an attack, which a turn about a translated
// procedure can be.
func traceTurn(ctx context.Context, env *mf.Env, m *Migration, packID, what string, t meko.Turn) string {
	id, err := env.Meko.AddMessage(ctx, packID, m.Conv, t)
	if err == nil {
		return id
	}
	msg := fmt.Sprintf("the %s isn't in the Meko trace: %v", what, err)
	env.Store.Emit(ctx, "trace", m.ID, msg)
	if env.Warn != nil {
		env.Warn("%s: %s", m.ID, msg)
	}
	return ""
}

// RecordUsage is the llm.UsageFunc that stores token usage locally.
func RecordUsage(env *mf.Env) llm.UsageFunc {
	return func(r llm.Request, resp llm.Response) {
		_, _ = env.Store.DB.Exec(context.Background(), `insert into llm_usage(run_label, migration_id, stage, model, purpose,
			input_tokens, output_tokens, cached, cost_usd) values($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			env.RunLabel, r.MigrationID, r.Stage, r.Model, r.Purpose, resp.InputTokens, resp.OutputTokens, resp.Cached, resp.CostUSD)
	}
}

// Review kinds.
const (
	ReviewCreateDDL = "create_ddl"
	ReviewImplement = "implement_test_prompt"
	ReviewEscalate  = "escalate"
	ReviewDDL       = "ddl_problem"
)

// Review is a prompt to the migration lead.
type Review struct {
	ID          int64          `json:"id"`
	MigrationID string         `json:"migration_id"`
	Object      string         `json:"object"`
	Signature   string         `json:"signature"`
	Kind        string         `json:"kind"`
	Status      string         `json:"status"`
	Proposal    map[string]any `json:"proposal"`
	CreatedAt   time.Time      `json:"created_at"`
	// ObjectKind is the reviewed object's type (procedure, function, view, trigger; "" for a
	// construct or a schema problem) and Confidence how sure its translation's author was
	// (high, medium, low; "" when nobody said).
	ObjectKind string `json:"object_kind,omitempty"`
	Confidence string `json:"confidence,omitempty"`
}

// openReview creates a review item and posts the prompt to the migration's
// conversation in the fleet datapack.
func openReview(ctx context.Context, env *mf.Env, m *Migration, object, sig, kind string, proposal map[string]any) (int64, error) {
	b, _ := json.Marshal(proposal)
	var id int64
	if err := env.Store.DB.QueryRow(ctx, `insert into reviews(migration_id, object, signature, kind, proposal, run_label)
		values($1,$2,$3,$4,$5,$6) returning id`, m.ID, object, sig, kind, string(b), env.RunLabel).Scan(&id); err != nil {
		return 0, err
	}
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return id, err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Review #%d for the migration lead: %s (%s)\n", id, object, kind)
	if sig != "" {
		fmt.Fprintf(&out, "Signature: %s (no validated rule yet)\n", sig)
	}
	if v, ok := proposal["test_result"]; ok {
		fmt.Fprintf(&out, "Test result on scratch Postgres: %v\n", v)
	}
	if v, ok := proposal["confidence"]; ok {
		fmt.Fprintf(&out, "Agent confidence: %v\n", v)
	}
	if v, ok := proposal["notes"]; ok {
		fmt.Fprintf(&out, "Notes: %v\n", v)
	}
	if v, ok := proposal["sql"]; ok {
		fmt.Fprintf(&out, "\nProposed PostgreSQL:\n%v\n", v)
	}
	out.WriteString("\nDecide in the factory's review inbox, or with: meko voyager review accept|edit|reject " + fmt.Sprint(id))
	msgID := traceTurn(ctx, env, m, fp.ID, fmt.Sprintf("review prompt #%d", id), meko.Turn{
		Input:  TurnHeader(m, fmt.Sprintf("Review prompt #%d", id), env.RunLabel) + "\nThe factory asks the migration lead to review " + object + ".",
		Output: out.String(),
		Metadata: map[string]any{"kind": "review_prompt", "review_id": id, "review_kind": kind, "signature": sig,
			"migration_id": m.ID, "fleet": m.Fleet, "source_database": m.SourceDB, "object": object},
	})
	if msgID != "" {
		_, _ = env.Store.DB.Exec(ctx, "update reviews set message_id=$2 where id=$1", id, msgID)
	}
	env.Store.Emit(ctx, "review", m.ID, fmt.Sprintf("review #%d opened: %s (%s)", id, object, kind))
	return id, nil
}

// latestReview returns the most recent review for an object, if any.
func latestReview(ctx context.Context, env *mf.Env, migID, object string) (*Review, error) {
	r := &Review{}
	var prop []byte
	err := env.Store.DB.QueryRow(ctx, `select id, migration_id, object, coalesce(signature,''), kind, status, proposal, created_at
		from reviews where migration_id=$1 and object=$2 order by id desc limit 1`, migID, object).
		Scan(&r.ID, &r.MigrationID, &r.Object, &r.Signature, &r.Kind, &r.Status, &prop, &r.CreatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return nil, nil
		}
		return nil, err
	}
	_ = json.Unmarshal(prop, &r.Proposal)
	return r, nil
}

// complete asks for a model through an agent task, labelled with the migration and stage. It
// returns llm.ErrPending until the task is answered.
func complete(ctx context.Context, env *mf.Env, m *Migration, stage string, r llm.Request) (llm.Response, error) {
	r.MigrationID, r.Stage = m.ID, stage
	if ks, ok := ctx.Value(askedKey{}).(*askedKeys); ok {
		ks.add(llm.Key(r))
	}
	return env.LLM.Complete(ctx, r)
}

// askedKeys records the agent-task cache keys a stage run asked for, so tasks it no longer asks for
// (their prompt changed: new rules, a new policy) can be cancelled instead of waited on forever.
type askedKeys struct {
	mu   sync.Mutex
	keys []string
}

type askedKey struct{}

func (k *askedKeys) add(key string) {
	k.mu.Lock()
	k.keys = append(k.keys, key)
	k.mu.Unlock()
}

func (k *askedKeys) list() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.keys...)
}

// withAsked returns a context that records asked keys, and the recorder.
func withAsked(ctx context.Context) (context.Context, *askedKeys) {
	ks := &askedKeys{}
	return context.WithValue(ctx, askedKey{}, ks), ks
}

// cancelStale cancels a migration's unanswered tasks this run did not ask for again.
func cancelStale(ctx context.Context, env *mf.Env, migrationID string, asked []string) {
	args := []any{migrationID}
	in, args := store.In(args, asked)
	cond := "cache_key not in " + in
	if len(asked) == 0 {
		cond = "1=1"
	}
	res, err := env.Store.DB.Exec(ctx, "update agent_tasks set status='cancelled', error='superseded: the stage no longer asks this' where migration_id=$1 and status in ('open','claimed') and "+cond, args...)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			env.Store.Emit(ctx, "task", migrationID, fmt.Sprintf("%d stale agent task(s) cancelled: the stage no longer asks them", n))
		}
	}
}

func mustJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return b
}
