package tsql

import (
	"fmt"
	"strings"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
)

// Parse extracts a schema model from an SSMS-style export.
func Parse(script string) *model.Schema {
	s := &model.Schema{}
	for _, batch := range SplitBatches(script) {
		p := &parser{src: batch, toks: Lex(batch)}
		if len(p.toks) == 0 {
			continue
		}
		if err := p.statement(s); err != nil {
			s.Unparsed = append(s.Unparsed, model.Unparsed{Text: strings.TrimSpace(batch), Reason: err.Error()})
		}
	}
	return s
}

type parser struct {
	src  string
	toks []Token
	pos  int
}

func (p *parser) eof() bool { return p.pos >= len(p.toks) }

func (p *parser) peek(k int) Token {
	if p.pos+k < len(p.toks) {
		return p.toks[p.pos+k]
	}
	return Token{Kind: Punct, Text: ""}
}

func (p *parser) next() Token {
	t := p.peek(0)
	p.pos++
	return t
}

func (p *parser) accept(kws ...string) bool {
	for i, kw := range kws {
		if !p.peek(i).Is(kw) {
			return false
		}
	}
	p.pos += len(kws)
	return true
}

func (p *parser) acceptPunct(s string) bool {
	if p.peek(0).IsPunct(s) {
		p.pos++
		return true
	}
	return false
}

// name reads a dotted name of up to four parts.
func (p *parser) nameParts() []string {
	var parts []string
	for {
		t := p.peek(0)
		if t.Kind != Word && t.Kind != Ident {
			break
		}
		parts = append(parts, t.Text)
		p.pos++
		if !p.peek(0).IsPunct(".") {
			break
		}
		p.pos++
	}
	return parts
}

func toName(parts []string) model.Name {
	switch len(parts) {
	case 0:
		return model.Name{}
	case 1:
		return model.Name{Schema: "dbo", Object: parts[0]}
	default:
		return model.Name{Schema: parts[len(parts)-2], Object: parts[len(parts)-1]}
	}
}

// group consumes a balanced (...) group and returns the token range inside it.
func (p *parser) group() (int, int, error) {
	if !p.acceptPunct("(") {
		return 0, 0, fmt.Errorf("expected ( near %q", p.peek(0).Text)
	}
	start, depth := p.pos, 1
	for !p.eof() {
		t := p.next()
		if t.IsPunct("(") {
			depth++
		} else if t.IsPunct(")") {
			depth--
			if depth == 0 {
				return start, p.pos - 1, nil
			}
		}
	}
	return 0, 0, fmt.Errorf("unbalanced parentheses")
}

// text returns the source text covering tokens [from, to).
func (p *parser) text(from, to int) string {
	if from >= to || from >= len(p.toks) {
		return ""
	}
	start, end := p.toks[from].Start, p.toks[to-1].End
	if end > len(p.src) {
		end = len(p.src)
	}
	if start > end {
		return ""
	}
	return strings.TrimSpace(p.src[start:end])
}

// splitTop splits tokens [from, to) on top-level commas.
func (p *parser) splitTop(from, to int) [][2]int {
	var parts [][2]int
	depth, start := 0, from
	for i := from; i < to; i++ {
		t := p.toks[i]
		switch {
		case t.IsPunct("("):
			depth++
		case t.IsPunct(")"):
			depth--
		case t.IsPunct(",") && depth == 0:
			parts = append(parts, [2]int{start, i})
			start = i + 1
		}
	}
	if start < to {
		parts = append(parts, [2]int{start, to})
	}
	return parts
}

func (p *parser) statement(s *model.Schema) error {
	t := p.peek(0)
	switch {
	case t.Is("USE"):
		p.next()
		if n := p.nameParts(); len(n) > 0 {
			s.Database = n[0]
		}
		return nil
	case t.Is("SET"), t.Is("PRINT"):
		return nil
	case t.Is("EXEC") || t.Is("EXECUTE"):
		// sys.sp_addextendedproperty and friends: metadata only.
		if strings.Contains(strings.ToLower(p.src), "sp_addextendedproperty") {
			return nil
		}
		return fmt.Errorf("top-level EXEC is not part of a schema export")
	case t.Is("CREATE"):
		p.next()
		p.accept("OR", "ALTER")
		return p.create(s)
	case t.Is("ALTER") && p.peek(1).Is("TABLE"):
		p.pos += 2
		return p.alterTable(s)
	}
	return fmt.Errorf("unrecognized statement starting with %q", t.Text)
}

