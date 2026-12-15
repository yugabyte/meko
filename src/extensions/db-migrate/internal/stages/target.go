package stages

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/scratch"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/source"
)

// TargetDBName is the name a migration's database gets in its fleet's cluster, when no other
// migration has it: db_migrate_<fleet>_<name>.
func TargetDBName(m *Migration) string { return scratch.DBName("db-migrate", m.Fleet, m.Name) }

// idHash is 8 hex characters of a migration id's hash: what keeps two database names apart.
func idHash(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])[:8]
}

// withHash ends a database name with a migration's hash, within Postgres's 63 characters.
func withHash(name, id string) string {
	if len(name) > 51 {
		name = name[:51]
	}
	return name + "_" + idHash(id)
}

// scratchDBName names one of a test run's throwaway databases: <kind>_<fleet>_<name>, built from
// the migration's own database name, so runs that share a test branch never share a database.
func scratchDBName(kind string, m *Migration) string {
	base := strings.TrimPrefix(m.TargetDB, "db_migrate_")
	if base == "" {
		return scratch.DBName(kind, m.Fleet, m.Name)
	}
	if n := kind + "_" + base; len(n) <= 60 {
		return n
	}
	return withHash(kind+"_"+base, m.ID)
}

// freeTargetDB is the database name m gets: TargetDBName, or that with m's hash when another
// migration has the name.
func freeTargetDB(ctx context.Context, env *mf.Env, m *Migration) (string, error) {
	name := TargetDBName(m)
	var taken int
	if err := env.Store.DB.QueryRow(ctx, "select count(*) from migrations where target_db=$1 and id<>$2", name, m.ID).Scan(&taken); err != nil {
		return "", err
	}
	if taken > 0 {
		name = withHash(name, m.ID)
	}
	return name, nil
}

// targetDBs makes createTargetDB one at a time: picking a free name and creating the database is
// one step.
var targetDBs sync.Mutex

// createTargetDB (re)creates the migration's empty database in the target cluster. Test calls it
// when it makes the cluster, or finds the migration without a database (a deleted cluster, a
// resubmission), so such a migration starts from an empty database. A fleet's migrations share
// the cluster, and two names can come to the same database name (sales-eu and sales_eu, or two
// long ones): the one that comes second gets its hash in the name, so the drop below is never of
// another migration's database.
func createTargetDB(ctx context.Context, env *mf.Env, m *Migration, dsn string) (string, error) {
	targetDBs.Lock()
	defer targetDBs.Unlock()
	name, err := freeTargetDB(ctx, env, m)
	if err != nil {
		return "", err
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return "", fmt.Errorf("target cluster: %w", err)
	}
	defer conn.Close(ctx)
	id := pgx.Identifier{name}.Sanitize()
	if _, err := conn.Exec(ctx, "drop database if exists "+id+" with (force)"); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, "create database "+id); err != nil {
		return "", err
	}
	_, err = env.Store.DB.Exec(ctx, "update migrations set target_db=$2 where id=$1", m.ID, name)
	m.TargetDB = name
	return name, err
}

// provisionTarget makes sure the fleet's target cluster exists and records it on the migration:
// the first migration of a fleet to get here makes it, the others find it. The cluster lives in
// the fleet's targets datapack, which is made here the first time: by now Meko is linked to Meko
// Cloud, so the datapack is one Meko Cloud holds.
func provisionTarget(ctx context.Context, env *mf.Env, m *Migration) error {
	start := time.Now()
	res, err := env.ResolveContext(ctx, m.Fleet, m.ID, "target")
	if err != nil {
		return err
	}
	tp, made, err := env.EnsureTargets(ctx, m.Fleet)
	if err != nil {
		return err
	}
	if made {
		env.LogOp(ctx, tp.Name, fmt.Sprintf("Created the datapack for fleet %s's target clusters.", m.Fleet), map[string]any{"fleet": m.Fleet})
	}
	// Waiting for cores shows on the board.
	err = env.ProvisionTarget(ctx, &m.Target, tp.ID, mf.ClusterName(m.Fleet), res.RC.Target.Cores(), func(reason string) { env.SetWaiting(ctx, m.ID, reason) })
	if err != nil {
		return err
	}
	_, err = env.Store.DB.Exec(ctx, "update migrations set target=$2 where id=$1", m.ID, mustJSON(m.Target))
	env.Store.Emit(ctx, "stage", m.ID, fmt.Sprintf("test: target %s ready (%s)", m.Target.Describe(), time.Since(start).Round(time.Second)))
	return err
}

