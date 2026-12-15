package source

import (
	"context"
	"database/sql"
	"fmt"
	"math/big"
	"strings"
)

// Sample is one source value for a round-trip test: Literal is the value as text a PostgreSQL type's
// input function should accept, Probe is what the value means, computed on the source side
// (epoch milliseconds for temporal types, the exact decimal for numbers, the text for strings).
// A translated type passes when inserting Literal and reading it back gives the same Probe.
type Sample struct {
	Literal string `json:"literal"`
	Probe   string `json:"probe"`
}

// Family groups SQL Server types by how a round trip is compared.
func Family(typ string) string {
	switch strings.ToLower(typ) {
	case "datetimeoffset", "datetime", "datetime2", "smalldatetime", "date":
		return "temporal"
	case "time":
		return "time"
	case "tinyint", "smallint", "int", "bigint", "decimal", "numeric", "money", "smallmoney", "float", "real":
		return "number"
	case "bit":
		return "bool"
	case "uniqueidentifier":
		return "uuid"
	case "binary", "varbinary", "image", "rowversion", "timestamp":
		return "bytes"
	}
	return "text"
}

// sourceExprs returns the SQL Server expressions for the literal and the probe of column c.
func sourceExprs(typ, c string) (lit, probe string) {
	switch Family(typ) {
	case "temporal":
		style := "126"
		if strings.EqualFold(typ, "datetimeoffset") {
			style = "127"
		}
		lit = "convert(varchar(40), " + c + ", " + style + ")"
		if strings.EqualFold(typ, "datetimeoffset") {
			probe = "cast(datediff_big(millisecond, cast('1970-01-01T00:00:00+00:00' as datetimeoffset), " + c + ") as varchar(40))"
		} else {
			probe = "cast(datediff_big(millisecond, cast('1970-01-01' as datetime2), cast(" + c + " as datetime2)) as varchar(40))"
		}
	case "time":
		// style 121 is hh:mi:ss.nnnnnnn, which Postgres reads, at full precision (114 is hh:mi:ss:mmm)
		lit = "convert(varchar(16), " + c + ", 121)"
		probe = "cast(datediff_big(millisecond, cast('00:00' as time), " + c + ") as varchar(40))"
	case "number":
		if strings.EqualFold(typ, "money") || strings.EqualFold(typ, "smallmoney") {
			lit = "convert(varchar(60), " + c + ", 2)"
		} else if strings.EqualFold(typ, "float") || strings.EqualFold(typ, "real") {
			lit = "convert(varchar(60), " + c + ", 3)"
		} else {
			lit = "convert(varchar(60), " + c + ")"
		}
		probe = lit
	case "bool":
		lit = "cast(" + c + " as varchar(1))"
		probe = lit
	case "uuid":
		lit = "lower(convert(varchar(36), " + c + "))"
		probe = lit
	case "bytes":
		lit = "'\\x' + lower(convert(varchar(max), " + c + ", 2))"
		probe = "lower(convert(varchar(max), " + c + ", 2))"
	default:
		lit = "cast(" + c + " as nvarchar(max))"
		probe = lit
	}
	return lit, probe
}

// PGProbe is the PostgreSQL expression for the probe of value v read back from a column, for the
// SQL Server family of the source type.
func PGProbe(typ, v string) string {
	switch Family(typ) {
	case "temporal":
		return "round(extract(epoch from " + v + ") * 1000)::bigint::text"
	case "time":
		return "round(extract(epoch from " + v + ") * 1000)::bigint::text"
	case "number":
		return v + "::numeric::text"
	case "bool":
		return "case when " + v + "::text in ('1','true','t') then '1' else '0' end"
	case "uuid":
		return "lower(" + v + "::text)"
	case "bytes":
		return "encode(" + v + "::bytea, 'hex')"
	}
	return v + "::text"
}