func (p *parser) create(s *model.Schema) error {
	t := p.peek(0)
	switch {
	case t.Is("TABLE"):
		p.next()
		return p.createTable(s)
	case t.Is("UNIQUE"), t.Is("CLUSTERED"), t.Is("NONCLUSTERED"), t.Is("INDEX"):
		return p.createIndex(s)
	case t.Is("VIEW"), t.Is("PROC"), t.Is("PROCEDURE"), t.Is("FUNCTION"), t.Is("TRIGGER"):
		return p.createCode(s)
	case t.Is("SCHEMA"):
		p.next()
		if n := p.nameParts(); len(n) > 0 {
			s.Schemas = append(s.Schemas, n[0])
		}
		return nil
	case t.Is("TYPE"):
		p.next()
		name := toName(p.nameParts())
		if !p.accept("FROM") {
			return fmt.Errorf("CREATE TYPE %s: only alias types (FROM base) are supported", name)
		}
		dt, err := p.dataType()
		if err != nil {
			return err
		}
		s.AliasTypes = append(s.AliasTypes, model.AliasType{Name: name, Base: dt})
		return nil
	case t.Is("ASSEMBLY"):
		p.next()
		if n := p.nameParts(); len(n) > 0 {
			s.Assemblies = append(s.Assemblies, n[0])
		}
		return nil
	case t.Is("SYNONYM"):
		p.next()
		name := toName(p.nameParts())
		if !p.accept("FOR") {
			return fmt.Errorf("CREATE SYNONYM without FOR")
		}
		start := p.pos
		parts := p.nameParts()
		s.Synonyms = append(s.Synonyms, model.Synonym{Name: name, Target: p.text(start, p.pos), Parts: len(parts)})
		return nil
	}
	return fmt.Errorf("unsupported CREATE %s", t.Text)
}

// dataType reads a type name with optional (args).
func (p *parser) dataType() (model.DataType, error) {
	parts := p.nameParts()
	if len(parts) == 0 {
		return model.DataType{}, fmt.Errorf("expected a data type near %q", p.peek(0).Text)
	}
	dt := model.DataType{Name: strings.ToLower(parts[len(parts)-1])}
	if len(parts) > 1 && !strings.EqualFold(parts[0], "sys") {
		// schema-qualified user type: keep the qualified name
		dt.Name = strings.ToLower(strings.Join(parts, "."))
	}
	if p.peek(0).IsPunct("(") {
		from, to, err := p.group()
		if err != nil {
			return dt, err
		}
		for _, r := range p.splitTop(from, to) {
			dt.Args = append(dt.Args, strings.ToLower(p.text(r[0], r[1])))
		}
	}
	return dt, nil
}

func (p *parser) createTable(s *model.Schema) error {
	tbl := &model.Table{Name: toName(p.nameParts())}
	from, to, err := p.group()
	if err != nil {
		return err
	}
	for _, r := range p.splitTop(from, to) {
		sub := &parser{src: p.src, toks: p.toks[:r[1]], pos: r[0]}
		if err := sub.tableElement(tbl); err != nil {
			return fmt.Errorf("table %s: %w", tbl.Name, err)
		}
	}
	s.Tables = append(s.Tables, tbl)
	return nil
}

