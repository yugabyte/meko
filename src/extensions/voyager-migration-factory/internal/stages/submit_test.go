package stages

import (
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

func TestDescribe(t *testing.T) {
	s := tsql.Parse(`USE [Shop]
GO
CREATE TABLE [dbo].[A]([ID] [int] NOT NULL)
GO
CREATE TABLE [dbo].[B]([ID] [int] NOT NULL)
GO
CREATE VIEW [dbo].[vA] AS SELECT ID FROM dbo.A
GO
CREATE PROCEDURE [dbo].[p] AS BEGIN SELECT 1 END
GO
`)
	st := &model.Stats{Tables: []model.TableStats{{Rows: 10, DataKB: 1024, IndexKB: 512}, {Rows: 5, DataKB: 512}}}
	d := Describe(s, st, "shop")
	if d.SourceDB != "Shop" || d.Tables != 2 || d.Views != 1 || d.Procs != 1 || d.Rows != 15 || d.MB != 2 || !d.HasStats {
		t.Fatalf("got %+v", d)
	}
	if got := d.Objects(); got != "2 tables, 1 view, 1 procedure" {
		t.Fatalf("Objects() = %q", got)
	}
	// No USE statement and no stats: fall back to the directory name.
	d = Describe(tsql.Parse("CREATE TABLE t(a int)\nGO\n"), nil, "legacy")
	if d.SourceDB != "legacy" || d.HasStats || d.Objects() != "1 table" {
		t.Fatalf("got %+v (%s)", d, d.Objects())
	}
}

func TestTurnHeaderAndTitle(t *testing.T) {
	m := &Migration{ID: "retail/bookstore", Name: "bookstore", SourceDB: "Bookstore"}
	if got := TurnHeader(m, stageTitle("assess"), "run-1007"); got != "[retail/bookstore · Bookstore] Assess · run run-1007" {
		t.Fatalf("TurnHeader = %q", got)
	}
	m.SourceDB = ""
	if got := TurnHeader(m, "Submitted", ""); got != "[retail/bookstore · bookstore] Submitted" {
		t.Fatalf("TurnHeader without source db = %q", got)
	}
	if got := ConversationTitle("Bookstore", "retail/bookstore"); got != "Migrate Bookstore (SQL Server) → PostgreSQL · retail/bookstore" {
		t.Fatalf("ConversationTitle = %q", got)
	}
}

func TestBreakdown(t *testing.T) {
	p := Provenance{
		TableRules: map[string]string{"sqlserver:type:int": "global v1 (seed)", "sqlserver:type:bit": "global v1 (seed)", "sqlserver:type:x": "private v1 (auto)"},
		Objects: []ObjProvenance{
			{Object: "dbo.vBookSales", Kind: "view", Status: ObjAccepted},
			{Object: "dbo.usp_UpsertBook", Kind: "proc", Status: ObjApproved, ReviewID: 4},
		},
	}
	got := Breakdown(p, 3)
	for _, want := range []string{
		"Tables: 3, generated from 3 rules (1 private, 2 global).",
		"Code objects: 2 (1 drafted with its rule, tests passed; 1 approved by the migration lead):",
		"- dbo.usp_UpsertBook (proc): approved by the migration lead, review #4",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Breakdown missing %q:\n%s", want, got)
		}
	}
}
