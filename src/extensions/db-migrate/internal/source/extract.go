// Package source reads SQL Server source databases over a read-only login. Extract scripts a
// database from its catalog views and sys.sql_modules into the same schema.sql + stats.json an
// offline SSMS export would produce (both go on the trace), so the T-SQL lexer and the rest of the
// pipeline read a live source and an export the same way. Only catalog metadata is read here; row
// data is read only by the migrate and verify stages, and by translate's round-trip tests.
package source

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "github.com/microsoft/go-mssqldb" // sqlserver driver
)

// Open connects to one database of a SQL Server source. dsn is the server's connection URL
// (sqlserver://user:pass@host:port); database is set on it.
func Open(dsn, database string) (*sql.DB, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("source DSN: %w", err)
	}
	q := u.Query()
	q.Set("database", database)
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlserver", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	return db, nil
}

// Quote brackets a SQL Server identifier, doubling any ] in it.
func Quote(name string) string { return "[" + strings.ReplaceAll(name, "]", "]]") + "]" }

const setOpts = "SET ANSI_NULLS ON\nGO\nSET QUOTED_IDENTIFIER ON\nGO\n"

// Extract writes <dir>/schema.sql and <dir>/stats.json for the database db is connected to.
func Extract(ctx context.Context, db *sql.DB, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var dbName, dbCollation string
	if err := db.QueryRowContext(ctx, "select db_name(), cast(databasepropertyex(db_name(),'Collation') as nvarchar(128))").Scan(&dbName, &dbCollation); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "/* Extracted live by db-migrate from database [%s] over a read-only login */\nUSE %s\nGO\n", dbName, Quote(dbName))
	steps := []func(context.Context, *sql.DB, *strings.Builder, string) error{
		assemblies, aliasTypes, tables, defaults, foreignKeys, checks, indexes, modules, synonyms,
	}
	for _, step := range steps {
		if err := step(ctx, db, &b, dbCollation); err != nil {
			return fmt.Errorf("extract %s: %w", dbName, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(b.String()), 0o600); err != nil {
		return err
	}
	stats, err := Stats(ctx, db)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "stats.json"), stats, 0o600)
}

func assemblies(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, "select name, permission_set_desc from sys.assemblies where is_user_defined=1 order by assembly_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, perm string
		if err := rows.Scan(&name, &perm); err != nil {
			return err
		}
		fmt.Fprintf(b, "CREATE ASSEMBLY %s\nFROM 0x00\nWITH PERMISSION_SET = %s\nGO\n", Quote(name), strings.TrimSuffix(perm, "_ACCESS"))
	}
	return rows.Err()
}

func aliasTypes(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select s.name, t.name, bt.name, t.max_length, t.precision, t.scale, t.is_nullable
		from sys.types t join sys.schemas s on s.schema_id=t.schema_id join sys.types bt on bt.user_type_id=t.system_type_id
		where t.is_user_defined=1 and t.is_table_type=0 and t.is_assembly_type=0 order by t.user_type_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schema, name, base string
		var maxLen, prec, scale int
		var nullable bool
		if err := rows.Scan(&schema, &name, &base, &maxLen, &prec, &scale, &nullable); err != nil {
			return err
		}
		null := "NOT NULL"
		if nullable {
			null = "NULL"
		}
		fmt.Fprintf(b, "CREATE TYPE %s.%s FROM %s %s\nGO\n", Quote(schema), Quote(name), typeText(base, maxLen, prec, scale), null)
	}
	return rows.Err()
}

// typeText renders a column type the way SSMS scripts it: [nvarchar](100), [decimal](12, 2).
func typeText(name string, maxLen, prec, scale int) string {
	t := Quote(name)
	switch name {
	case "varchar", "char", "varbinary", "binary":
		if maxLen == -1 {
			return t + "(max)"
		}
		return fmt.Sprintf("%s(%d)", t, maxLen)
	case "nvarchar", "nchar":
		if maxLen == -1 {
			return t + "(max)"
		}
		return fmt.Sprintf("%s(%d)", t, maxLen/2)
	case "decimal", "numeric":
		return fmt.Sprintf("%s(%d, %d)", t, prec, scale)
	case "datetime2", "datetimeoffset", "time":
		return fmt.Sprintf("%s(%d)", t, scale)
	case "float":
		if prec != 53 {
			return fmt.Sprintf("%s(%d)", t, prec)
		}
	}
	return t
}

