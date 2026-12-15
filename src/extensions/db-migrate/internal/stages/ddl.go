package stages

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/rules"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tsql"
)

// Namer renders identifiers per the run context's naming policy.
type Namer struct{ Preserve bool }

var plainIdent = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

var reserved = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`all analyse analyze and any array as asc asymmetric both case cast check collate column
		constraint create current_catalog current_date current_role current_time current_timestamp current_user default
		deferrable desc distinct do else end except false fetch for foreign from grant group having in initially
		intersect into lateral leading limit localtime localtimestamp not null offset on only or order placing primary
		references returning select session_user some symmetric system_user table then to trailing true union unique
		user using variadic when where window with`) {
		reserved[w] = true
	}
}

func (n Namer) Ident(s string) string {
	if n.Preserve {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	l := strings.ToLower(s)
	if plainIdent.MatchString(l) && !reserved[l] {
		return l
	}
	return `"` + strings.ReplaceAll(l, `"`, `""`) + `"`
}

// raw is an identifier as the target stores it, unquoted: what Ident names, for a function that
// takes a name as a value.
func (n Namer) raw(s string) string {
	if n.Preserve {
		return s
	}
	return strings.ToLower(s)
}

func (n Namer) Name(nm model.Name) string { return n.Ident(nm.Schema) + "." + n.Ident(nm.Object) }

// Resolver supplies rules for signatures during DDL generation.
type Resolver interface {
	Rule(sig string) *rules.Rule
}

// DDLOptions carry policy into DDL generation.
type DDLOptions struct {
	Namer           Namer
	CollationPolicy string
}

// DDLResult is the deterministic table-level translation of a schema.
type DDLResult struct {
	Prelude     []string
	Tables      []string // CREATE SCHEMA/TABLE statements in FK-safe order
	Constraints []string // foreign keys
	Indexes     []string
	Problems    []string // constructs that could not be translated deterministically
	// Missing says which of the problems are a construct with no rule: the problem's text, then
	// the signature. Such a problem is the construct's to settle (an agent's rule, or a review),
	// not a second thing to decide.
	Missing   map[string]string
	RulesUsed map[string]string
}

// GenerateDDL translates tables, constraints and indexes using map rules.
func GenerateDDL(s *model.Schema, res Resolver, opt DDLOptions) DDLResult {
	out := DDLResult{RulesUsed: map[string]string{}, Missing: map[string]string{}}
	n := opt.Namer
	missed := "" // the last signature looked up that has no rule
	use := func(sig string) *rules.Rule {
		r := res.Rule(sig)
		if r != nil {
			out.RulesUsed[sig] = fmt.Sprintf("%s v%d (%s)", r.Scope, r.Version, r.Source)
			out.Prelude = append(out.Prelude, r.Prelude...)
		} else {
			missed = sig
		}
		return r
	}
	// problem records one. cause is the signature that had no rule while the failing piece was
	// translated ("" when the piece failed for another reason): a translation stops at the first
	// rule it lacks, so that rule is why.
	problem := func(text, cause string) {
		out.Problems = append(out.Problems, text)
		if cause != "" {
			out.Missing[text] = cause
		}
	}
	schemas := map[string]bool{}
	for _, t := range s.Tables {
		schemas[t.Name.Schema] = true
	}
	for _, sc := range s.Schemas {
		schemas[sc] = true
	}
	var names []string
	for sc := range schemas {
		names = append(names, sc)
	}
	sort.Strings(names)
	for _, sc := range names {
		if !strings.EqualFold(sc, "public") {
			out.Tables = append(out.Tables, "CREATE SCHEMA IF NOT EXISTS "+n.Ident(sc)+";")
		}
	}

	ciUsed := false
	for _, t := range s.Tables {
		var cols []string
		bits := map[string]bool{}
		for _, c := range t.Columns {
			if c.Type.Name == "bit" {
				bits[strings.ToLower(c.Name)] = true
			}
		}
		ex := exprCtx{table: t, namer: n, rule: use, bits: bits}
		for _, c := range t.Columns {
			var b strings.Builder
			b.WriteString("  " + n.Ident(c.Name) + " ")
			if c.Computed != "" {
				use("sqlserver:feature:computed_column")
				missed = ""
				expr, err := ex.translate(c.Computed)
				cause := missed
				typ := computedType(t, c.Computed, ex)
				if err != nil {
					problem(fmt.Sprintf("%s.%s: computed column %q: %v", t.Name, c.Name, c.Computed, err), cause)
					b.WriteString(typ + " /* TODO computed: " + strings.ReplaceAll(c.Computed, "*/", "") + " */")
				} else {
					b.WriteString(typ + " GENERATED ALWAYS AS (" + expr + ") STORED")
				}
				cols = append(cols, b.String())
				continue
			}
			missed = ""
			pgType, err := columnType(c.Type, s, use)
			if err != nil {
				problem(fmt.Sprintf("%s.%s: %v", t.Name, c.Name, err), missed)
				pgType = "text /* TODO: " + c.Type.String() + " */"
			}
			ci := strings.Contains(strings.ToUpper(c.Collation), "_CI_")
			if ci {
				use("sqlserver:feature:ci_collation")
				switch opt.CollationPolicy {
				case "citext":
					pgType, ciUsed = "citext", true
					out.Prelude = append(out.Prelude, "CREATE EXTENSION IF NOT EXISTS citext;")
				case "icu_nondeterministic":
					out.Prelude = append(out.Prelude, "CREATE COLLATION IF NOT EXISTS ci (provider = icu, locale = 'und-u-ks-level2', deterministic = false);")
				}
			}
			b.WriteString(pgType)
			if ci && opt.CollationPolicy == "icu_nondeterministic" {
				b.WriteString(" COLLATE ci")
			}
			if c.Identity != nil {
				use("sqlserver:feature:identity")
				fmt.Fprintf(&b, " GENERATED BY DEFAULT AS IDENTITY (START WITH %s INCREMENT BY %s)", c.Identity.Seed, c.Identity.Increment)
			}
			if !c.Nullable {
				b.WriteString(" NOT NULL")
			}
			if c.Default != "" {
				missed = ""
				d, err := ex.translateDefault(c)
				if err != nil {
					problem(fmt.Sprintf("%s.%s: default %s: %v", t.Name, c.Name, c.Default, err), missed)
				} else {
					b.WriteString(" DEFAULT " + d)
				}
			}
			if ci && opt.CollationPolicy != "citext" && opt.CollationPolicy != "icu_nondeterministic" {
				b.WriteString(" /* case-insensitive in SQL Server (" + c.Collation + "); collation_policy=preserve_case */")
			}
			cols = append(cols, b.String())
		}
		for _, c := range t.Constraints {
			switch c.Kind {
			case model.PrimaryKey:
				cols = append(cols, fmt.Sprintf("  %sPRIMARY KEY (%s)", consPrefix(n, c.Name), n.list(c.Columns)))
			case model.Unique:
				cols = append(cols, fmt.Sprintf("  %sUNIQUE (%s)", consPrefix(n, c.Name), n.list(c.Columns)))
			case model.Check:
				missed = ""
				expr, err := ex.translate(StripParens(c.Expr))
				if err != nil {
					problem(fmt.Sprintf("%s: check %s: %v", t.Name, c.Name, err), missed)
					continue
				}
				cols = append(cols, fmt.Sprintf("  %sCHECK (%s)", consPrefix(n, c.Name), expr))
			case model.ForeignKey:
				fk := fmt.Sprintf("ALTER TABLE %s ADD %sFOREIGN KEY (%s) REFERENCES %s",
					n.Name(t.Name), consPrefix(n, c.Name), n.list(c.Columns), n.Name(c.RefTable))
				if len(c.RefColumns) > 0 {
					fk += " (" + n.list(c.RefColumns) + ")"
				}
				if c.OnDelete != "" {
					fk += " ON DELETE " + c.OnDelete
				}
				out.Constraints = append(out.Constraints, fk+";")
			}
		}
		out.Tables = append(out.Tables, fmt.Sprintf("CREATE TABLE %s (\n%s\n);", n.Name(t.Name), strings.Join(cols, ",\n")))
	}
	_ = ciUsed
	for _, ix := range s.Indexes {
		t := s.Table(ix.Table)
		var cols []string
		for _, c := range ix.Columns {
			col := n.Ident(c.Name)
			if c.Desc {
				col += " DESC"
			}
			cols = append(cols, col)
		}
		stmt := "CREATE "
		if ix.Unique {
			stmt += "UNIQUE "
		}
		stmt += fmt.Sprintf("INDEX %s ON %s (%s)", n.Ident(ix.Name), n.Name(ix.Table), strings.Join(cols, ", "))
		if len(ix.Include) > 0 {
			stmt += " INCLUDE (" + n.list(ix.Include) + ")"
		}
		if ix.Where != "" && t != nil {
			use("sqlserver:feature:filtered_index")
			bits := map[string]bool{}
			for _, c := range t.Columns {
				if c.Type.Name == "bit" {
					bits[strings.ToLower(c.Name)] = true
				}
			}
			ex := exprCtx{table: t, namer: n, rule: use, bits: bits}
			missed = ""
			w, err := ex.translate(ix.Where)
			if err != nil {
				problem(fmt.Sprintf("index %s: where %s: %v", ix.Name, ix.Where, err), missed)
			} else {
				stmt += " WHERE " + w
			}
		}
		out.Indexes = append(out.Indexes, stmt+";")
	}
	out.Prelude = dedupe(out.Prelude)
	return out
}

func (n Namer) list(cols []string) string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = n.Ident(c)
	}
	return strings.Join(out, ", ")
}

