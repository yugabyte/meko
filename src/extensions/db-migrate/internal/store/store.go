// Package store owns the factory's own state: one SQLite database in the extension's home holding the
// queue, stage state, objects, review items, agent tasks, the context_search log (dynamic context) and
// the rule index. Translation rules themselves live in Meko; the rule index (rules table) is the
// exact-signature lookup over them, written at the same time as the Meko memory and artifact.
//
// Adapted from an earlier prototype's store (Postgres): same tables, SQLite dialect.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// DB wraps database/sql with the ctx-first Exec/Query/QueryRow shape the stages were written
// against (pgx). It rewrites the few Postgres spellings the shared SQL still uses.
type DB struct{ *sql.DB }

const nowSQL = "strftime('%Y-%m-%d %H:%M:%f','now')"

func rewrite(q string) string { return strings.ReplaceAll(q, "now()", nowSQL) }

func (d *DB) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, rewrite(q), args...)
}

func (d *DB) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return d.DB.QueryContext(ctx, rewrite(q), args...)
}

func (d *DB) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return d.DB.QueryRowContext(ctx, rewrite(q), args...)
}

// NoRows reports a QueryRow that found nothing.
func NoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

type Store struct {
	DB   *DB
	Path string
}

// Open opens (creating) the factory database at path and applies the schema.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := ownerOnly(path); err != nil {
		return nil, err
	}
	// _txlock=immediate: a transaction (Reset's) takes the write lock when it begins, so it waits
	// out busy_timeout there instead of failing at its first write.
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(on)&_time_format=sqlite&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply factory schema: %w", err)
	}
	// Columns added after a database was created (SQLite has no ADD COLUMN IF NOT EXISTS).
	for _, c := range []string{"migrations add column source_kind text", "migrations add column source_dsn text", "migrations add column target text", "migrations add column waiting_for text",
		"packs add column project text not null default ''", "gaps add column project text not null default ''"} {
		if _, err := db.Exec("alter table " + c); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("migrate factory schema: %w", err)
		}
	}
	return &Store{DB: &DB{db}, Path: path}, nil
}

// ownerOnly makes the database owner-only before SQLite opens it, as Kode does for its own: it holds
// source logins. SQLite gives the -wal and -shm files the database's mode; ones made before this
// are fixed too. A file this user can't chmod (another owner's) is a warning, not a failure.
func ownerOnly(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("factory database not made owner-only", "file", p, "error", err)
		}
	}
	return nil
}

func (s *Store) Close() { s.DB.Close() }

// Rules returns the rule index, which lives in the same database.
func (s *Store) Rules() *RuleDB { return &RuleDB{DB: s.DB} }

