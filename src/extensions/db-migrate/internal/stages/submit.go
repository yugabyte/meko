package stages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/samples"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tsql"
)

// Submission describes an exported database for its migration conversation,
// so the Meko trail says what is being migrated without opening the files.
type Submission struct {
	SourceDB  string  `json:"source_database"`
	Tables    int     `json:"tables"`
	Views     int     `json:"views"`
	Procs     int     `json:"procedures"`
	Functions int     `json:"functions"`
	Triggers  int     `json:"triggers"`
	Indexes   int     `json:"indexes"`
	Rows      int64   `json:"total_rows"`
	MB        float64 `json:"total_mb"`
	HasStats  bool    `json:"has_stats"`
}

// Describe summarizes a parsed export and its optional catalog statistics.
// The source database name comes from the export's USE statement, falling
// back to the directory name.
func Describe(s *model.Schema, st *model.Stats, dirName string) Submission {
	d := Submission{SourceDB: s.Database, Tables: len(s.Tables), Indexes: len(s.Indexes)}
	if d.SourceDB == "" {
		d.SourceDB = dirName
	}
	for _, o := range s.Code {
		switch o.Kind {
		case model.View:
			d.Views++
		case model.Procedure:
			d.Procs++
		case model.Function:
			d.Functions++
		case model.Trigger:
			d.Triggers++
		}
	}
	if st != nil {
		d.HasStats = true
		var kb int64
		for _, t := range st.Tables {
			d.Rows += t.Rows
			kb += t.DataKB + t.IndexKB
		}
		d.MB = float64(kb) / 1024
	}
	return d
}