// consPrefix is "CONSTRAINT name " for a named constraint, and "" for an unnamed one, which
// Postgres then names itself.
func consPrefix(n Namer, name string) string {
	if name == "" {
		return ""
	}
	return "CONSTRAINT " + n.Ident(name) + " "
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// columnType maps a SQL Server type through its rule. An alias type resolves to its base type, once
// (CREATE TYPE app.date FROM date is legal, and its base is the built-in date). An alias matches only
// by its schema-qualified name, as SQL Server resolves an unqualified type name to a built-in first;
// an unqualified name that is no built-in falls back to the dbo alias of that name.
func columnType(t model.DataType, s *model.Schema, use func(string) *rules.Rule) (string, error) {
	alias := func(name string) *model.AliasType {
		for i, a := range s.AliasTypes {
			if strings.EqualFold(a.Name.String(), name) {
				return &s.AliasTypes[i]
			}
		}
		return nil
	}
	if strings.Contains(t.Name, ".") {
		if a := alias(t.Name); a != nil {
			t = a.Base
		}
	} else if r := use("sqlserver:type:" + t.Name); r == nil {
		if a := alias("dbo." + t.Name); a != nil {
			t = a.Base
		}
	}
	r := use("sqlserver:type:" + t.Name)
	if r == nil || r.PG == "" {
		return "", fmt.Errorf("no type rule for %s", t.Name)
	}
	return r.RenderType(t.Args), nil
}

// computedType infers a computed column's type from the first column it
// references (SQL Server does not declare it).
func computedType(t *model.Table, expr string, ex exprCtx) string {
	for _, tok := range tsql.Lex(expr) {
		if tok.Kind == tsql.Ident || tok.Kind == tsql.Word {
			if c := t.Column(tok.Text); c != nil && c.Computed == "" {
				if r := ex.rule("sqlserver:type:" + c.Type.Name); r != nil && r.PG != "" {
					return r.RenderType(c.Type.Args)
				}
			}
		}
	}
	return "numeric"
}

type exprCtx struct {
	table *model.Table
	namer Namer
	rule  func(string) *rules.Rule
	bits  map[string]bool
}

// translateDefault renders a column default, mapping bit literals to booleans.
func (e exprCtx) translateDefault(c model.Column) (string, error) {
	inner := StripParens(c.Default)
	if c.Type.Name == "bit" && (inner == "1" || inner == "0") {
		return map[string]string{"1": "true", "0": "false"}[inner], nil
	}
	return e.translate(inner)
}

// StripParens removes balanced outer parentheses: ((0)) → 0.
func StripParens(expr string) string {
	s := strings.TrimSpace(expr)
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth, wraps := 0, true
		for i, ch := range s {
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 && i != len(s)-1 {
					wraps = false
					break
				}
			}
		}
		if !wraps {
			break
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// translate rewrites a T-SQL scalar expression (defaults, checks, computed
// columns, filtered-index predicates) using function map rules.
func (e exprCtx) translate(expr string) (string, error) {
	toks := tsql.Lex(expr)
	s, err := e.render(toks)
	if err != nil {
		return "", err
	}
	return s, nil
}

func (e exprCtx) render(toks []tsql.Token) (string, error) {
	var parts []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case (t.Kind == tsql.Word || t.Kind == tsql.Ident) && i+1 < len(toks) && toks[i+1].IsPunct("(") && t.Kind == tsql.Word && (i == 0 || !toks[i-1].IsPunct(".")):
			name := strings.ToLower(t.Text)
			end := matchParen(toks, i+1)
			if end < 0 {
				return "", fmt.Errorf("unbalanced call to %s", t.Text)
			}
			var args []string
			for _, a := range splitArgs(toks[i+2 : end]) {
				r, err := e.render(a)
				if err != nil {
					return "", err
				}
				args = append(args, r)
			}
			if tsql.MappedFuncs[name] {
				r := e.rule("sqlserver:fn:" + name)
				if r == nil || r.PG == "" {
					return "", fmt.Errorf("no expression rule for %s()", strings.ToUpper(name))
				}
				parts = append(parts, r.RenderCall(args))
			} else {
				parts = append(parts, name+"("+strings.Join(args, ", ")+")")
			}
			i = end
		case t.Kind == tsql.Punct && t.Text == "." && i+2 < len(toks) && toks[i+2].IsPunct("("):
			return "", fmt.Errorf("method call .%s() needs a manual or learned rewrite", toks[i+1].Text)
		case t.Kind == tsql.Ident || t.Kind == tsql.Word:
			if e.table != nil && e.table.Column(t.Text) != nil {
				col := e.namer.Ident(t.Text)
				// bit column compared to 1/0 → boolean
				if e.bits[strings.ToLower(t.Text)] {
					if lit, skip := bitCompare(toks, i); skip > 0 {
						parts = append(parts, col, "=", lit)
						i += skip
						continue
					}
				}
				parts = append(parts, col)
			} else {
				parts = append(parts, t.Text)
			}
		case t.Kind == tsql.String:
			parts = append(parts, strings.TrimPrefix(strings.TrimPrefix(t.Text, "N"), "n"))
		default:
			parts = append(parts, t.Text)
		}
	}
	return joinTokens(parts), nil
}