func connectTarget(ctx context.Context, env *mf.Env, m *Migration) (*pgx.Conn, error) {
	dsn, err := env.TargetDSN(m.Target)
	if err != nil {
		return nil, err
	}
	if m.TargetDB == "" {
		return nil, fmt.Errorf("%s has no target database yet (the test stage creates it)", m.ID)
	}
	db, err := scratch.WithDB(dsn, m.TargetDB)
	if err != nil {
		return nil, fmt.Errorf("target connection: %w", err)
	}
	conn, err := pgx.Connect(ctx, db)
	if err != nil {
		return nil, err
	}
	var cur string
	if err := conn.QueryRow(ctx, "select current_database()").Scan(&cur); err != nil || cur != m.TargetDB {
		conn.Close(ctx)
		return nil, fmt.Errorf("connected to database %q, not the migration's %q: refusing to write", cur, m.TargetDB)
	}
	return conn, nil
}

// Apply runs stage 5: the tested DDL in the migration's database on its target cluster, in one
// transaction, in the order translate assembled it (tables, then constraints and indexes, then
// functions, views, procedures and triggers). A failure here is a bug in an accepted rule, so it
// fails the stage and opens a review rather than retrying.
func Apply(ctx context.Context, env *mf.Env, m *Migration) error {
	runID, err := stageRun(ctx, env, m, "apply")
	if err != nil {
		return err
	}
	ddl, err := os.ReadFile(filepath.Join(outDir(env, m), "schema.pg.sql"))
	if err != nil {
		return fmt.Errorf("apply: no translated schema: %w", err)
	}
	conn, err := connectTarget(ctx, env, m)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	start := time.Now()
	err = applyScript(ctx, conn, string(ddl))
	if err != nil {
		_, _ = openReview(ctx, env, m, "apply:"+m.TargetDB, "", ReviewDDL, map[string]any{
			"notes": "The translated schema failed to apply on the target: " + err.Error() + ". This points at an accepted rule; fix the rule or edit the object, then retry the migration."})
		return fmt.Errorf("apply on %s: %w", m.TargetDB, err)
	}
	var inv struct {
		Tables, Indexes, Functions, Views, Triggers int
	}
	_ = conn.QueryRow(ctx, `select (select count(*) from pg_tables where schemaname not in ('pg_catalog','information_schema')),
		(select count(*) from pg_indexes where schemaname not in ('pg_catalog','information_schema')),
		(select count(*) from pg_proc p join pg_namespace n on n.oid=p.pronamespace where n.nspname not in ('pg_catalog','information_schema')),
		(select count(*) from pg_views where schemaname not in ('pg_catalog','information_schema')),
		(select count(*) from pg_trigger where not tgisinternal)`).Scan(&inv.Tables, &inv.Indexes, &inv.Functions, &inv.Views, &inv.Triggers)
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return err
	}
	art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-applied.sql", "application/sql", ddl)
	if err != nil {
		return err
	}
	if err := setStatus(ctx, env, m.ID, Applied, ""); err != nil {
		return err
	}
	out := fmt.Sprintf("Applied in %s: %d tables, %d indexes, %d functions/procedures, %d views, %d triggers in %s.",
		time.Since(start).Round(time.Millisecond), inv.Tables, inv.Indexes, inv.Functions, inv.Views, inv.Triggers, m.TargetDB)
	if !m.Live() {
		// Schema files carry no rows: there is nothing to copy or verify, so the migration is finished.
		out += "\nFinished: this database was read from schema files, so the schema is migrated and there is no data to copy or verify. To copy and verify data, submit it from a live SQL Server."
		env.Store.Emit(ctx, "status", m.ID, "schema applied: finished (read from schema files, no data to copy)")
	}
	return finishStage(ctx, env, m, runID, stageTurn{
		Stage:     "apply",
		Input:     fmt.Sprintf("Apply the translated schema to database %s on its target cluster in Meko Cloud.", m.TargetDB),
		Output:    out,
		Reasoning: "The schema already compiled on a test branch (the test stage's compile gate); apply runs the same script in one transaction on the real target.",
		Plan:      []string{"Connect to the migration's database in its target cluster", "Run the translated DDL in one transaction", "Inventory what was created"},
		Meta:      map[string]any{"artifacts": map[string]string{"applied_schema": art}, "target_db": m.TargetDB, "inventory": inv},
		Artifact:  art, Status: "ok",
	})
}