// Reset drops all queue state and the rule index (used by `db-migrate reset`, after the datapacks
// they point into are deleted). keepPacks keeps the datapack ids.
func (s *Store) Reset(ctx context.Context, keepPacks bool) error {
	tables := []string{"runs", "migrations", "stage_runs", "objects", "reviews", "search_log", "gaps", "llm_usage", "agent_tasks", "events", "rules"}
	if !keepPacks {
		tables = append(tables, "packs", "projects", "fleets", "connections")
	}
	// One transaction: a failure part way leaves the database as it was, not half reset.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range append(tables, "sqlite_sequence") {
		if _, err := tx.ExecContext(ctx, "delete from "+t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Timestamps are text in ISO form (sortable, and parsed by the driver into time.Time).
const ts = "timestamp not null default (strftime('%Y-%m-%d %H:%M:%f','now'))"

var schema = strings.ReplaceAll(`
create table if not exists packs(
  name text primary key, id text not null, conversation_id text not null);

-- A project is one migration effort: its policy, its fleets and what the factory learns from them.
-- In Meko it is a project of the same name whose folders (policy, fleets, context-gaps) hold its datapacks.
create table if not exists projects(
  name text primary key, dialect text not null default 'sqlserver',
  meko_project_id text not null default '', folders text not null default '{}',
  created_at TS, created_by text not null default '');

-- A fleet is a group of source databases in one project. Its name is unique in the factory, so a
-- migration's id stays fleet/name.
create table if not exists fleets(
  name text primary key, project text not null, created_at TS);

-- Source connections a project has submitted from. The URL holds the read-only login: it stays in
-- this database, like a migration's own source_dsn, and never goes to Meko.
create table if not exists connections(
  project text not null, name text not null, kind text not null, url text not null, created_at TS,
  primary key(project, name));

create table if not exists runs(
  label text primary key, started_at TS, kind text not null default 'run');

create table if not exists migrations(
  id text primary key, fleet text not null, name text not null, path text not null,
  status text not null, class text, hit_rate real, priority int not null default 0,
  pods int not null default 1, submitted_at TS, updated_at TS, started_at timestamp,
  conversation_id text, last_error text, run_label text,
  assessment text, plan text, source_db text,
  source_kind text, source_dsn text, target text, source_db_name text, target_db text, released int not null default 0,
  stage_detail text, verify text, waiting_for text);

create table if not exists stage_runs(
  id integer primary key autoincrement, migration_id text not null, stage text not null, run_label text,
  started_at TS, finished_at timestamp, status text,
  message_id text, artifact_hash text, summary text);

create table if not exists objects(
  migration_id text not null, object text not null, kind text not null, status text not null,
  pg_sql text, tests text, test_result text, rule_refs text, notes text, confidence text,
  attempts int not null default 0, signatures text, review_id integer, seq int not null default 0,
  primary key(migration_id, object));

create table if not exists reviews(
  id integer primary key autoincrement, migration_id text not null, object text not null, signature text,
  kind text not null, status text not null default 'open', proposal text,
  created_at TS, decided_at timestamp, decision_note text,
  message_id text, rule_memory_id text, run_label text, decided_by text);

create table if not exists search_log(
  id integer primary key autoincrement, at TS, run_label text,
  migration_id text, fleet text, stage text, purpose text, pack text, lookup_key text, query text,
  match text, exact boolean, mem_hits int, kb_hits int, conv_hits int,
  top_mem_score real, top_mem_raw real,
  top_kb_rerank real, top_kb_distance real, top_conv_rerank real,
  tokens_total int, tokens_saved int, tokens_sent int, outcome text, gap_key text, via text);

create table if not exists gaps(
  key text primary key, pack text not null, purpose text not null, lookup_key text not null,
  status text not null, count int not null default 0, migrations text not null default '[]',
  stages text not null default '[]', first_seen TS, last_seen TS, best_match text, best_score real,
  suggestion text, suggested_pack text, impact text not null default '{}',
  memory_id text, art text, resolved_by text, dismissed_reason text, first_run text, resolved_run text);

create table if not exists llm_usage(
  id integer primary key autoincrement, at TS, run_label text,
  migration_id text, stage text, model text, purpose text, input_tokens int, output_tokens int,
  cached boolean, cost_usd real, answered_by text);

-- Agent tasks: a self-contained model request a worker files on a miss; any answerer may take it.
create table if not exists agent_tasks(
  id integer primary key autoincrement, kind text not null, cache_key text not null,
  migration_id text, stage text, object text, signature text, purpose text,
  model text not null, system text not null, prompt text not null, response_schema text,
  status text not null default 'open', lease_owner text, lease_until timestamp,
  answer text, answered_by text, answered_identity text, input_tokens int, output_tokens int, cost_usd real,
  error text, attempts int not null default 0, created_at TS, answered_at timestamp, consumed_at timestamp);
create index if not exists agent_tasks_key on agent_tasks(cache_key);
create index if not exists agent_tasks_status on agent_tasks(status);

-- Events feed the UI's live updates (SSE) and the activity list.
create table if not exists events(
  id integer primary key autoincrement, at TS, kind text not null, migration_id text, message text);

create table if not exists rules(
  memory_id text primary key, pack_id text not null, pack text not null, sig text not null,
  v int not null, scope text not null, fleet text not null default '', migration_id text not null default '',
  art text not null, payload text not null, summary text, source text,
  created_at TS, superseded_by text);
create index if not exists rules_by_sig on rules(pack_id, sig);

create table if not exists settings(key text primary key, value text not null);
`, "TS", ts)