// Objects renders the object counts, e.g. "3 tables, 1 view, 2 procedures".
func (d Submission) Objects() string {
	var parts []string
	add := func(n int, one, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(d.Tables, "table", "tables")
	add(d.Indexes, "index", "indexes")
	add(d.Views, "view", "views")
	add(d.Procs, "procedure", "procedures")
	add(d.Functions, "function", "functions")
	add(d.Triggers, "trigger", "triggers")
	if len(parts) == 0 {
		return "no objects"
	}
	return strings.Join(parts, ", ")
}

// ConversationTitle names a migration's conversation in the fleet datapack.
func ConversationTitle(sourceDB, id string) string {
	return fmt.Sprintf("Migrate %s (SQL Server) → PostgreSQL · %s", sourceDB, id)
}

// turnTag starts every turn in a migration's conversation, e.g.
// "[retail/bookstore · Bookstore]".
func turnTag(m *Migration) string {
	src := m.SourceDB
	if src == "" {
		src = m.Name
	}
	return fmt.Sprintf("[%s · %s]", m.ID, src)
}

// TurnHeader is the first line of a turn's input: tag, step, and the run or
// person it belongs to.
func TurnHeader(m *Migration, step, run string) string {
	h := turnTag(m) + " " + step
	if run != "" {
		h += " · run " + run
	}
	return h
}

// stageTitle capitalizes a stage name for turn headers.
func stageTitle(stage string) string {
	if stage == "" {
		return ""
	}
	return strings.ToUpper(stage[:1]) + stage[1:]
}

// SubmitReq queues one database: from a live source (Connection to the server — a URL, or an env:
// reference resolved on the factory server — and Database on it; assess extracts the schema over
// that read-only login), from a folder of SQL schema files (Dir with schema.sql, and stats.json if
// there is one), or from a sample that ships with the factory (Sample). Schema files carry no rows:
// such a database is assessed, planned, translated, tested and applied, and finishes there.
type SubmitReq struct {
	// Project is the project the fleet is in. A fleet that exists already says it; a new fleet
	// needs it, unless the factory has one project only.
	Project string `json:"project,omitempty"`
	Fleet   string `json:"fleet"`
	Name    string `json:"name"`
	Dir     string `json:"dir,omitempty"`
	// Sample names a sample database that ships with the factory (samples.Default): its folder on
	// the factory server stands in for Dir.
	Sample     string `json:"sample,omitempty"`
	Kind       string `json:"kind,omitempty"`       // sqlserver (the default)
	Connection string `json:"connection,omitempty"` // sqlserver://user:pass@host:port, env:NAME, or saved:NAME (one the project has)
	// ConnectionName names the connection the project keeps for a URL (default: its host).
	ConnectionName string `json:"connection_name,omitempty"`
	Database       string `json:"database,omitempty"`
	Priority       int    `json:"priority,omitempty"`
}

// Submit queues a source database for migration in a fleet of a project, creating the fleet (and
// its datapack) on first use. It
// opens the migration's conversation (its trace) and records what was submitted as its first turn.
func Submit(ctx context.Context, env *mf.Env, r SubmitReq) (*Migration, error) {
	if err := checkSource(r); err != nil {
		return nil, err
	}
	// The target isn't the user's to give: every migration goes to the factory's provider (Meko
	// Cloud's Postgres). Nothing before the test stage needs it, so a database is queued, assessed,
	// planned and translated whether or not Meko is linked to Meko Cloud yet.
	project, err := submitProject(ctx, env, r)
	if err != nil {
		return nil, err
	}
	ctx = mf.WithProject(ctx, project)
	tgt := mf.Target{Kind: env.Target.Kind()}
	var schema *model.Schema
	var stats *model.Stats
	var path, origin string
	switch {
	case r.Connection != "":
		if r.Kind == "" {
			r.Kind = "sqlserver"
		}
		if r.Connection, err = env.UseConnection(ctx, project, r.Kind, r.Connection, r.ConnectionName); err != nil {
			return nil, fmt.Errorf("submit %s: %w", r.Database, err)
		}
		if r.Name == "" {
			r.Name = strings.ToLower(r.Database)
		}
		if err := checkMigrationName(r.Name); err != nil {
			return nil, err
		}
		path = env.Cfg.Path("sources", r.Fleet, r.Name)
		origin = fmt.Sprintf("live database %s on %s (read-only login)", r.Database, mf.DescribeConnection(r.Kind, r.Connection))
	default:
		fl, err := readFiles(env, r)
		if err != nil {
			return nil, err
		}
		schema, stats = fl.schema, fl.stats
		if r.Name == "" {
			r.Name = fl.name
		}
		if err := checkMigrationName(r.Name); err != nil {
			return nil, err
		}
		// The files are copied into the factory's home, where live extraction writes its own, so
		// every later stage reads one place, and a folder moved or edited after submit (or a sample
		// rewritten by an upgrade) can't break them.
		path = env.Cfg.Path("sources", r.Fleet, r.Name)
		if err := fl.copyTo(path); err != nil {
			return nil, fmt.Errorf("submit %s: %w", fl.shown, err)
		}
		if r.Sample != "" {
			origin = "the sample database " + r.Sample + ", read from schema files (schema only: finishes at apply)"
		} else {
			origin = "schema files " + filepath.Base(fl.dir) + "/schema.sql (schema only: finishes at apply)"
		}
	}
	fp, created, err := env.EnsureFleet(ctx, project, r.Fleet)
	if err != nil {
		return nil, err
	}
	if created {
		env.LogOp(ctx, fp.Name, fmt.Sprintf("Created the fleet datapack for fleet %s of project %s.", r.Fleet, project), map[string]any{"fleet": r.Fleet, "project": project})
	}
	m := &Migration{ID: ID(r.Fleet, r.Name), Fleet: r.Fleet, Name: r.Name, Path: path, Status: Submitted, Priority: r.Priority,
		SourceKind: r.Kind, SourceConn: r.Connection, Target: tgt, SourceDBName: r.Database}
	var d Submission
	if schema != nil {
		d = Describe(schema, stats, r.Name)
	} else {
		d = Submission{SourceDB: r.Database}
	}
	m.SourceDB = d.SourceDB
	by := mf.Actor(ctx)
	// A database submitted again keeps the cluster it is in: its fleet's, or its own from before
	// clusters were per fleet. Only its database is made again (target_db is cleared below). With
	// the cluster forgotten here it would stay in Meko Cloud holding cores that nothing in the
	// factory could name, wait for or delete.
	var prev string
	if env.Store.DB.QueryRow(ctx, "select coalesce(target,'') from migrations where id=$1", m.ID).Scan(&prev) == nil {
		var old mf.Target
		if json.Unmarshal([]byte(prev), &old) == nil && old.Provisioned() {
			tgt, m.Target = old, old
		}
	}
	meta := map[string]any{"migration_id": m.ID, "project": project, "fleet": r.Fleet, "source_engine": "sqlserver", "target_engine": "postgresql (Meko Cloud)", "target": tgt.Describe(),
		"source_database": d.SourceDB, "origin": origin, "submitted_by": by}
	if schema != nil {
		meta["objects"] = d
	}
	m.Conv, err = env.Meko.ConversationCreate(ctx, fp.ID, ConversationTitle(d.SourceDB, m.ID), "", meta)
	if err != nil {
		return nil, err
	}
	if _, err := env.Store.DB.Exec(ctx, `insert into migrations(id, fleet, name, path, status, priority, conversation_id, source_db,
		source_kind, source_dsn, target, source_db_name, released)
		values($1,$2,$3,$4,$5,$6,$7,$8,nullif($9,''),nullif($10,''),$11,nullif($12,''),0) on conflict(id) do update set status=excluded.status,
		path=excluded.path, priority=excluded.priority, conversation_id=excluded.conversation_id, source_db=excluded.source_db,
		source_kind=excluded.source_kind, source_dsn=excluded.source_dsn, target=excluded.target, source_db_name=excluded.source_db_name, released=0, class=null, hit_rate=null,
		target_db=null, verify=null, stage_detail=null, waiting_for=null, submitted_at=now(), updated_at=now(), last_error=null`,
		m.ID, r.Fleet, r.Name, path, Submitted, r.Priority, m.Conv, d.SourceDB, r.Kind, r.Connection, string(mustJSON(tgt)), r.Database); err != nil {
		return nil, err
	}
	_, _ = env.Store.DB.Exec(ctx, "delete from objects where migration_id=$1", m.ID)
	_, _ = env.Store.DB.Exec(ctx, "delete from reviews where migration_id=$1 and status='open'", m.ID)

	size := "measured at assess, from the source's partition stats"
	if d.HasStats {
		size = fmt.Sprintf("%d rows, %.1f MB (data + indexes) from stats.json", d.Rows, d.MB)
	}
	objects := "inventoried at assess"
	if schema != nil {
		objects = d.Objects()
	}
	if schema != nil && !d.HasStats {
		size = "not estimated: no stats.json"
	}
	next := "Next: assess, plan, translate, test, apply, migrate, verify."
	last := "Apply, migrate (COPY) and verify on the target"
	if !m.Live() {
		next = "Next: assess, plan, translate, test, apply. Schema only: the files carry no rows, so the migration finishes at apply; migrate and verify need a live source."
		last = "Apply the schema on the target. Finished there: no rows to copy or verify"
	}
	out := fmt.Sprintf("Queued SQL Server database %s for migration to PostgreSQL in Meko Cloud in fleet %s of project "+project+".\n"+
		"Source: %s.\nTarget: %s.\nObjects: %s.\nSize: %s.\n%s Each stage adds a turn to this conversation.",
		d.SourceDB, r.Fleet, origin, tgt.Describe(), objects, size, next)
	if _, err := env.Meko.AddMessage(ctx, fp.ID, m.Conv, meko.Turn{
		Input:  TurnHeader(m, "Submitted", "") + " · by " + by + "\nQueue this database for migration.",
		Output: out,
		Plan: []string{"Assess: extract the schema, classify easy, medium or hard by rule coverage", "Plan: size, copy time, effort",
			"Translate: write the PostgreSQL schema, rules first, agent drafts for unknowns", "Test: make the fleet's target cluster in Meko Cloud if it has none, test every object on a branch of it",
			last},
		Metadata: map[string]any{"kind": "submitted", "stage": "submit", "migration_id": m.ID, "fleet": r.Fleet,
			"source_database": d.SourceDB, "origin": origin, "submitted_by": by},
	}); err != nil {
		return nil, err
	}
	env.Store.Emit(ctx, "status", m.ID, "submitted: "+origin)
	return m, nil
}

// checkSource refuses a submission with no fleet or a fleet name that isn't valid, a migration
// name that could leave the factory's sources folder, and one that names no source or more than one
// kind of source. It runs before anything is read or written.
func checkSource(r SubmitReq) error {
	if r.Fleet == "" {
		return fmt.Errorf("submit: fleet is required")
	}
	if err := mf.CheckName("fleet", r.Fleet); err != nil {
		return fmt.Errorf("submit: %w", err)
	}
	if r.Name != "" {
		if err := checkMigrationName(r.Name); err != nil {
			return err
		}
	}
	n := 0
	for _, s := range []string{r.Connection, r.Dir, r.Sample} {
		if s != "" {
			n++
		}
	}
	switch {
	case n == 0:
		return fmt.Errorf("submit %s: give a connection and database, a folder of SQL schema files, or a sample", r.Name)
	case n > 1:
		return fmt.Errorf("submit %s: give one source: a connection, a folder or a sample", r.Name)
	case r.Connection != "" && r.Database == "":
		return fmt.Errorf("submit: database is required with a connection")
	}
	return nil
}

// checkMigrationName refuses a migration name that can't be one folder under sources/<fleet>/:
// empty, ".", "..", or one with a path separator. Names come from the API and MCP as well as
// from folder and database names.
func checkMigrationName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("submit: migration name %q: use a name with no slash, not starting with a dot", name)
	}
	return nil
}

