package mf

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/testdb"
)

// A DB Migrate project's Meko project is "DB Migrate <name>": a Meko project the user named <name> is
// neither used for it nor deleted with it.
func TestUsersOwnMekoProjectSurvives(t *testing.T) {
	ctx := context.Background()
	e, f := testEnv(t)
	if _, err := e.EnsurePacks(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Call(ctx, "project_create", map[string]any{"project_name": "demo", "folders": []string{"notes"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.CreateProject(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	p, _ := e.Pack(ctx, e.PolicyPack("demo"))
	if proj, _ := f.Placement(p.ID); proj != "DB Migrate demo" {
		t.Fatalf("the policy datapack is filed in %q", proj)
	}
	if _, err := e.DeleteProjectPacks(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	names := f.ProjectNames()
	if !slices.Contains(names, "demo") || slices.Contains(names, "DB Migrate demo") {
		t.Fatalf("Meko projects after the delete: %v", names)
	}
}

// sharedMeko is the fake with one more datapack, shared with this account, named as the factory
// names its own.
type sharedMeko struct {
	*meko.Fake
	name    string
	deleted []string
}

func (m *sharedMeko) DatapackList(ctx context.Context, conv string) ([]meko.Datapack, error) {
	ds, err := m.Fake.DatapackList(ctx, conv)
	return append(ds, meko.Datapack{ID: "shared-pack", Name: m.name, Grant: "shared"}), err
}

func (m *sharedMeko) DatapackDelete(ctx context.Context, conv, id string) error {
	m.deleted = append(m.deleted, id)
	return m.Fake.DatapackDelete(ctx, conv, id)
}

// A datapack shared with this account is neither used as the factory's nor deleted with its own.
func TestSharedDatapacksAreNotTheFactorys(t *testing.T) {
	ctx := context.Background()
	cfg, st, rdb := testdb.Open(t)
	f, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := &sharedMeko{Fake: f}
	e := NewEnv(cfg, st, m, nil)
	e.Rules = rdb
	m.name = e.PolicyPack("acme")
	project(t, e)
	if p, err := e.Pack(ctx, e.PolicyPack("acme")); err != nil || p.ID == "shared-pack" {
		t.Fatalf("the policy datapack: %+v %v", p, err)
	}
	if _, err := e.DeletePacks(ctx); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(m.deleted, "shared-pack") {
		t.Fatal("a shared datapack was deleted")
	}
}