func (p *parser) tableElement(tbl *model.Table) error {
	t := p.peek(0)
	if t.Is("CONSTRAINT") || t.Is("PRIMARY") || t.Is("UNIQUE") || t.Is("FOREIGN") || t.Is("CHECK") {
		c, err := p.constraint()
		if err != nil {
			return err
		}
		tbl.Constraints = append(tbl.Constraints, c)
		return nil
	}
	col := model.Column{Name: p.next().Text, Nullable: true}
	if p.accept("AS") {
		start := p.pos
		if p.peek(0).IsPunct("(") {
			from, to, err := p.group()
			if err != nil {
				return err
			}
			col.Computed = p.text(from, to)
		} else {
			for !p.eof() && !p.peek(0).Is("PERSISTED") {
				p.next()
			}
			col.Computed = p.text(start, p.pos)
		}
		col.Persisted = p.accept("PERSISTED")
		tbl.Columns = append(tbl.Columns, col)
		return nil
	}
	dt, err := p.dataType()
	if err != nil {
		return err
	}
	col.Type = dt
	for !p.eof() {
		switch {
		case p.accept("IDENTITY"):
			col.Identity = &model.Identity{Seed: "1", Increment: "1"}
			if p.peek(0).IsPunct("(") {
				from, to, err := p.group()
				if err != nil {
					return err
				}
				if args := p.splitTop(from, to); len(args) == 2 {
					col.Identity.Seed = p.text(args[0][0], args[0][1])
					col.Identity.Increment = p.text(args[1][0], args[1][1])
				}
			}
		case p.accept("NOT", "NULL"):
			col.Nullable = false
		case p.accept("NULL"):
			col.Nullable = true
		case p.accept("COLLATE"):
			col.Collation = p.next().Text
		case p.peek(0).Is("CONSTRAINT") || p.peek(0).Is("DEFAULT") || p.peek(0).Is("PRIMARY") ||
			p.peek(0).Is("UNIQUE") || p.peek(0).Is("CHECK") || p.peek(0).Is("FOREIGN") || p.peek(0).Is("REFERENCES"):
			c, err := p.columnConstraint(&col)
			if err != nil {
				return err
			}
			if c != nil {
				tbl.Constraints = append(tbl.Constraints, *c)
			}
		case p.peek(0).IsPunct("("):
			// WITH (...) options on an inline key
			if _, _, err := p.group(); err != nil {
				return err
			}
		default:
			// ROWGUIDCOL, SPARSE, FILESTREAM, NOT FOR REPLICATION, ... carry no schema meaning here.
			p.next()
		}
	}
	tbl.Columns = append(tbl.Columns, col)
	return nil
}

// columnConstraint reads one inline constraint on col: [CONSTRAINT name] then DEFAULT, PRIMARY KEY,
// UNIQUE, CHECK or [FOREIGN KEY] REFERENCES. A default sets col.Default and returns no constraint.
// It stops after the constraint, so the column's other options still follow.
func (p *parser) columnConstraint(col *model.Column) (*model.Constraint, error) {
	c := model.Constraint{Columns: []string{col.Name}}
	if p.accept("CONSTRAINT") {
		c.Name = p.next().Text
	}
	switch {
	case p.accept("DEFAULT"):
		expr, err := p.defaultExpr()
		if err != nil {
			return nil, err
		}
		col.Default = expr
		return nil, nil
	case p.accept("PRIMARY", "KEY"):
		c.Kind = model.PrimaryKey
	case p.accept("UNIQUE"):
		c.Kind = model.Unique
	case p.accept("CHECK"):
		c.Kind, c.Columns = model.Check, nil
		from, to, err := p.group()
		if err != nil {
			return nil, err
		}
		c.Expr = p.text(from, to)
		return &c, nil
	case p.accept("FOREIGN", "KEY"), p.peek(0).Is("REFERENCES"):
		c.Kind = model.ForeignKey
		if p.peek(0).IsPunct("(") {
			if _, err := p.columnList(); err != nil {
				return nil, err
			}
		}
		if !p.accept("REFERENCES") {
			return nil, fmt.Errorf("FOREIGN KEY %s without REFERENCES", c.Name)
		}
		c.RefTable = toName(p.nameParts())
		if p.peek(0).IsPunct("(") {
			cols, err := p.columnList()
			if err != nil {
				return nil, err
			}
			c.RefColumns = cols
		}
		for p.peek(0).Is("ON") && (p.peek(1).Is("DELETE") || p.peek(1).Is("UPDATE")) {
			p.pos++
			if p.accept("DELETE") {
				c.OnDelete = p.refAction()
			} else {
				p.next()
				p.refAction()
			}
		}
		return &c, nil
	default:
		return nil, fmt.Errorf("unsupported constraint near %q", p.peek(0).Text)
	}
	p.accept("CLUSTERED")
	p.accept("NONCLUSTERED")
	return &c, nil
}