// submitProject is the project a submission's fleet is in: the fleet's own if it exists (and then
// it must be the one the submission names, as fleet names are unique in the factory), else the
// project the submission names, or the factory's only project.
func submitProject(ctx context.Context, env *mf.Env, r SubmitReq) (string, error) {
	project, err := env.ProjectOfFleet(ctx, r.Fleet)
	if err != nil {
		if project, err = env.ProjectFor(mf.WithProject(ctx, r.Project), ""); err != nil {
			return "", fmt.Errorf("submit: %w", err)
		}
		// A new fleet: refuse a name too long for the project's datapacks before anything is
		// stored or copied, not later in EnsureFleet.
		if err := env.CheckFleetFits(project, r.Fleet); err != nil {
			return "", fmt.Errorf("submit: %w", err)
		}
		return project, nil
	}
	if r.Project != "" && r.Project != project {
		return "", fmt.Errorf("submit: fleet %s belongs to project %s, not %s: fleet names are unique in the factory, pick another", r.Fleet, project, r.Project)
	}
	return project, nil
}

// CheckSubmit checks a submission without queuing or writing anything: the fleet's name and its
// project, the migration's name, the source (a saved connection must exist; a URL or env:
// reference must resolve), and for schema files the folder and what it holds. Factory.Submit
// checks a whole batch first, so an item that fails any of these queues nothing.
func CheckSubmit(ctx context.Context, env *mf.Env, r SubmitReq) error {
	if err := checkSource(r); err != nil {
		return err
	}
	project, err := submitProject(ctx, env, r)
	if err != nil {
		return err
	}
	if r.Connection != "" {
		if err := checkConnection(ctx, env, project, r); err != nil {
			return fmt.Errorf("submit %s: %w", r.Database, err)
		}
		if r.Name == "" {
			return checkMigrationName(strings.ToLower(r.Database))
		}
		return nil
	}
	fl, err := readFiles(env, r)
	if err != nil {
		return err
	}
	if r.Name == "" {
		return checkMigrationName(fl.name)
	}
	return nil
}

