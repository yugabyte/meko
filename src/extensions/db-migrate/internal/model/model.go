// Package model is the source-agnostic schema model the T-SQL extractor fills
// and the translate stage reads.
package model

import "strings"

// Name is a schema-qualified object name as it appeared in the source.
type Name struct {
	Schema string `json:"schema"`
	Object string `json:"object"`
}

func (n Name) String() string {
	if n.Schema == "" {
		return n.Object
	}
	return n.Schema + "." + n.Object
}

// Key is a case-insensitive identity for lookups.
func (n Name) Key() string { return strings.ToLower(n.String()) }

// DataType is a column or parameter type, e.g. nvarchar(100) or decimal(12,2).
type DataType struct {
	Name string   `json:"name"` // lower-case base name, e.g. "nvarchar"
	Args []string `json:"args,omitempty"`
}

func (t DataType) String() string {
	if len(t.Args) == 0 {
		return t.Name
	}
	return t.Name + "(" + strings.Join(t.Args, ",") + ")"
}

type Column struct {
	Name      string    `json:"name"`
	Type      DataType  `json:"type"`
	Nullable  bool      `json:"nullable"`
	Identity  *Identity `json:"identity,omitempty"`
	Computed  string    `json:"computed,omitempty"` // T-SQL expression when computed
	Persisted bool      `json:"persisted,omitempty"`
	Default   string    `json:"default,omitempty"` // T-SQL expression, outer parens kept
	Collation string    `json:"collation,omitempty"`
}

type Identity struct {
	Seed      string `json:"seed"`
	Increment string `json:"increment"`
}

type ConstraintKind string

const (
	PrimaryKey ConstraintKind = "primary_key"
	Unique     ConstraintKind = "unique"
	ForeignKey ConstraintKind = "foreign_key"
	Check      ConstraintKind = "check"
)

type Constraint struct {
	Name       string         `json:"name"`
	Kind       ConstraintKind `json:"kind"`
	Columns    []string       `json:"columns,omitempty"`
	RefTable   Name           `json:"ref_table,omitempty"`
	RefColumns []string       `json:"ref_columns,omitempty"`
	OnDelete   string         `json:"on_delete,omitempty"`
	Expr       string         `json:"expr,omitempty"` // CHECK expression
}

type Table struct {
	Name        Name         `json:"name"`
	Columns     []Column     `json:"columns"`
	Constraints []Constraint `json:"constraints,omitempty"`
}

func (t *Table) Column(name string) *Column {
	for i := range t.Columns {
		if strings.EqualFold(t.Columns[i].Name, name) {
			return &t.Columns[i]
		}
	}
	return nil
}

type IndexColumn struct {
	Name string `json:"name"`
	Desc bool   `json:"desc,omitempty"`
}

type Index struct {
	Name    string        `json:"name"`
	Table   Name          `json:"table"`
	Unique  bool          `json:"unique,omitempty"`
	Columns []IndexColumn `json:"columns"`
	Include []string      `json:"include,omitempty"`
	Where   string        `json:"where,omitempty"`
}

// CodeKind is the kind of a programmable object.
type CodeKind string

const (
	View      CodeKind = "view"
	Procedure CodeKind = "proc"
	Function  CodeKind = "function"
	Trigger   CodeKind = "trigger"
)

// CodeObject is a view, procedure, function or trigger kept as source text.
type CodeObject struct {
	Kind CodeKind `json:"kind"`
	Name Name     `json:"name"`
	// FunctionKind is scalar, inline_tvf, multi_tvf or clr for functions.
	FunctionKind string `json:"function_kind,omitempty"`
	// TriggerTiming is after or instead_of; TriggerTable is the target.
	TriggerTiming string `json:"trigger_timing,omitempty"`
	TriggerTable  Name   `json:"trigger_table,omitempty"`
	Source        string `json:"source"`
	// Tags are feature tags found in the body (cursor, merge, ...).
	Tags []string `json:"tags,omitempty"`
	// Funcs are mapped built-in functions called in the body (lower-case).
	Funcs []string `json:"funcs,omitempty"`
	// Features are body-level constructs needing a rule (top, rowcount, ...).
	Features []string `json:"features,omitempty"`
	// TypesUsed are data types named in parameters or declarations.
	TypesUsed []string `json:"types_used,omitempty"`
}

// AliasType is CREATE TYPE x FROM base.
type AliasType struct {
	Name Name     `json:"name"`
	Base DataType `json:"base"`
}

// Synonym is CREATE SYNONYM x FOR target.
type Synonym struct {
	Name   Name   `json:"name"`
	Target string `json:"target"`
	Parts  int    `json:"parts"`
}

// Unparsed is a batch the extractor could not classify.
type Unparsed struct {
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// Schema is everything extracted from one database export.
type Schema struct {
	Database   string       `json:"database"`
	Schemas    []string     `json:"schemas,omitempty"`
	Tables     []*Table     `json:"tables"`
	Indexes    []Index      `json:"indexes,omitempty"`
	Code       []CodeObject `json:"code,omitempty"`
	AliasTypes []AliasType  `json:"alias_types,omitempty"`
	Synonyms   []Synonym    `json:"synonyms,omitempty"`
	Assemblies []string     `json:"assemblies,omitempty"`
	Unparsed   []Unparsed   `json:"unparsed,omitempty"`
}

func (s *Schema) Table(n Name) *Table {
	for _, t := range s.Tables {
		if t.Name.Key() == n.Key() {
			return t
		}
	}
	return nil
}

// Stats is the per-table size export (stats.json).
type Stats struct {
	Source string       `json:"source"`
	Tables []TableStats `json:"tables"`
}

type TableStats struct {
	Table   string `json:"table"`
	Rows    int64  `json:"rows"`
	DataKB  int64  `json:"data_kb"`
	IndexKB int64  `json:"index_kb"`
}