// applyScript runs the whole translated schema in one transaction.
func applyScript(ctx context.Context, conn *pgx.Conn, ddl string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, ddl); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}

type tableCopy struct {
	Source  string  `json:"source"`
	Target  string  `json:"target"`
	Rows    int64   `json:"rows"`
	Seconds float64 `json:"seconds"`
}

// colPlan is one copied column: how to read it as text on the source and what it is called on the
// target.
type colPlan struct {
	src, typ, target string
}

func copyColumns(t *model.Table, namer Namer) []colPlan {
	var out []colPlan
	for _, c := range t.Columns {
		if c.Computed != "" {
			continue // generated on the target
		}
		out = append(out, colPlan{src: c.Name, typ: c.Type.Name, target: namer.Ident(c.Name)})
	}
	return out
}

// loadExpr reads a source column as text the PostgreSQL type's input accepts.
func loadExpr(typ, col string) string {
	c := source.Quote(col)
	switch source.Family(typ) {
	case "temporal":
		style := "126"
		if strings.EqualFold(typ, "datetimeoffset") {
			style = "127"
		}
		return "convert(varchar(40), " + c + ", " + style + ")"
	case "time":
		// style 121 is hh:mi:ss.nnnnnnn, which Postgres reads, at full precision (114 is hh:mi:ss:mmm)
		return "convert(varchar(16), " + c + ", 121)"
	case "number":
		switch strings.ToLower(typ) {
		case "money", "smallmoney":
			return "convert(varchar(60), " + c + ", 2)"
		case "float", "real":
			return "convert(varchar(60), " + c + ", 3)"
		}
		return "convert(varchar(60), " + c + ")"
	case "bool":
		return "cast(" + c + " as varchar(1))"
	case "uuid":
		return "lower(convert(varchar(36), " + c + "))"
	case "bytes":
		return "'\\x' + lower(convert(varchar(max), " + c + ", 2))"
	}
	if strings.EqualFold(typ, "hierarchyid") {
		return c + ".ToString()"
	}
	return "cast(" + c + " as nvarchar(max))"
}

func copyEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)
	return r.Replace(s)
}

func loadPlanAndSchema(ctx context.Context, env *mf.Env, m *Migration) (*model.Schema, []string, Namer, error) {
	schema, err := loadSchema(m.Path)
	if err != nil {
		return nil, nil, Namer{}, err
	}
	var raw []byte
	if err := env.Store.DB.QueryRow(ctx, "select coalesce(plan,'{}') from migrations where id=$1", m.ID).Scan(&raw); err != nil {
		return nil, nil, Namer{}, err
	}
	var p Plan
	_ = json.Unmarshal(raw, &p)
	order := p.TableOrder
	if len(order) == 0 {
		order = TableOrder(schema, nil)
	}
	res, err := env.ResolveContext(ctx, m.Fleet, m.ID, "target")
	if err != nil {
		return nil, nil, Namer{}, err
	}
	return schema, order, Namer{Preserve: res.RC.Naming == "preserve"}, nil
}