// refAction reads a referential action: NO ACTION, CASCADE, SET NULL or SET DEFAULT.
func (p *parser) refAction() string {
	switch {
	case p.accept("NO", "ACTION"):
		return "NO ACTION"
	case p.accept("SET", "NULL"):
		return "SET NULL"
	case p.accept("SET", "DEFAULT"):
		return "SET DEFAULT"
	}
	return strings.ToUpper(p.next().Text)
}

// defaultStop are the words that end an unparenthesised default: the column's next option.
var defaultStop = map[string]bool{
	"NOT": true, "NULL": true, "CONSTRAINT": true, "PRIMARY": true, "UNIQUE": true, "CHECK": true,
	"FOREIGN": true, "REFERENCES": true, "IDENTITY": true, "COLLATE": true, "ROWGUIDCOL": true,
	"SPARSE": true, "FILESTREAM": true, "FOR": true, "WITH": true,
}

// defaultExpr reads the value after DEFAULT: a (...) group, or the tokens up to the next column
// option, as in DEFAULT 0 NOT NULL.
func (p *parser) defaultExpr() (string, error) {
	if p.peek(0).IsPunct("(") {
		from, to, err := p.group()
		if err != nil {
			return "", err
		}
		return p.text(from-1, to+1), nil
	}
	start := p.pos
	for !p.eof() && !(p.pos > start && defaultStop[p.peek(0).Upper()]) {
		if p.peek(0).IsPunct("(") {
			if _, _, err := p.group(); err != nil {
				return "", err
			}
			continue
		}
		p.next()
	}
	if p.pos == start {
		return "", fmt.Errorf("DEFAULT without a value")
	}
	return p.text(start, p.pos), nil
}

func (p *parser) constraint() (model.Constraint, error) {
	var c model.Constraint
	if p.accept("CONSTRAINT") {
		c.Name = p.next().Text
	}
	switch {
	case p.accept("PRIMARY", "KEY"):
		c.Kind = model.PrimaryKey
	case p.accept("UNIQUE"):
		c.Kind = model.Unique
	case p.accept("FOREIGN", "KEY"):
		c.Kind = model.ForeignKey
	case p.accept("CHECK"):
		c.Kind = model.Check
		from, to, err := p.group()
		if err != nil {
			return c, err
		}
		c.Expr = p.text(from, to)
		return c, nil
	case p.peek(0).Is("DEFAULT"):
		return c, errDefaultConstraint
	default:
		return c, fmt.Errorf("unsupported constraint near %q", p.peek(0).Text)
	}
	p.accept("CLUSTERED")
	p.accept("NONCLUSTERED")
	if p.peek(0).IsPunct("(") {
		cols, err := p.columnList()
		if err != nil {
			return c, err
		}
		c.Columns = cols
	}
	if c.Kind == model.ForeignKey {
		if !p.accept("REFERENCES") {
			return c, fmt.Errorf("FOREIGN KEY %s without REFERENCES", c.Name)
		}
		c.RefTable = toName(p.nameParts())
		cols, err := p.columnList()
		if err != nil {
			return c, err
		}
		c.RefColumns = cols
	}
	for !p.eof() {
		switch {
		case p.accept("ON", "DELETE"):
			c.OnDelete = p.refAction()
		case p.peek(0).IsPunct("("):
			if _, _, err := p.group(); err != nil {
				return c, err
			}
		default:
			p.next() // WITH (...), ON [PRIMARY], NOT FOR REPLICATION
		}
	}
	return c, nil
}

var errDefaultConstraint = fmt.Errorf("default constraint")

func (p *parser) columnList() ([]string, error) {
	from, to, err := p.group()
	if err != nil {
		return nil, err
	}
	var cols []string
	for _, r := range p.splitTop(from, to) {
		cols = append(cols, p.toks[r[0]].Text)
	}
	return cols, nil
}

