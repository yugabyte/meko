// Package tasks keeps agent tasks: the self-contained model requests workers file when they need a
// model. A task is answered by whoever claims it first — the headless answerer running the user's
// `claude -p`, a provider key, or a client of the factory's tasks API — and the worker runs the same
// tests on the answer whoever wrote it. Lifecycle:
// open → claimed → answered → consumed; a claim whose lease runs out goes back to open; cancelled
// when the migration is cancelled or reset. An answerer that gives a task back unanswered (Release)
// counts an attempt, and the task waits before it can be claimed again, 10 s doubling up to 5 min;
// after MaxAttempts it is failed, with the last error, and the stage that asked for it fails too.
package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/store"
)

const (
	Open      = "open"
	Claimed   = "claimed"
	Answered  = "answered"
	Consumed  = "consumed"
	Cancelled = "cancelled"
	Failed    = "failed"
)

// MaxAttempts is how many times answerers may give a task back unanswered before it fails.
const MaxAttempts = 8

// The wait before a released task can be claimed again: backoffBase × 2^(attempts so far), at
// most backoffMax.
const (
	backoffBase = 10 * time.Second
	backoffMax  = 5 * time.Minute
)

type Task struct {
	ID               int64      `json:"id"`
	Kind             string     `json:"kind"`
	CacheKey         string     `json:"cache_key"`
	MigrationID      string     `json:"migration_id"`
	Stage            string     `json:"stage"`
	Object           string     `json:"object"`
	Signature        string     `json:"signature"`
	Purpose          string     `json:"purpose"`
	Model            string     `json:"model"`
	System           string     `json:"system"`
	Prompt           string     `json:"prompt"`
	ResponseSchema   string     `json:"response_schema"`
	Status           string     `json:"status"`
	LeaseOwner       string     `json:"lease_owner,omitempty"`
	LeaseUntil       *time.Time `json:"lease_until,omitempty"`
	Answer           string     `json:"answer,omitempty"`
	AnsweredBy       string     `json:"answered_by,omitempty"`
	AnsweredIdentity string     `json:"answered_identity,omitempty"`
	InputTokens      int        `json:"input_tokens,omitempty"`
	OutputTokens     int        `json:"output_tokens,omitempty"`
	CostUSD          float64    `json:"cost_usd,omitempty"`
	Error            string     `json:"error,omitempty"`
	Attempts         int        `json:"attempts,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	AnsweredAt       *time.Time `json:"answered_at,omitempty"`
}

type Store struct {
	St *store.Store
	// Lease is how long a claim holds a task before it goes back to open.
	Lease time.Duration
}

const cols = `id, kind, cache_key, coalesce(migration_id,''), coalesce(stage,''), coalesce(object,''), coalesce(signature,''),
	coalesce(purpose,''), model, system, prompt, coalesce(response_schema,''), status, coalesce(lease_owner,''), lease_until,
	coalesce(answer,''), coalesce(answered_by,''), coalesce(answered_identity,''), coalesce(input_tokens,0), coalesce(output_tokens,0),
	coalesce(cost_usd,0), coalesce(error,''), attempts, created_at, answered_at`

func scan(row interface{ Scan(...any) error }) (*Task, error) {
	t := &Task{}
	var lease, answered sql.NullTime
	if err := row.Scan(&t.ID, &t.Kind, &t.CacheKey, &t.MigrationID, &t.Stage, &t.Object, &t.Signature, &t.Purpose, &t.Model,
		&t.System, &t.Prompt, &t.ResponseSchema, &t.Status, &t.LeaseOwner, &lease, &t.Answer, &t.AnsweredBy, &t.AnsweredIdentity,
		&t.InputTokens, &t.OutputTokens, &t.CostUSD, &t.Error, &t.Attempts, &t.CreatedAt, &answered); err != nil {
		return nil, err
	}
	if lease.Valid {
		t.LeaseUntil = &lease.Time
	}
	if answered.Valid {
		t.AnsweredAt = &answered.Time
	}
	return t, nil
}

// Resolve implements llm.Backend: the answer of the newest task with this cache key, or ErrPending
// after filing a task when none is open. A failed task is the stage's error the first time it
// asks; asked again (the migration retried), it files a new task.
func (s *Store) Resolve(ctx context.Context, r llm.Request, key string) (llm.Response, error) {
	t, err := scan(s.St.DB.QueryRow(ctx, "select "+cols+" from agent_tasks where cache_key=$1 and status<>'cancelled' order by id desc limit 1", key))
	switch {
	case err == nil && (t.Status == Answered || t.Status == Consumed):
		if t.Status == Answered {
			_, _ = s.St.DB.Exec(ctx, "update agent_tasks set status='consumed', consumed_at=now() where id=$1", t.ID)
		}
		return llm.Response{Text: t.Answer, Model: t.Model, InputTokens: t.InputTokens, OutputTokens: t.OutputTokens,
			CostUSD: t.CostUSD, AnsweredBy: t.AnsweredBy, Cached: t.Status == Consumed}, nil
	case err == nil && t.Status == Failed:
		res, err := s.St.DB.Exec(ctx, "update agent_tasks set consumed_at=now() where id=$1 and consumed_at is null", t.ID)
		if err != nil {
			return llm.Response{}, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return llm.Response{}, fmt.Errorf("agent task #%d failed after %d attempts: %s", t.ID, t.Attempts, t.Error)
		}
	case err == nil:
		return llm.Response{}, llm.ErrPending // open or claimed
	case !store.NoRows(err):
		return llm.Response{}, err
	}
	if _, err := s.File(ctx, r, key); err != nil {
		return llm.Response{}, err
	}
	return llm.Response{}, llm.ErrPending
}

// File records a new open task, unless one with this key is already open, claimed or answered
// (two stages asking at once file one task): then it returns 0.
func (s *Store) File(ctx context.Context, r llm.Request, key string) (int64, error) {
	kind := r.Kind
	if kind == "" {
		kind = llm.KindDraftImpl
	}
	var id int64
	err := s.St.DB.QueryRow(ctx, `insert into agent_tasks(kind, cache_key, migration_id, stage, object, signature, purpose, model, system,
		prompt, response_schema) select $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11
		where not exists (select 1 from agent_tasks where cache_key=$2 and status in ('open','claimed','answered')) returning id`,
		kind, key, r.MigrationID, r.Stage, r.Object, r.Signature, r.Purpose, r.Model, r.System, r.Prompt, r.Schema).Scan(&id)
	if store.NoRows(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	s.St.Emit(ctx, "task", r.MigrationID, fmt.Sprintf("agent task #%d filed: %s (%s)", id, r.Purpose, kind))
	return id, nil
}

// Get returns one task.
func (s *Store) Get(ctx context.Context, id int64) (*Task, error) {
	t, err := scan(s.St.DB.QueryRow(ctx, "select "+cols+" from agent_tasks where id=$1", id))
	if store.NoRows(err) {
		return nil, fmt.Errorf("agent task #%d not found", id)
	}
	return t, err
}

// List returns tasks by status ("" for all, "active" for open and claimed), newest first.
func (s *Store) List(ctx context.Context, status, migrationID string, limit int) ([]*Task, error) {
	return s.ListIn(ctx, "", status, migrationID, limit)
}

// ListIn is List for the tasks of one project's migrations ("" for every project's).
func (s *Store) ListIn(ctx context.Context, project, status, migrationID string, limit int) ([]*Task, error) {
	if limit <= 0 {
		limit = 200
	}
	where := "($1='' or status=$1)"
	if status == "active" {
		where, status = "status in ('open','claimed') and $1=$1", "active"
	}
	rows, err := s.St.DB.Query(ctx, "select "+cols+" from agent_tasks where "+where+" and ($2='' or migration_id=$2) and "+inProject("$4")+" order by id desc limit $3",
		status, migrationID, limit, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Task{}
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Next claims the oldest open task (one of kinds, when given) older than minAge and not waiting
// out a backoff, for owner.
func (s *Store) Next(ctx context.Context, owner string, kinds []string, minAge time.Duration) (*Task, error) {
	return s.NextIn(ctx, "", owner, kinds, minAge)
}

// inProject is the condition that a task belongs to one of a project's migrations (a migration's
// id starts with its fleet's name), bound to placeholder; "" matches every task.
func inProject(placeholder string) string {
	return "(" + placeholder + "='' or substr(migration_id, 1, instr(migration_id, '/')-1) in (select name from fleets where project=" + placeholder + "))"
}

// NextIn is Next among the tasks of one project's migrations ("" for every project's).
func (s *Store) NextIn(ctx context.Context, project, owner string, kinds []string, minAge time.Duration) (*Task, error) {
	s.Expire(ctx)
	args := []any{owner, fmt.Sprintf("+%d seconds", int(s.lease().Seconds())), fmt.Sprintf("-%d seconds", int(minAge.Seconds())), project}
	kindCond := ""
	if len(kinds) > 0 {
		var in string
		in, args = store.In(args, kinds)
		kindCond = " and kind in " + in
	}
	// One statement, so two answerers can't claim the same task.
	t, err := scan(s.St.DB.QueryRow(ctx, `update agent_tasks set status='claimed', lease_owner=$1,
		lease_until=strftime('%Y-%m-%d %H:%M:%f','now',$2)
		where id = (select id from agent_tasks where status='open' and created_at <= strftime('%Y-%m-%d %H:%M:%f','now',$3)
			and (lease_until is null or lease_until <= now()) and `+inProject("$4")+kindCond+`
		order by id limit 1) returning `+cols, args...))
	if store.NoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.St.Emit(ctx, "task", t.MigrationID, fmt.Sprintf("agent task #%d claimed by %s", t.ID, owner))
	return t, nil
}

func (s *Store) lease() time.Duration {
	if s.Lease <= 0 {
		return 15 * time.Minute
	}
	return s.Lease
}

// Expire puts claims whose lease ran out back to open.
func (s *Store) Expire(ctx context.Context) {
	_, _ = s.St.DB.Exec(ctx, `update agent_tasks set status='open', lease_owner=null, lease_until=null
		where status='claimed' and lease_until < now()`)
}

// ReleaseOwned puts the claims of these owners back to open at once, without waiting for their
// lease: the server's own answerers (headless@<host>, provider@<host>) at its start, whose claims
// a server stopped mid-answer (a restart, an update) left behind. Only one server runs per home.
func (s *Store) ReleaseOwned(ctx context.Context, owners ...string) error {
	for _, o := range owners {
		if _, err := s.St.DB.Exec(ctx, `update agent_tasks set status='open', lease_owner=null, lease_until=null
			where status='claimed' and lease_owner=$1`, o); err != nil {
			return err
		}
	}
	return nil
}

// Answer records an answer. A task can be answered while open (an answerer that read it first) or
// claimed by the same owner. Draft answers must be a JSON object, so a bad reply is
// refused here and the answerer can try again, instead of reaching a worker.
type Answer struct {
	Text         string
	By           string // session, headless, provider
	Identity     string // who: the person or agent the answer came from
	Owner        string // the claim owner, when claimed
	InputTokens  int
	OutputTokens int
	CostUSD      float64
}

func (s *Store) Answer(ctx context.Context, id int64, a Answer) error {
	t, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	switch t.Status {
	case Open:
	case Claimed:
		if a.Owner != "" && t.LeaseOwner != "" && a.Owner != t.LeaseOwner {
			return fmt.Errorf("agent task #%d is claimed by %s", id, t.LeaseOwner)
		}
	default:
		return fmt.Errorf("agent task #%d is %s, not open", id, t.Status)
	}
	if strings.HasPrefix(t.Kind, "draft_") {
		var v map[string]any
		if err := llm.JSON(a.Text, &v); err != nil {
			return fmt.Errorf("answer for task #%d must be the JSON object described in response_schema: %w", id, err)
		}
		b, _ := json.Marshal(v)
		a.Text = string(b)
	}
	// The same checks again in the update: the task may have been cancelled, or claimed by another
	// owner, since it was read.
	res, err := s.St.DB.Exec(ctx, `update agent_tasks set status='answered', answer=$2, answered_by=$3, answered_identity=$4,
		input_tokens=$5, output_tokens=$6, cost_usd=$7, answered_at=now(), lease_owner=null, lease_until=null
		where id=$1 and (status='open' or (status='claimed' and ($8='' or coalesce(lease_owner,'')='' or lease_owner=$8)))`,
		id, a.Text, a.By, a.Identity, a.InputTokens, a.OutputTokens, a.CostUSD, a.Owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("agent task #%d is no longer open: it was cancelled or claimed by another answerer", id)
	}
	s.St.Emit(ctx, "task", t.MigrationID, fmt.Sprintf("agent task #%d answered by %s (%s)", id, a.Identity, a.By))
	return nil
}

// Release hands a claimed task back unanswered: an attempt. It is open again once its backoff has
// passed (lease_until holds when), or failed after MaxAttempts.
func (s *Store) Release(ctx context.Context, id int64, owner, reason string) error {
	var status, migration, lastErr string
	var attempts int
	err := s.St.DB.QueryRow(ctx, `update agent_tasks set attempts=attempts+1, lease_owner=null, error=coalesce(nullif($3,''), error),
		status=case when attempts+1 >= $4 then 'failed' else 'open' end,
		lease_until=case when attempts+1 >= $4 then null
			else strftime('%Y-%m-%d %H:%M:%f','now','+'||min($5*(1<<min(attempts,20)), $6)||' seconds') end
		where id=$1 and status='claimed' and ($2='' or lease_owner=$2)
		returning status, attempts, coalesce(migration_id,''), coalesce(error,'')`,
		id, owner, reason, MaxAttempts, int(backoffBase.Seconds()), int(backoffMax.Seconds())).Scan(&status, &attempts, &migration, &lastErr)
	if store.NoRows(err) {
		return fmt.Errorf("agent task #%d is not claimed by %s", id, owner)
	}
	if err != nil {
		return err
	}
	if status == Failed {
		s.St.Emit(ctx, "task", migration, fmt.Sprintf("agent task #%d failed after %d attempts: %s", id, attempts, lastErr))
	}
	return nil
}

// Pending counts a migration's open and claimed tasks.
func (s *Store) Pending(ctx context.Context, migrationID string) int {
	var n int
	_ = s.St.DB.QueryRow(ctx, "select count(*) from agent_tasks where migration_id=$1 and status in ('open','claimed')", migrationID).Scan(&n)
	return n
}

// CancelFor cancels a migration's unanswered tasks.
func (s *Store) CancelFor(ctx context.Context, migrationID string) {
	_, _ = s.St.DB.Exec(ctx, "update agent_tasks set status='cancelled' where migration_id=$1 and status in ('open','claimed')", migrationID)
}

// AnsweredToday counts tasks an answerer kind answered since midnight UTC (the headless daily cap).
func (s *Store) AnsweredToday(ctx context.Context, by string) int {
	var n int
	_ = s.St.DB.QueryRow(ctx, "select count(*) from agent_tasks where answered_by=$1 and answered_at >= date('now')", by).Scan(&n)
	return n
}