type column struct {
	id                      int
	name, typ, schemaOfType string
	userType                bool
	maxLen, prec, scale     int
	nullable, identity      bool
	seed, incr              string
	computed, collation     string
	persisted               bool
}

type keyCons struct {
	name, kind string // PRIMARY KEY or UNIQUE
	clustered  bool
	cols       []string // "[c] ASC"
}

func tables(ctx context.Context, db *sql.DB, b *strings.Builder, dbCollation string) error {
	type tbl struct {
		id           int
		schema, name string
		cols         []column
		keys         []keyCons
	}
	var list []*tbl
	rows, err := db.QueryContext(ctx, `select t.object_id, s.name, t.name from sys.tables t join sys.schemas s on s.schema_id=t.schema_id
		where t.is_ms_shipped=0 order by t.object_id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		t := &tbl{}
		if err := rows.Scan(&t.id, &t.schema, &t.name); err != nil {
			rows.Close()
			return err
		}
		list = append(list, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range list {
		crow, err := db.QueryContext(ctx, `select c.column_id, c.name, ty.name, ts.name, ty.is_user_defined, c.max_length, c.precision, c.scale,
			c.is_nullable, c.is_identity, coalesce(cast(ic.seed_value as varchar(40)),''), coalesce(cast(ic.increment_value as varchar(40)),''),
			coalesce(cc.definition,''), coalesce(cc.is_persisted,0), coalesce(c.collation_name,'')
			from sys.columns c join sys.types ty on ty.user_type_id=c.user_type_id join sys.schemas ts on ts.schema_id=ty.schema_id
			left join sys.identity_columns ic on ic.object_id=c.object_id and ic.column_id=c.column_id
			left join sys.computed_columns cc on cc.object_id=c.object_id and cc.column_id=c.column_id
			where c.object_id=@p1 order by c.column_id`, t.id)
		if err != nil {
			return err
		}
		for crow.Next() {
			var c column
			if err := crow.Scan(&c.id, &c.name, &c.typ, &c.schemaOfType, &c.userType, &c.maxLen, &c.prec, &c.scale, &c.nullable,
				&c.identity, &c.seed, &c.incr, &c.computed, &c.persisted, &c.collation); err != nil {
				crow.Close()
				return err
			}
			t.cols = append(t.cols, c)
		}
		crow.Close()
		if err := crow.Err(); err != nil {
			return err
		}
		krow, err := db.QueryContext(ctx, `select kc.name, kc.type, i.type_desc, col_name(ic.object_id, ic.column_id), ic.is_descending_key
			from sys.key_constraints kc join sys.indexes i on i.object_id=kc.parent_object_id and i.index_id=kc.unique_index_id
			join sys.index_columns ic on ic.object_id=i.object_id and ic.index_id=i.index_id and ic.is_included_column=0
			where kc.parent_object_id=@p1 order by case kc.type when 'PK' then 0 else 1 end, kc.object_id, ic.key_ordinal`, t.id)
		if err != nil {
			return err
		}
		for krow.Next() {
			var name, typ, desc, col string
			var descending bool
			if err := krow.Scan(&name, &typ, &desc, &col, &descending); err != nil {
				krow.Close()
				return err
			}
			if len(t.keys) == 0 || t.keys[len(t.keys)-1].name != name {
				kind := "UNIQUE"
				if typ == "PK" {
					kind = "PRIMARY KEY"
				}
				t.keys = append(t.keys, keyCons{name: name, kind: kind, clustered: desc == "CLUSTERED"})
			}
			dir := "ASC"
			if descending {
				dir = "DESC"
			}
			k := &t.keys[len(t.keys)-1]
			k.cols = append(k.cols, Quote(col)+" "+dir)
		}
		krow.Close()
		if err := krow.Err(); err != nil {
			return err
		}
	}
	for _, t := range list {
		b.WriteString(setOpts)
		fmt.Fprintf(b, "CREATE TABLE %s.%s(\n", Quote(t.schema), Quote(t.name))
		var lines []string
		for _, c := range t.cols {
			if c.computed != "" {
				l := fmt.Sprintf("\t%s  AS %s", Quote(c.name), c.computed)
				if c.persisted {
					l += " PERSISTED"
				}
				lines = append(lines, l)
				continue
			}
			typ := typeText(c.typ, c.maxLen, c.prec, c.scale)
			if c.userType {
				typ = Quote(c.schemaOfType) + "." + Quote(c.typ)
			}
			l := fmt.Sprintf("\t%s %s", Quote(c.name), typ)
			if c.identity {
				l += fmt.Sprintf(" IDENTITY(%s,%s)", c.seed, c.incr)
			}
			if c.collation != "" && c.collation != dbCollation && !c.userType {
				l += " COLLATE " + c.collation
			}
			if c.nullable {
				l += " NULL"
			} else {
				l += " NOT NULL"
			}
			lines = append(lines, l)
		}
		for _, k := range t.keys {
			cl := "NONCLUSTERED"
			if k.clustered {
				cl = "CLUSTERED"
			}
			lines = append(lines, fmt.Sprintf(" CONSTRAINT %s %s %s\n(\n\t%s\n)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]",
				Quote(k.name), k.kind, cl, strings.Join(k.cols, ",\n\t")))
		}
		b.WriteString(strings.Join(lines, ",\n"))
		b.WriteString("\n) ON [PRIMARY]\nGO\n")
	}
	return nil
}

func defaults(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select s.name, t.name, d.name, d.definition, col_name(d.parent_object_id, d.parent_column_id)
		from sys.default_constraints d join sys.tables t on t.object_id=d.parent_object_id join sys.schemas s on s.schema_id=t.schema_id
		where t.is_ms_shipped=0 order by t.object_id, d.parent_column_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, name, def, col string
		if err := rows.Scan(&schema, &table, &name, &def, &col); err != nil {
			return err
		}
		fmt.Fprintf(b, "ALTER TABLE %s.%s ADD  CONSTRAINT %s  DEFAULT %s FOR %s\nGO\n", Quote(schema), Quote(table), Quote(name), def, Quote(col))
	}
	return rows.Err()
}

func foreignKeys(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select fk.object_id, s.name, t.name, fk.name, rs.name, rt.name, fk.delete_referential_action_desc,
		col_name(fkc.parent_object_id, fkc.parent_column_id), col_name(fkc.referenced_object_id, fkc.referenced_column_id)
		from sys.foreign_keys fk join sys.tables t on t.object_id=fk.parent_object_id join sys.schemas s on s.schema_id=t.schema_id
		join sys.tables rt on rt.object_id=fk.referenced_object_id join sys.schemas rs on rs.schema_id=rt.schema_id
		join sys.foreign_key_columns fkc on fkc.constraint_object_id=fk.object_id
		where t.is_ms_shipped=0 order by t.object_id, fk.object_id, fkc.constraint_column_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type fk struct {
		schema, table, name, rschema, rtable, onDelete string
		cols, rcols                                    []string
	}
	var list []*fk
	last := -1
	for rows.Next() {
		var id int
		var f fk
		var col, rcol string
		if err := rows.Scan(&id, &f.schema, &f.table, &f.name, &f.rschema, &f.rtable, &f.onDelete, &col, &rcol); err != nil {
			return err
		}
		if id != last {
			list = append(list, &f)
			last = id
		}
		cur := list[len(list)-1]
		cur.cols = append(cur.cols, Quote(col))
		cur.rcols = append(cur.rcols, Quote(rcol))
	}
	for _, f := range list {
		fmt.Fprintf(b, "ALTER TABLE %s.%s  WITH CHECK ADD  CONSTRAINT %s FOREIGN KEY(%s)\nREFERENCES %s.%s (%s)\n",
			Quote(f.schema), Quote(f.table), Quote(f.name), strings.Join(f.cols, ", "), Quote(f.rschema), Quote(f.rtable), strings.Join(f.rcols, ", "))
		if f.onDelete != "NO_ACTION" {
			fmt.Fprintf(b, "ON DELETE %s\n", strings.ReplaceAll(f.onDelete, "_", " "))
		}
		fmt.Fprintf(b, "GO\nALTER TABLE %s.%s CHECK CONSTRAINT %s\nGO\n", Quote(f.schema), Quote(f.table), Quote(f.name))
	}
	return rows.Err()
}

func checks(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select s.name, t.name, c.name, c.definition from sys.check_constraints c
		join sys.tables t on t.object_id=c.parent_object_id join sys.schemas s on s.schema_id=t.schema_id
		where t.is_ms_shipped=0 order by t.object_id, c.object_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, name, def string
		if err := rows.Scan(&schema, &table, &name, &def); err != nil {
			return err
		}
		fmt.Fprintf(b, "ALTER TABLE %s.%s  WITH CHECK ADD  CONSTRAINT %s CHECK  (%s)\nGO\nALTER TABLE %s.%s CHECK CONSTRAINT %s\nGO\n",
			Quote(schema), Quote(table), Quote(name), def, Quote(schema), Quote(table), Quote(name))
	}
	return rows.Err()
}

func indexes(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select i.object_id, i.index_id, s.name, t.name, i.name, i.is_unique, i.type_desc, coalesce(i.filter_definition,''),
		col_name(ic.object_id, ic.column_id), ic.is_descending_key, ic.is_included_column
		from sys.indexes i join sys.tables t on t.object_id=i.object_id join sys.schemas s on s.schema_id=t.schema_id
		join sys.index_columns ic on ic.object_id=i.object_id and ic.index_id=i.index_id
		where i.is_primary_key=0 and i.is_unique_constraint=0 and i.type in (1,2) and t.is_ms_shipped=0
		order by t.object_id, i.index_id, ic.is_included_column, ic.key_ordinal, ic.index_column_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type ix struct {
		schema, table, name, kind, filter string
		unique                            bool
		cols, include                     []string
	}
	var list []*ix
	lastObj, lastIdx := -1, -1
	for rows.Next() {
		var obj, idx int
		var x ix
		var col string
		var desc, incl bool
		if err := rows.Scan(&obj, &idx, &x.schema, &x.table, &x.name, &x.unique, &x.kind, &x.filter, &col, &desc, &incl); err != nil {
			return err
		}
		if obj != lastObj || idx != lastIdx {
			list = append(list, &x)
			lastObj, lastIdx = obj, idx
		}
		cur := list[len(list)-1]
		if incl {
			cur.include = append(cur.include, Quote(col))
			continue
		}
		dir := "ASC"
		if desc {
			dir = "DESC"
		}
		cur.cols = append(cur.cols, Quote(col)+" "+dir)
	}
	for _, x := range list {
		u := ""
		if x.unique {
			u = "UNIQUE "
		}
		fmt.Fprintf(b, "CREATE %s%s INDEX %s ON %s.%s\n(\n\t%s\n)\n", u, x.kind, Quote(x.name), Quote(x.schema), Quote(x.table), strings.Join(x.cols, ",\n\t"))
		if len(x.include) > 0 {
			fmt.Fprintf(b, "INCLUDE(%s)\n", strings.Join(x.include, ","))
		}
		if x.filter != "" {
			fmt.Fprintf(b, "WHERE %s\n", x.filter)
		}
		b.WriteString("GO\n")
	}
	return rows.Err()
}

// modules scripts views, functions, procedures and triggers verbatim from sys.sql_modules, functions
// first (views and procs call them), then views, procedures and triggers, each in creation order.
func modules(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select o.type, o.object_id, m.definition from sys.sql_modules m join sys.objects o on o.object_id=m.object_id
		where o.is_ms_shipped=0 and o.type in ('FN','IF','TF','V','P','TR')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type mod struct {
		rank, id int
		def      string
	}
	rank := map[string]int{"FN": 0, "IF": 0, "TF": 0, "V": 1, "P": 2, "TR": 3}
	var list []mod
	for rows.Next() {
		var typ, def string
		var id int
		if err := rows.Scan(&typ, &id, &def); err != nil {
			return err
		}
		list = append(list, mod{rank[strings.TrimSpace(typ)], id, def})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].rank != list[j].rank {
			return list[i].rank < list[j].rank
		}
		return list[i].id < list[j].id
	})
	for _, m := range list {
		b.WriteString(setOpts)
		b.WriteString(strings.TrimSpace(m.def))
		b.WriteString("\nGO\n")
	}
	// CLR functions have no module text: script their EXTERNAL NAME.
	clr, err := db.QueryContext(ctx, `select s.name, o.name, a.name, am.assembly_class, am.assembly_method from sys.assembly_modules am
		join sys.objects o on o.object_id=am.object_id join sys.schemas s on s.schema_id=o.schema_id join sys.assemblies a on a.assembly_id=am.assembly_id
		where o.is_ms_shipped=0`)
	if err != nil {
		return err
	}
	defer clr.Close()
	for clr.Next() {
		var schema, name, asm, class, method string
		if err := clr.Scan(&schema, &name, &asm, &class, &method); err != nil {
			return err
		}
		fmt.Fprintf(b, "CREATE FUNCTION %s.%s() RETURNS nvarchar(max)\nAS EXTERNAL NAME %s.%s.%s\nGO\n", Quote(schema), Quote(name), Quote(asm), Quote(class), Quote(method))
	}
	return clr.Err()
}

func synonyms(ctx context.Context, db *sql.DB, b *strings.Builder, _ string) error {
	rows, err := db.QueryContext(ctx, `select s.name, y.name, y.base_object_name from sys.synonyms y join sys.schemas s on s.schema_id=y.schema_id order by y.object_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schema, name, base string
		if err := rows.Scan(&schema, &name, &base); err != nil {
			return err
		}
		fmt.Fprintf(b, "CREATE SYNONYM %s.%s FOR %s\nGO\n", Quote(schema), Quote(name), base)
	}
	return rows.Err()
}