// MigrateData runs stage 5: a one-time dump and load. Each table is read from SQL Server over the
// read-only login, parents first, and COPYed into the migration's database on its target cluster;
// identity sequences are moved past the copied keys. No chunking or change capture (later work).
func MigrateData(ctx context.Context, env *mf.Env, m *Migration) error {
	runID, err := stageRun(ctx, env, m, "migrate")
	if err != nil {
		return err
	}
	schema, order, namer, err := loadPlanAndSchema(ctx, env, m)
	if err != nil {
		return err
	}
	src, err := env.SourceDB(m.SourceKind, m.SourceConn, m.SourceDBName)
	if err != nil {
		return err
	}
	defer src.Close()
	conn, err := connectTarget(ctx, env, m)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	// Load without firing translated triggers or checking FKs row by row (parents load first anyway).
	replica := conn.QueryRow(ctx, "select 1 from (select set_config('session_replication_role','replica',false)) s").Scan(new(int)) == nil
	var targets []string
	for _, name := range order {
		if t := schema.Table(parseName(name)); t != nil {
			targets = append(targets, namer.Name(t.Name))
		}
	}
	if len(targets) > 0 {
		if _, err := conn.Exec(ctx, "truncate "+strings.Join(targets, ", ")+" cascade"); err != nil {
			return fmt.Errorf("truncate before load: %w", err)
		}
	}
	start := time.Now()
	var copies []tableCopy
	var total int64
	for _, name := range order {
		t := schema.Table(parseName(name))
		if t == nil {
			continue
		}
		cols := copyColumns(t, namer)
		tc, err := copyTable(ctx, src, conn, t, cols, namer)
		if err != nil {
			return fmt.Errorf("copy %s: %w", t.Name, err)
		}
		copies = append(copies, tc)
		total += tc.Rows
		env.Store.Emit(ctx, "stage", m.ID, fmt.Sprintf("migrate: %s → %s, %d rows", tc.Source, tc.Target, tc.Rows))
		// Identity columns: move the sequence past the copied keys.
		for _, c := range t.Columns {
			if c.Identity != nil {
				col := namer.Ident(c.Name)
				// pg_get_serial_sequence parses its table argument as SQL and takes the column as is.
				if _, err := conn.Exec(ctx, fmt.Sprintf("select setval(pg_get_serial_sequence($1, $2), coalesce(max(%s), 1), max(%s) is not null) from %s",
					col, col, namer.Name(t.Name)), namer.Name(t.Name), namer.raw(c.Name)); err != nil {
					return fmt.Errorf("advance the identity sequence of %s.%s: %w", t.Name, c.Name, err)
				}
			}
		}
	}
	if replica {
		_, _ = conn.Exec(ctx, "set session_replication_role = origin")
	}
	took := time.Since(start)
	b, _ := json.MarshalIndent(map[string]any{"tables": copies, "rows": total, "seconds": took.Seconds(), "triggers_disabled_during_load": replica}, "", "  ")
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return err
	}
	art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-copy.json", "application/json", b)
	if err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(outDir(env, m), "copy.json"), b, 0o600)
	if err := setStatus(ctx, env, m.ID, Migrated, ""); err != nil {
		return err
	}
	var lines []string
	for _, c := range copies {
		lines = append(lines, fmt.Sprintf("%s → %s: %d rows", c.Source, c.Target, c.Rows))
	}
	return finishStage(ctx, env, m, runID, stageTurn{
		Stage:  "migrate",
		Input:  fmt.Sprintf("Copy every table of %s from SQL Server into %s in Meko Cloud (one-time dump and load).", m.SourceDBName, m.TargetDB),
		Output: fmt.Sprintf("Copied %d rows in %d tables in %s.\n%s", total, len(copies), took.Round(time.Millisecond), strings.Join(lines, "\n")),
		Reasoning: "Tables load parents first (the plan's FK order) with COPY; values are read as ISO text on the source (datetimeoffset keeps its offset) " +
			"so the PostgreSQL types' input functions parse them; identity sequences move past the copied keys.",
		Plan:     []string{"Truncate the target tables", "COPY each table parents-first from the read-only source", "Advance identity sequences"},
		Meta:     map[string]any{"artifacts": map[string]string{"copy": art}, "rows": total, "seconds": took.Seconds(), "tables": copies},
		Artifact: art, Status: "ok",
	})
}

func parseName(s string) model.Name {
	if schema, obj, ok := strings.Cut(s, "."); ok {
		return model.Name{Schema: schema, Object: obj}
	}
	return model.Name{Schema: "dbo", Object: s}
}

// sourceTable is a table's name quoted for SQL Server: [schema].[table].
func sourceTable(n model.Name) string { return source.Quote(n.Schema) + "." + source.Quote(n.Object) }