// Same compares two probes of a family (numbers by value, text ignoring trailing pad).
func Same(typ, a, b string) bool {
	switch Family(typ) {
	case "number":
		x, ok1 := new(big.Rat).SetString(strings.TrimSpace(a))
		y, ok2 := new(big.Rat).SetString(strings.TrimSpace(b))
		if ok1 && ok2 {
			if strings.EqualFold(Family(typ), "number") && (strings.Contains(a, "e") || strings.Contains(a, "E")) {
				fx, _ := x.Float64()
				fy, _ := y.Float64()
				return fx == fy || (fx != 0 && abs((fx-fy)/fx) < 1e-12)
			}
			return x.Cmp(y) == 0
		}
	case "text":
		return strings.TrimRight(a, " ") == strings.TrimRight(b, " ")
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// Samples reads up to n distinct values of every column of type typ in the database (the min and
// max of each, then a spread), as round-trip samples. It reads values, never whole rows.
func Samples(ctx context.Context, db *sql.DB, typ string, n int) ([]Sample, error) {
	cols, err := db.QueryContext(ctx, `select s.name, t.name, c.name from sys.columns c join sys.tables t on t.object_id=c.object_id
		join sys.schemas s on s.schema_id=t.schema_id join sys.types ty on ty.user_type_id=c.user_type_id
		where ty.name=@p1 and t.is_ms_shipped=0 and c.is_computed=0 order by t.object_id, c.column_id`, typ)
	if err != nil {
		return nil, err
	}
	type col struct{ schema, table, name string }
	var list []col
	for cols.Next() {
		var c col
		if err := cols.Scan(&c.schema, &c.table, &c.name); err != nil {
			cols.Close()
			return nil, err
		}
		list = append(list, c)
	}
	cols.Close()
	if err := cols.Err(); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Sample
	for _, c := range list {
		ref := Quote(c.name)
		from := Quote(c.schema) + "." + Quote(c.table)
		query := samplesQuery(typ, from, ref, n)
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return nil, fmt.Errorf("samples of %s.%s: %w", from, ref, err)
		}
		for rows.Next() {
			var s Sample
			if err := rows.Scan(&s.Literal, &s.Probe); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[s.Literal] {
				seen[s.Literal] = true
				out = append(out, s)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("samples of %s.%s: %w", from, ref, err)
		}
		if len(out) >= n {
			break
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out, nil
}

// orderable says whether SQL Server can compare values of typ, so min, max, group by and checksum
// work on them. LOB, xml and spatial types can't be compared.
func orderable(typ string) bool {
	switch strings.ToLower(typ) {
	case "xml", "text", "ntext", "image", "geography", "geometry":
		return false
	}
	return true
}

// samplesQuery is the query for up to n samples of column ref of table from: the column's min and
// max, then a spread of distinct values. A type that can't be compared gets the first n values;
// bit has no min or max, so it gets the spread only.
func samplesQuery(typ, from, ref string, n int) string {
	lit, probe := sourceExprs(typ, ref)
	lit, probe = strings.ReplaceAll(lit, ref, "v"), strings.ReplaceAll(probe, ref, "v")
	var inner string
	switch {
	case !orderable(typ):
		inner = fmt.Sprintf("select top (%d) %s v from %s where %s is not null", n, ref, from, ref)
	default:
		// The ordered branch is a derived table of its own: a trailing ORDER BY would bind to the
		// whole UNION ALL, which SQL Server refuses.
		inner = fmt.Sprintf("select v from (select top (%d) %s v from %s where %s is not null group by %s order by checksum(%s)) x",
			n, ref, from, ref, ref, ref)
		if !strings.EqualFold(typ, "bit") {
			inner = fmt.Sprintf("select min(%s) v from %s union all select max(%s) from %s union all ", ref, from, ref, from) + inner
		}
	}
	return fmt.Sprintf("select top (%d) %s, %s from (%s) s(v) where v is not null", n, lit, probe, inner)
}
