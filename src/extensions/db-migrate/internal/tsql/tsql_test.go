package tsql

import (
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/model"
)

func TestLexBracketsStringsComments(t *testing.T) {
	toks := Lex("SELECT [a]]b], N'it''s', @x, @@ROWCOUNT, #tmp /* c /* nested */ */ -- tail\n FROM t")
	want := []struct {
		k    Kind
		text string
	}{
		{Word, "SELECT"}, {Ident, "a]b"}, {Punct, ","}, {String, "N'it''s'"}, {Punct, ","},
		{Var, "@x"}, {Punct, ","}, {Var, "@@ROWCOUNT"}, {Punct, ","}, {Temp, "#tmp"}, {Word, "FROM"}, {Word, "t"},
	}
	if len(toks) != len(want) {
		t.Fatalf("got %d tokens: %+v", len(toks), toks)
	}
	for i, w := range want {
		if toks[i].Kind != w.k || toks[i].Text != w.text {
			t.Errorf("token %d: got %v %q, want %v %q", i, toks[i].Kind, toks[i].Text, w.k, w.text)
		}
	}
}

func TestSplitBatches(t *testing.T) {
	b := SplitBatches("SELECT 1\nGO\n  go  \nSELECT 2\r\nGO\nSELECT 'GO'\n")
	if len(b) != 3 {
		t.Fatalf("got %d batches: %q", len(b), b)
	}
}

func TestParseTableAndAlter(t *testing.T) {
	s := Parse(`CREATE TABLE [sales].[Order](
	[OrderID] [bigint] IDENTITY(10,5) NOT NULL,
	[Total] [decimal](14, 2) NULL,
	[Email] [nvarchar](320) COLLATE SQL_Latin1_General_CP1_CI_AS NOT NULL,
	[Net]  AS ([Total]*(0.9)) PERSISTED,
 CONSTRAINT [PK_Order] PRIMARY KEY CLUSTERED ([OrderID] ASC) WITH (PAD_INDEX = OFF) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [sales].[Order] ADD  CONSTRAINT [DF_Total]  DEFAULT ((0)) FOR [Total]
GO
ALTER TABLE [sales].[Order]  WITH CHECK ADD  CONSTRAINT [FK_x] FOREIGN KEY([OrderID])
REFERENCES [sales].[Other] ([ID])
ON DELETE CASCADE
GO
CREATE NONCLUSTERED INDEX [IX] ON [sales].[Order] ([Total] DESC) INCLUDE([Email]) WHERE ([Total]>(0)) WITH (ONLINE = OFF) ON [PRIMARY]
GO`)
	if len(s.Unparsed) > 0 {
		t.Fatalf("unparsed: %+v", s.Unparsed)
	}
	tbl := s.Tables[0]
	if tbl.Name != (model.Name{Schema: "sales", Object: "Order"}) {
		t.Fatalf("name %v", tbl.Name)
	}
	id := tbl.Column("OrderID")
	if id.Identity == nil || id.Identity.Seed != "10" || id.Identity.Increment != "5" || id.Nullable {
		t.Errorf("identity column: %+v", id)
	}
	if c := tbl.Column("Total"); c.Type.String() != "decimal(14,2)" || c.Default != "((0))" {
		t.Errorf("total: %+v", c)
	}
	if c := tbl.Column("Email"); c.Collation != "SQL_Latin1_General_CP1_CI_AS" {
		t.Errorf("collation: %+v", c)
	}
	if c := tbl.Column("Net"); c.Computed != "[Total]*(0.9)" || !c.Persisted {
		t.Errorf("computed: %+v", c)
	}
	if len(tbl.Constraints) != 2 || tbl.Constraints[1].OnDelete != "CASCADE" || tbl.Constraints[1].RefTable.Object != "Other" {
		t.Errorf("constraints: %+v", tbl.Constraints)
	}
	ix := s.Indexes[0]
	if !ix.Columns[0].Desc || ix.Include[0] != "Email" || ix.Where != "([Total]>(0))" {
		t.Errorf("index: %+v", ix)
	}
}

func TestUnknownStatementIsUnparsed(t *testing.T) {
	s := Parse("CREATE QUEUE [q]\nGO\nCREATE PARTITION FUNCTION pf (int) AS RANGE LEFT FOR VALUES (1)\nGO")
	if len(s.Unparsed) != 2 {
		t.Fatalf("want 2 unparsed batches, got %+v", s.Unparsed)
	}
}