func (p *parser) alterTable(s *model.Schema) error {
	name := toName(p.nameParts())
	tbl := s.Table(name)
	if tbl == nil {
		return fmt.Errorf("ALTER TABLE %s before CREATE TABLE", name)
	}
	p.accept("WITH", "CHECK")
	p.accept("WITH", "NOCHECK")
	if p.peek(0).Is("CHECK") || p.peek(0).Is("NOCHECK") {
		return nil // ALTER TABLE ... CHECK CONSTRAINT x: enables an existing constraint
	}
	if !p.accept("ADD") {
		return fmt.Errorf("unsupported ALTER TABLE %s", name)
	}
	if p.peek(0).Is("DEFAULT") || (p.peek(0).Is("CONSTRAINT") && p.peek(2).Is("DEFAULT")) {
		if p.accept("CONSTRAINT") {
			p.pos++
		}
		p.pos++
		expr, err := p.defaultExpr()
		if err != nil {
			return err
		}
		if !p.accept("FOR") {
			return fmt.Errorf("DEFAULT without FOR")
		}
		col := tbl.Column(p.next().Text)
		if col == nil {
			return fmt.Errorf("DEFAULT for unknown column on %s", name)
		}
		col.Default = expr
		return nil
	}
	c, err := p.constraint()
	if err != nil {
		return err
	}
	tbl.Constraints = append(tbl.Constraints, c)
	return nil
}

func (p *parser) createIndex(s *model.Schema) error {
	var idx model.Index
	idx.Unique = p.accept("UNIQUE")
	p.accept("CLUSTERED")
	p.accept("NONCLUSTERED")
	if !p.accept("INDEX") {
		return fmt.Errorf("expected INDEX")
	}
	idx.Name = p.next().Text
	if !p.accept("ON") {
		return fmt.Errorf("index %s without ON", idx.Name)
	}
	idx.Table = toName(p.nameParts())
	from, to, err := p.group()
	if err != nil {
		return err
	}
	for _, r := range p.splitTop(from, to) {
		ic := model.IndexColumn{Name: p.toks[r[0]].Text}
		ic.Desc = r[1]-r[0] > 1 && p.toks[r[1]-1].Is("DESC")
		idx.Columns = append(idx.Columns, ic)
	}
	for !p.eof() {
		switch {
		case p.accept("INCLUDE"):
			cols, err := p.columnList()
			if err != nil {
				return err
			}
			idx.Include = cols
		case p.accept("WHERE"):
			start := p.pos
			depth := 0
			for !p.eof() {
				t := p.peek(0)
				if depth == 0 && (t.Is("WITH") || t.Is("ON")) {
					break
				}
				if t.IsPunct("(") {
					depth++
				} else if t.IsPunct(")") {
					depth--
				}
				p.next()
			}
			idx.Where = p.text(start, p.pos)
		case p.peek(0).IsPunct("("):
			if _, _, err := p.group(); err != nil {
				return err
			}
		default:
			p.next()
		}
	}
	s.Indexes = append(s.Indexes, idx)
	return nil
}

func (p *parser) createCode(s *model.Schema) error {
	kw := p.next()
	obj := model.CodeObject{Source: strings.TrimSpace(p.src)}
	obj.Name = toName(p.nameParts())
	switch {
	case kw.Is("VIEW"):
		obj.Kind = model.View
	case kw.Is("PROC"), kw.Is("PROCEDURE"):
		obj.Kind = model.Procedure
	case kw.Is("FUNCTION"):
		obj.Kind = model.Function
		obj.FunctionKind = "scalar"
		for i := p.pos; i < len(p.toks); i++ {
			t := p.toks[i]
			if t.Is("RETURNS") {
				if p.peek(i - p.pos + 1).Is("TABLE") {
					obj.FunctionKind = "inline_tvf"
				} else if p.peek(i-p.pos+1).Kind == Var {
					obj.FunctionKind = "multi_tvf"
				}
			}
			if t.Is("EXTERNAL") && i+1 < len(p.toks) && p.toks[i+1].Is("NAME") {
				obj.FunctionKind = "clr"
			}
			if t.Is("BEGIN") || (t.Is("AS") && obj.FunctionKind == "inline_tvf") {
				break
			}
		}
	case kw.Is("TRIGGER"):
		obj.Kind = model.Trigger
		if !p.accept("ON") {
			return fmt.Errorf("trigger %s without ON", obj.Name)
		}
		obj.TriggerTable = toName(p.nameParts())
		obj.TriggerTiming = "after"
		for i := p.pos; i < len(p.toks) && !p.toks[i].Is("AS"); i++ {
			if p.toks[i].Is("INSTEAD") {
				obj.TriggerTiming = "instead_of"
			}
		}
	}
	if obj.FunctionKind != "clr" {
		analyzeCode(&obj, p.toks[p.pos:])
	}
	s.Code = append(s.Code, obj)
	return nil
}