// bitCompare matches `= 1`, `= (1)`, `= 0`, `= (0)` after a bit column.
func bitCompare(toks []tsql.Token, i int) (string, int) {
	if i+2 < len(toks) && toks[i+1].IsPunct("=") {
		if toks[i+2].Kind == tsql.Number && (toks[i+2].Text == "1" || toks[i+2].Text == "0") {
			return map[string]string{"1": "true", "0": "false"}[toks[i+2].Text], 2
		}
		if i+4 < len(toks) && toks[i+2].IsPunct("(") && toks[i+3].Kind == tsql.Number && toks[i+4].IsPunct(")") &&
			(toks[i+3].Text == "1" || toks[i+3].Text == "0") {
			return map[string]string{"1": "true", "0": "false"}[toks[i+3].Text], 4
		}
	}
	return "", 0
}

func matchParen(toks []tsql.Token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		if toks[i].IsPunct("(") {
			depth++
		} else if toks[i].IsPunct(")") {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitArgs(toks []tsql.Token) [][]tsql.Token {
	var out [][]tsql.Token
	depth, start := 0, 0
	for i, t := range toks {
		switch {
		case t.IsPunct("("):
			depth++
		case t.IsPunct(")"):
			depth--
		case t.IsPunct(",") && depth == 0:
			out = append(out, toks[start:i])
			start = i + 1
		}
	}
	if start < len(toks) {
		out = append(out, toks[start:])
	}
	return out
}

func joinTokens(parts []string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			prev := parts[i-1]
			if prev != "(" && p != ")" && p != "," && p != "." && prev != "." {
				b.WriteByte(' ')
			}
		}
		b.WriteString(p)
	}
	return b.String()
}