// checkConnection is mf.Env.UseConnection without saving anything: a saved connection must exist
// in the project, anything else must resolve.
func checkConnection(ctx context.Context, env *mf.Env, project string, r SubmitReq) error {
	kind := r.Kind
	if kind == "" {
		kind = "sqlserver"
	}
	if saved, ok := strings.CutPrefix(r.Connection, "saved:"); ok {
		var n int
		if err := env.Store.DB.QueryRow(ctx, "select count(*) from connections where project=$1 and name=$2", project, saved).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("project %s has no saved connection %s", project, saved)
		}
		return nil
	}
	_, err := mf.ResolveConnection(kind, r.Connection)
	return err
}

// sourceFiles is a folder of SQL schema files, read and checked.
type sourceFiles struct {
	dir    string // the folder, absolute, on the factory server
	shown  string // the folder as the person gave it, for messages
	name   string // the migration's default name
	schema *model.Schema
	stats  *model.Stats // nil: no stats.json
	raw    map[string][]byte
}

// readFiles resolves a submission's folder (a sample's, or the person's with ~ expanded) and reads
// it: schema.sql must be there with at least one CREATE statement; stats.json is optional but must
// be valid JSON when it is there. Errors name the folder as the person typed it.
func readFiles(env *mf.Env, r SubmitReq) (*sourceFiles, error) {
	fl := &sourceFiles{raw: map[string][]byte{}}
	if r.Sample != "" {
		dir, err := samples.Ensure(env.Cfg.Path("samples"), r.Sample)
		if err != nil {
			return nil, fmt.Errorf("submit: %w", err)
		}
		fl.dir, fl.shown, fl.name = dir, "the sample "+r.Sample, r.Sample
	} else {
		dir, err := expandHome(r.Dir)
		if err != nil {
			return nil, err
		}
		if dir, err = filepath.Abs(dir); err != nil {
			return nil, err
		}
		fl.dir, fl.shown, fl.name = dir, r.Dir, filepath.Base(dir)
	}
	st, err := os.Stat(fl.dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%s: no such folder", fl.shown)
	case err != nil:
		return nil, fmt.Errorf("%s: %w", fl.shown, err)
	case !st.IsDir():
		return nil, fmt.Errorf("%s is a file, not a folder: give the folder that holds schema.sql", fl.shown)
	}
	b, err := os.ReadFile(filepath.Join(fl.dir, "schema.sql"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%s has no schema.sql", fl.shown)
	case err != nil:
		return nil, fmt.Errorf("%s: %w", filepath.Join(fl.shown, "schema.sql"), err)
	}
	// Stored as UTF-8, whatever SSMS saved it as, so every later reader sees one encoding.
	b = decodeText(b)
	fl.raw["schema.sql"] = b
	fl.schema = tsql.Parse(string(b))
	if len(fl.schema.Tables)+len(fl.schema.Code)+len(fl.schema.Indexes) == 0 {
		return nil, fmt.Errorf("%s has no CREATE statements (it should be the whole database scripted by SSMS, saved as Unicode or ANSI text)", filepath.Join(fl.shown, "schema.sql"))
	}
	b, err = os.ReadFile(filepath.Join(fl.dir, "stats.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("%s: %w", filepath.Join(fl.shown, "stats.json"), err)
	default:
		b = decodeText(b)
		if fl.stats, err = parseStats(b); err != nil {
			return nil, fmt.Errorf("%s isn't valid JSON: %w", filepath.Join(fl.shown, "stats.json"), err)
		}
		fl.raw["stats.json"] = b
	}
	return fl, nil
}

// copyTo writes the files read into dir, and removes a stats.json left there by an earlier
// submission when this one has none.
func (fl *sourceFiles) copyTo(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, f := range []string{"schema.sql", "stats.json"} {
		p := filepath.Join(dir, f)
		b, ok := fl.raw[f]
		if !ok {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// expandHome expands a leading ~ to the factory server's home folder, as a shell would. The
// Submit dialog's own example folders start with ~.
func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%s: %w", p, err)
	}
	return filepath.Join(h, strings.TrimPrefix(p, "~")), nil
}