func copyTable(ctx context.Context, src *sql.DB, conn *pgx.Conn, t *model.Table, cols []colPlan, namer Namer) (tableCopy, error) {
	start := time.Now()
	tc := tableCopy{Source: t.Name.String(), Target: namer.Name(t.Name)}
	exprs := make([]string, len(cols))
	targets := make([]string, len(cols))
	for i, c := range cols {
		exprs[i] = loadExpr(c.typ, c.src)
		targets[i] = c.target
	}
	rows, err := src.QueryContext(ctx, fmt.Sprintf("select %s from %s", strings.Join(exprs, ", "), sourceTable(t.Name)))
	if err != nil {
		return tc, err
	}
	defer rows.Close()
	// Rows stream through a pipe into COPY, so memory doesn't grow with the table.
	pr, pw := io.Pipe()
	var readErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		bw := bufio.NewWriterSize(pw, 64<<10)
		readErr = func() error {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			for rows.Next() {
				if err := rows.Scan(ptrs...); err != nil {
					return err
				}
				for i, v := range vals {
					if i > 0 {
						bw.WriteByte('\t')
					}
					if !v.Valid {
						bw.WriteString(`\N`)
					} else {
						bw.WriteString(copyEscape(v.String))
					}
				}
				if err := bw.WriteByte('\n'); err != nil {
					return err
				}
				tc.Rows++
			}
			if err := rows.Err(); err != nil {
				return err
			}
			return bw.Flush()
		}()
		pw.CloseWithError(readErr) // nil closes the pipe with io.EOF
	}()
	_, err = conn.PgConn().CopyFrom(ctx, pr, fmt.Sprintf("COPY %s (%s) FROM STDIN", tc.Target, strings.Join(targets, ", ")))
	pr.Close() // unblocks the reader if COPY stopped early
	<-done
	if readErr != nil && readErr != io.ErrClosedPipe {
		return tc, readErr
	}
	if err != nil {
		return tc, err
	}
	tc.Seconds = time.Since(start).Seconds()
	return tc, nil
}

// fingerprint is what verify compares per column: computed by SQL on each side, never by moving rows.
type colCheck struct {
	Column string `json:"column"`
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Target string `json:"target"`
	Match  bool   `json:"match"`
}

type tableCheck struct {
	Table      string     `json:"table"`
	SourceRows int64      `json:"source_rows"`
	TargetRows int64      `json:"target_rows"`
	Columns    []colCheck `json:"columns"`
	Checksum   string     `json:"checksum"` // sha256 of every column fingerprint, equal on both sides
	Match      bool       `json:"match"`
}

