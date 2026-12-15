package stages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/samples"
)

// writePolicy writes project acme's run context and plan estimators, as factory.CreateProject
// does, with plan narratives off so no model is asked.
func writePolicy(t *testing.T, e *mf.Env) {
	t.Helper()
	ctx := mf.WithProject(context.Background(), "acme")
	pol, err := e.Pack(ctx, e.PolicyPack("acme"))
	if err != nil {
		t.Fatal(err)
	}
	rc := runctx.Default()
	rc.Version = 1
	rc.LLM.Narratives = false
	if _, _, err := e.WritePointer(ctx, pol, "", meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "1", "scope": "org"}, Summary: "run context v1"}, "run_context.json", rc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.WritePointer(ctx, pol, "", meko.Marker{Kind: "estimators", Attrs: map[string]string{"v": "1", "scope": "org"}, Summary: "estimators v1"}, "estimators.json", runctx.DefaultEstimators()); err != nil {
		t.Fatal(err)
	}
}

// writeFolder makes a folder of schema files in a temp dir: the files given, by name.
func writeFolder(t *testing.T, parent, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const oneTable = "USE [Shop]\nGO\nCREATE TABLE [dbo].[A]([ID] [int] NOT NULL)\nGO\n"

// The sample is resolved on the factory server, written to its home, and its files copied into the
// migration's source folder like any other folder of schema files.
func TestSubmitSample(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	m, err := Submit(ctx, e, SubmitReq{Fleet: "sample", Sample: samples.Default})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "sample/subscriptions" || m.SourceDB != "Subscriptions" || m.Live() {
		t.Fatalf("migration %+v", m)
	}
	if want := e.Cfg.Path("sources", "sample", "subscriptions"); m.Path != want {
		t.Fatalf("path %s, want %s", m.Path, want)
	}
	for _, f := range []string{"schema.sql", "stats.json"} {
		want, _ := samples.File(samples.Default, f)
		got, err := os.ReadFile(filepath.Join(m.Path, f))
		if err != nil || string(got) != string(want) {
			t.Fatalf("%s not copied: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.Cfg.Path("samples", samples.Default), "README.md")); err != nil {
		t.Fatalf("sample folder not written: %v", err)
	}
	if _, err := Submit(ctx, e, SubmitReq{Fleet: "sample", Sample: "nope"}); err == nil || !strings.Contains(err.Error(), `no sample named "nope"`) {
		t.Fatalf("unknown sample: %v", err)
	}
	if _, err := Submit(ctx, e, SubmitReq{Fleet: "sample", Sample: samples.Default, Dir: "/tmp"}); err == nil || !strings.Contains(err.Error(), "give one source") {
		t.Fatalf("sample and folder: %v", err)
	}
}

// A folder that can't be read is refused with one plain message naming it, and nothing is queued.
func TestSubmitRefusesBadFolders(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	root := t.TempDir()
	empty := writeFolder(t, root, "empty", nil)
	noCreate := writeFolder(t, root, "nocreate", map[string]string{"schema.sql": "USE [X]\nGO\nSET ANSI_NULLS ON\nGO\n"})
	badStats := writeFolder(t, root, "badstats", map[string]string{"schema.sql": oneTable, "stats.json": "{ rows: 1"})
	file := filepath.Join(empty, "a-file")
	_ = os.WriteFile(file, []byte("x"), 0o644)
	for _, c := range []struct{ dir, want string }{
		{filepath.Join(root, "missing"), filepath.Join(root, "missing") + ": no such folder"},
		{empty, empty + " has no schema.sql"},
		{file, file + " is a file, not a folder"},
		{noCreate, filepath.Join(noCreate, "schema.sql") + " has no CREATE statements"},
		{badStats, filepath.Join(badStats, "stats.json") + " isn't valid JSON"},
	} {
		if err := CheckSubmit(ctx, e, SubmitReq{Fleet: "files", Dir: c.dir}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CheckSubmit(%s) = %v, want %q", c.dir, err, c.want)
		}
		if _, err := Submit(ctx, e, SubmitReq{Fleet: "files", Dir: c.dir}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Submit(%s) = %v, want %q", c.dir, err, c.want)
		}
	}
	var n int
	_ = e.Store.DB.QueryRow(ctx, "select count(*) from migrations").Scan(&n)
	if n != 0 {
		t.Fatalf("%d migration(s) queued from bad folders", n)
	}
}

// ~ expands to the server's home, as the dialog's own example folders are written. A folder with no
// stats.json is accepted, and a stats.json left from an earlier submission of the same name is
// removed, so plan doesn't read stale sizes.
func TestSubmitFolderTildeAndCopy(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := writeFolder(t, filepath.Join(home, "exports"), "shop", map[string]string{
		"schema.sql": oneTable, "stats.json": `{"tables":[{"table":"dbo.A","rows":3,"data_kb":8,"index_kb":0}]}`})
	m, err := Submit(ctx, e, SubmitReq{Fleet: "files", Dir: "~/exports/shop"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "shop" || m.Path != e.Cfg.Path("sources", "files", "shop") {
		t.Fatalf("migration %+v", m)
	}
	if _, err := os.Stat(filepath.Join(m.Path, "stats.json")); err != nil {
		t.Fatalf("stats.json not copied: %v", err)
	}
	// The user's folder can change or go after submit: the factory reads its own copy.
	if err := os.Remove(filepath.Join(dir, "stats.json")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(m.Path, "schema.sql")); err != nil || string(b) != oneTable {
		t.Fatalf("schema.sql copy: %q %v", b, err)
	}
	if _, err := Submit(ctx, e, SubmitReq{Fleet: "files", Dir: "~/exports/shop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.Path, "stats.json")); !os.IsNotExist(err) {
		t.Fatalf("stale stats.json kept: %v", err)
	}
}

// Plan runs with no stats.json: sizes are marked not estimated instead of failing the stage.
func TestPlanWithoutStats(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	dir := writeFolder(t, t.TempDir(), "shop", map[string]string{"schema.sql": oneTable})
	m, err := Submit(ctx, e, SubmitReq{Fleet: "files", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := loadStats(m.Path); st != nil || err != nil {
		t.Fatalf("loadStats with no file = %v, %v", st, err)
	}
	a, _ := json.Marshal(Assessment{Class: "easy"})
	if _, err := e.Store.DB.Exec(ctx, "update migrations set assessment=$2 where id=$1", m.ID, string(a)); err != nil {
		t.Fatal(err)
	}
	writePolicy(t, e)
	if err := PlanStage(ctx, e, m); err != nil {
		t.Fatalf("plan without stats.json: %v", err)
	}
	var raw string
	_ = e.Store.DB.QueryRow(ctx, "select plan from migrations where id=$1", m.ID).Scan(&raw)
	var p Plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil || !p.SizeNotEstimated || p.SourceGB != 0 {
		t.Fatalf("plan %s: %v", raw, err)
	}
	if md := planMarkdown(m, p); !strings.Contains(md, "not estimated (no stats.json)") {
		t.Fatalf("plan.md:\n%s", md)
	}
}

// SSMS saves a script as "Unicode text" by default: UTF-16 LE with a byte-order mark. It is read
// like UTF-8, and the copy under sources/ is UTF-8.
func TestSubmitUTF16Schema(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	u16 := []byte{0xFF, 0xFE}
	for _, r := range oneTable {
		u16 = append(u16, byte(r), byte(r>>8))
	}
	dir := writeFolder(t, t.TempDir(), "shop", map[string]string{"schema.sql": string(u16),
		"stats.json": "\xEF\xBB\xBF" + `{"tables":[{"table":"dbo.A","rows":3,"data_kb":8,"index_kb":0}]}`})
	m, err := Submit(ctx, e, SubmitReq{Fleet: "files", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if m.SourceDB != "Shop" {
		t.Fatalf("source db %q", m.SourceDB)
	}
	if b, _ := os.ReadFile(filepath.Join(m.Path, "schema.sql")); string(b) != oneTable {
		t.Fatalf("stored schema.sql %q", b)
	}
	if st, err := loadStats(m.Path); err != nil || st == nil || st.Tables[0].Rows != 3 {
		t.Fatalf("stats %+v %v", st, err)
	}
}

// A fleet or migration name that isn't valid is refused before anything is read or written: a
// name can't take the copy out of sources/<fleet>/.
func TestSubmitRefusesBadNames(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	outside := t.TempDir()
	dir := writeFolder(t, t.TempDir(), "shop", map[string]string{"schema.sql": oneTable})
	for _, r := range []SubmitReq{
		{Fleet: "files", Name: "../../../" + filepath.Base(outside), Dir: dir},
		{Fleet: "files", Name: "a/b", Dir: dir},
		{Fleet: "files", Name: "..", Dir: dir},
		{Fleet: "../x", Dir: dir},
		{Fleet: "my fleet", Dir: dir},
	} {
		if err := CheckSubmit(ctx, e, r); err == nil {
			t.Errorf("CheckSubmit(%+v) passed", r)
		}
		if _, err := Submit(ctx, e, r); err == nil {
			t.Errorf("Submit(%+v) passed", r)
		}
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Fatalf("files written outside the factory: %v", ents)
	}
}

// A new fleet whose name would push its datapacks' names past Meko's 60 characters in its project is
// refused before anything is copied, and the error says how long a fleet name can be there.
func TestSubmitRefusesAFleetTooLongForItsProject(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	project := strings.Repeat("p", 30)
	if _, _, err := e.CreateProject(ctx, project, ""); err != nil {
		t.Fatal(err)
	}
	dir := writeFolder(t, t.TempDir(), "shop", map[string]string{"schema.sql": oneTable})
	r := SubmitReq{Project: project, Fleet: strings.Repeat("f", 11), Dir: dir}
	if err := CheckSubmit(ctx, e, r); err == nil || !strings.Contains(err.Error(), "at most 10 characters") {
		t.Errorf("CheckSubmit: %v", err)
	}
	if _, err := Submit(ctx, e, r); err == nil || !strings.Contains(err.Error(), "at most 10 characters") {
		t.Errorf("Submit: %v", err)
	}
	if _, err := os.Stat(e.Cfg.Path("sources", r.Fleet)); !os.IsNotExist(err) {
		t.Errorf("the schema was copied: %v", err)
	}
	r.Fleet = strings.Repeat("f", 10)
	if _, err := Submit(ctx, e, r); err != nil {
		t.Errorf("a fleet name that fits: %v", err)
	}
}