// Stats is stats.json from the partition DMVs: rows and KB per table. The sample's export_stats.sql
// (internal/samples/subscriptions) runs the same query for a person exporting files by hand.
func Stats(ctx context.Context, db *sql.DB) ([]byte, error) {
	rows, err := db.QueryContext(ctx, `select s.name + '.' + t.name,
		sum(case when p.index_id in (0,1) then p.row_count else 0 end),
		sum(case when p.index_id in (0,1) then p.used_page_count else 0 end) * 8,
		sum(case when p.index_id > 1 then p.used_page_count else 0 end) * 8
		from sys.tables t join sys.schemas s on s.schema_id=t.schema_id join sys.dm_db_partition_stats p on p.object_id=t.object_id
		where t.is_ms_shipped=0 group by s.name, t.name order by s.name, t.name`)
	if err != nil {
		return nil, fmt.Errorf("stats (needs VIEW DATABASE STATE): %w", err)
	}
	defer rows.Close()
	type ts struct {
		Table   string `json:"table"`
		Rows    int64  `json:"rows"`
		DataKB  int64  `json:"data_kb"`
		IndexKB int64  `json:"index_kb"`
	}
	out := struct {
		Source string `json:"source"`
		Tables []ts   `json:"tables"`
	}{Source: "db-migrate live extraction (sys.dm_db_partition_stats)", Tables: []ts{}}
	for rows.Next() {
		var t ts
		if err := rows.Scan(&t.Table, &t.Rows, &t.DataKB, &t.IndexKB); err != nil {
			return nil, err
		}
		out.Tables = append(out.Tables, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.MarshalIndent(out, "", "  ")
}