// fingerprints returns per-column (source expr, target expr, kind): non-null counts and value
// aggregates that mean the same on both engines.
func fingerprints(c model.Column, target string) (string, string, string) {
	s := source.Quote(c.Name)
	nn := fmt.Sprintf("count(%s)", s)
	tn := fmt.Sprintf("count(%s)", target)
	switch source.Family(c.Type.Name) {
	case "number":
		return "numeric sum", fmt.Sprintf("concat(%s, ':', cast(sum(cast(%s as decimal(38,6))) as varchar(60)))", nn, s),
			fmt.Sprintf("%s || ':' || coalesce(trim_scale(sum(%s::numeric)::numeric(38,6))::text, '')", tn, target)
	case "temporal", "time":
		ms := fmt.Sprintf("datediff_big(millisecond, cast('1970-01-01T00:00:00+00:00' as datetimeoffset), %s)", s)
		if strings.EqualFold(c.Type.Name, "time") {
			ms = fmt.Sprintf("datediff_big(millisecond, cast('00:00' as time), %s)", s)
		} else if !strings.EqualFold(c.Type.Name, "datetimeoffset") {
			ms = fmt.Sprintf("datediff_big(millisecond, cast('1970-01-01' as datetime2), cast(%s as datetime2))", s)
		}
		return "epoch ms min/max/sum", fmt.Sprintf("concat(%s, ':', min(%s), ':', max(%s), ':', cast(sum(cast(%s as decimal(38,0))) as varchar(60)))", nn, ms, ms, ms),
			fmt.Sprintf("%s || ':' || coalesce(min(floor(extract(epoch from %s)*1000)::bigint)::text,'') || ':' || coalesce(max(floor(extract(epoch from %s)*1000)::bigint)::text,'') || ':' || coalesce(sum(floor(extract(epoch from %s)*1000)::numeric)::text,'')", tn, target, target, target)
	case "bool":
		return "true count", fmt.Sprintf("concat(%s, ':', sum(cast(%s as int)))", nn, s),
			fmt.Sprintf("%s || ':' || coalesce(sum(case when %s::text in ('1','true','t') then 1 else 0 end)::text, '')", tn, target)
	case "bytes":
		return "byte length sum", fmt.Sprintf("concat(%s, ':', sum(cast(datalength(%s) as bigint)))", nn, s),
			fmt.Sprintf("%s || ':' || coalesce(sum(octet_length(%s::bytea))::text, '')", tn, target)
	case "text":
		if strings.EqualFold(c.Type.Name, "char") || strings.EqualFold(c.Type.Name, "nchar") ||
			strings.EqualFold(c.Type.Name, "xml") || strings.EqualFold(c.Type.Name, "sql_variant") || strings.EqualFold(c.Type.Name, "hierarchyid") {
			return "non-null count", nn, tn + "::text"
		}
		return "char length sum", fmt.Sprintf("concat(%s, ':', sum(cast(len(%s + N'x') - 1 as bigint)))", nn, s),
			fmt.Sprintf("%s || ':' || coalesce(sum(char_length(%s::text))::text, '')", tn, target)
	}
	return "non-null count", nn, tn + "::text"
}