func TestCodeTags(t *testing.T) {
	s := Parse(`CREATE PROCEDURE p @d xml AS
BEGIN
  DECLARE @sql nvarchar(max) = N'select 1';
  EXEC sp_executesql @sql;
  SELECT x.a.value('@k', 'int') FROM @d.nodes('/r') AS x(a);
  SELECT * FROM Other.dbo.T;
  SELECT * FROM [LINK].[Db].[dbo].[T];
  SELECT TOP (5) WITH TIES ISNULL(a, 0), @@ROWCOUNT FROM t ORDER BY a;
END`)
	o := s.Code[0]
	want := []string{"cross_db", "dynamic_sql", "linked_server", "xml_methods"}
	if len(o.Tags) != len(want) {
		t.Fatalf("tags %v", o.Tags)
	}
	for i := range want {
		if o.Tags[i] != want[i] {
			t.Fatalf("tags %v, want %v", o.Tags, want)
		}
	}
	if len(o.Funcs) != 1 || o.Funcs[0] != "isnull" {
		t.Errorf("funcs %v", o.Funcs)
	}
	if len(o.Features) != 3 { // rowcount, top, top_with_ties
		t.Errorf("features %v", o.Features)
	}
}

func TestQuotedIdentEscapesAndUnclosed(t *testing.T) {
	if got := Lex(`"a""b"`); len(got) != 1 || got[0].Text != `a"b` {
		t.Fatalf(`Lex("a""b") = %+v, want one ident a"b`, got)
	}
	for _, src := range []string{`CREATE SYNONYM a FOR "abc`, `"abc`, `CREATE TABLE t (a int, b varchar(10) DEFAULT "x`} {
		toks := Lex(src)
		if last := toks[len(toks)-1]; last.End > len(src) {
			t.Errorf("Lex(%q): last token ends at %d, past %d", src, last.End, len(src))
		}
		Parse(src) // must not panic
	}
}

func TestColumnDefaultsAndInlineConstraints(t *testing.T) {
	for _, src := range []string{
		"CREATE TABLE dbo.t (a int CONSTRAINT df_a DEFAULT ((0)) NOT NULL, b int)",
		"CREATE TABLE dbo.t (a int DEFAULT ((0)) NOT NULL, b int)",
		"CREATE TABLE dbo.t (a int DEFAULT 0 NOT NULL, b int)",
	} {
		s := Parse(src)
		if len(s.Unparsed) > 0 || len(s.Tables) != 1 {
			t.Fatalf("%s: unparsed %v", src, s.Unparsed)
		}
		a := s.Tables[0].Columns[0]
		if a.Default == "" || a.Nullable || len(s.Tables[0].Columns) != 2 {
			t.Errorf("%s: column a = %+v, columns %d", src, a, len(s.Tables[0].Columns))
		}
	}

	s := Parse("CREATE TABLE dbo.t (a int NOT NULL CONSTRAINT pk_t PRIMARY KEY, b int UNIQUE NOT NULL, " +
		"c int CHECK (c > 0), d int REFERENCES dbo.p(id) ON DELETE CASCADE)")
	if len(s.Unparsed) > 0 {
		t.Fatalf("unparsed %v", s.Unparsed)
	}
	tb := s.Tables[0]
	if b := tb.Column("b"); b == nil || b.Nullable {
		t.Errorf("b lost NOT NULL after an inline UNIQUE: %+v", b)
	}
	want := []model.Constraint{
		{Name: "pk_t", Kind: model.PrimaryKey, Columns: []string{"a"}},
		{Kind: model.Unique, Columns: []string{"b"}},
		{Kind: model.Check, Expr: "c > 0"},
		{Kind: model.ForeignKey, Columns: []string{"d"}, RefTable: model.Name{Schema: "dbo", Object: "p"},
			RefColumns: []string{"id"}, OnDelete: "CASCADE"},
	}
	if len(tb.Constraints) != len(want) {
		t.Fatalf("constraints = %+v", tb.Constraints)
	}
	for i, w := range want {
		g := tb.Constraints[i]
		if g.Name != w.Name || g.Kind != w.Kind || g.Expr != w.Expr || g.RefTable != w.RefTable || g.OnDelete != w.OnDelete ||
			strings.Join(g.Columns, ",") != strings.Join(w.Columns, ",") ||
			strings.Join(g.RefColumns, ",") != strings.Join(w.RefColumns, ",") {
			t.Errorf("constraint %d = %+v, want %+v", i, g, w)
		}
	}
}
