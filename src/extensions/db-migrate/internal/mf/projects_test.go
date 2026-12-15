package mf

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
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

// Every name DB Migrate gives a project's datapacks, its Meko project and its clusters fits Meko's
// limits, and a fleet name that would push its datapacks past 60 characters is refused with the
// longest that fits. A project's own names always fit: CheckName keeps it to 30 characters.
func TestNamesFitMeko(t *testing.T) {
	e := &Env{}
	long := strings.Repeat("p", 30)
	if err := CheckName("project", long); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{e.PolicyPack(long), e.GapsPack(long), e.MekoProjectName(long), ClusterName(strings.Repeat("f", 30))} {
		if len(n) > MaxPackName {
			t.Errorf("%s: %d characters", n, len(n))
		}
	}
	if err := e.CheckFleetFits(long, strings.Repeat("f", 10)); err != nil {
		t.Errorf("a 10-character fleet in a 30-character project: %v", err)
	}
	if len(e.TargetsPackIn(long, strings.Repeat("f", 10))) != MaxPackName {
		t.Errorf("the longest fleet that fits doesn't fill %d characters", MaxPackName)
	}
	err := e.CheckFleetFits(long, strings.Repeat("f", 11))
	if err == nil || !strings.Contains(err.Error(), "at most 10 characters") {
		t.Errorf("an 11-character fleet in a 30-character project: %v", err)
	}
	if err := e.CheckFleetFits("acme", strings.Repeat("f", 30)); err != nil {
		t.Errorf("a 30-character fleet in a short project: %v", err)
	}
}