// Verify runs stage 6: row counts and per-column fingerprints (numeric sums, epoch-ms min/max/sum,
// character-length sums, true counts) computed by SQL on both sides and compared, plus a checksum
// over them per table. Actual copy time is recorded beside the plan's estimate.
func Verify(ctx context.Context, env *mf.Env, m *Migration) error {
	runID, err := stageRun(ctx, env, m, "verify")
	if err != nil {
		return err
	}
	schema, order, namer, err := loadPlanAndSchema(ctx, env, m)
	if err != nil {
		return err
	}
	src, err := env.SourceDB(m.SourceKind, m.SourceConn, m.SourceDBName)
	if err != nil {
		return err
	}
	defer src.Close()
	conn, err := connectTarget(ctx, env, m)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	checks := []tableCheck{} // the report's lists are never null
	mismatches := 0
	for _, name := range order {
		t := schema.Table(parseName(name))
		if t == nil {
			continue
		}
		tc := tableCheck{Table: t.Name.String(), Match: true, Columns: []colCheck{}}
		from := sourceTable(t.Name)
		target := namer.Name(t.Name)
		if err := src.QueryRowContext(ctx, "select count_big(*) from "+from).Scan(&tc.SourceRows); err != nil {
			return err
		}
		if err := conn.QueryRow(ctx, "select count(*) from "+target).Scan(&tc.TargetRows); err != nil {
			return err
		}
		h1, h2 := sha256.New(), sha256.New()
		for _, c := range t.Columns {
			if c.Computed != "" {
				continue // generated on both sides from columns that are compared
			}
			kind, sx, tx := fingerprints(c, namer.Ident(c.Name))
			cc := colCheck{Column: c.Name, Kind: kind}
			var sv, tv sql.NullString
			if err := src.QueryRowContext(ctx, "select "+sx+" from "+from).Scan(&sv); err != nil {
				return fmt.Errorf("verify %s.%s on source: %w", t.Name, c.Name, err)
			}
			if err := conn.QueryRow(ctx, "select "+tx+" from "+target).Scan(&tv); err != nil {
				return fmt.Errorf("verify %s.%s on target: %w", target, c.Name, err)
			}
			cc.Source, cc.Target = normalizeFP(sv.String), normalizeFP(tv.String)
			cc.Match = cc.Source == cc.Target
			h1.Write([]byte(cc.Source + "\n"))
			h2.Write([]byte(cc.Target + "\n"))
			if !cc.Match {
				tc.Match = false
			}
			tc.Columns = append(tc.Columns, cc)
		}
		if tc.SourceRows != tc.TargetRows {
			tc.Match = false
		}
		s1, s2 := hex.EncodeToString(h1.Sum(nil))[:16], hex.EncodeToString(h2.Sum(nil))[:16]
		tc.Checksum = s1
		if s1 != s2 {
			tc.Checksum = s1 + " ≠ " + s2
		}
		if !tc.Match {
			mismatches++
		}
		checks = append(checks, tc)
	}
	// Estimated against actual copy time (the input a calibrated estimator would learn from).
	var est float64
	_ = env.Store.DB.QueryRow(ctx, "select coalesce(cast(plan->>'copy_hours' as real),0) from migrations where id=$1", m.ID).Scan(&est)
	var actual float64
	if b, err := os.ReadFile(filepath.Join(outDir(env, m), "copy.json")); err == nil {
		var c struct {
			Seconds float64 `json:"seconds"`
		}
		_ = json.Unmarshal(b, &c)
		actual = c.Seconds / 3600
	}
	report := map[string]any{"tables": checks, "mismatched_tables": mismatches, "estimated_copy_hours": est, "actual_copy_hours": actual}
	b, _ := json.MarshalIndent(report, "", "  ")
	_ = os.WriteFile(filepath.Join(outDir(env, m), "verify.json"), b, 0o600)
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return err
	}
	art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-verify.json", "application/json", b)
	if err != nil {
		return err
	}
	summary := map[string]any{"tables": len(checks), "mismatched": mismatches}
	sb, _ := json.Marshal(summary)
	_, _ = env.Store.DB.Exec(ctx, "update migrations set verify=$2 where id=$1", m.ID, string(sb))
	var lines []string
	var rows int64
	for _, c := range checks {
		mark := "ok"
		if !c.Match {
			mark = "MISMATCH"
		}
		rows += c.TargetRows
		lines = append(lines, fmt.Sprintf("%s: %d / %d rows, %d columns compared, checksum %s: %s", c.Table, c.SourceRows, c.TargetRows, len(c.Columns), c.Checksum, mark))
	}
	status, lastErr := Verified, ""
	if mismatches > 0 {
		status, lastErr = Failed, fmt.Sprintf("verify: %d table(s) differ between source and target", mismatches)
	}
	if err := setStatus(ctx, env, m.ID, status, lastErr); err != nil {
		return err
	}
	if mismatches == 0 {
		_, _ = env.Store.DB.Exec(ctx, "update migrations set stage_detail='verify done' where id=$1", m.ID)
	}
	return finishStage(ctx, env, m, runID, stageTurn{
		Stage: "verify",
		Input: fmt.Sprintf("Verify %s in Meko Cloud against %s on SQL Server: row counts and per-column checksums.", m.TargetDB, m.SourceDBName),
		Output: fmt.Sprintf("%d of %d tables match (%d rows). Copy took %.4f h against a plan estimate of %.4f h.\n%s",
			len(checks)-mismatches, len(checks), rows, actual, est, strings.Join(lines, "\n")),
		Reasoning: "Each column is fingerprinted by SQL on both engines with aggregates that mean the same on each (numeric sums, epoch-millisecond " +
			"min/max/sum for temporal values, character-length sums, true counts), so no rows leave either database. Cutover stays a person's decision.",
		Plan:     []string{"Count rows on both sides", "Fingerprint every column on both sides", "Compare and record the report"},
		Meta:     map[string]any{"artifacts": map[string]string{"verify": art}, "mismatched_tables": mismatches, "estimated_copy_hours": est, "actual_copy_hours": actual},
		Artifact: art, Status: strings.ToLower(status),
	})
}

// normalizeFP makes the two engines' renderings of the same aggregate equal (trailing zeros of
// decimals, a missing aggregate on an empty table).
func normalizeFP(s string) string {
	parts := strings.Split(s, ":")
	for i, p := range parts {
		if strings.Contains(p, ".") {
			p = strings.TrimRight(strings.TrimRight(p, "0"), ".")
		}
		if p == "" {
			p = "-"
		}
		parts[i] = p
	}
	return strings.Join(parts, ":")
}
