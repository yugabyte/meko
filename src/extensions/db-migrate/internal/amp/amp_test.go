package amp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
)

func client(t *testing.T) (*Client, *meko.Fake, string) {
	t.Helper()
	f, err := meko.NewFake(filepath.Join(t.TempDir(), "m.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.SetCloud(true, true, 2)
	pack, err := f.DatapackCreate(context.Background(), "", "fleet")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Meko: f, CIDRs: func(context.Context) ([]string, error) { return []string{"203.0.113.4/32"}, nil }}
	return c, f, pack
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	c, f, _ := client(t)
	if err := c.Check(ctx, 0.5); err != nil {
		t.Fatalf("linked with AMP and 2 cores: %v", err)
	}
	f.SetCloud(false, true, 2)
	if err := c.Check(ctx, 0.5); err == nil || err.Error() != NotLinked {
		t.Fatalf("unlinked: %v", err)
	}
	f.SetCloud(true, false, 2)
	if err := c.Check(ctx, 0.5); err == nil || !strings.Contains(err.Error(), "doesn't offer Postgres") {
		t.Fatalf("linked without AMP: %v", err)
	}
	// The free tier's 0.5 cores hold a fleet: a 0.25 cluster and a 0.25 test branch.
	f.SetCloud(true, true, 0.5)
	if err := c.Check(ctx, 0.5); err != nil {
		t.Fatalf("0.5 cores should hold a fleet: %v", err)
	}
	// Less can't, and neither can 0.5 when policy asks for bigger endpoints.
	f.SetCloud(true, true, 0.25)
	if err := c.Check(ctx, 0.5); err == nil || !strings.Contains(err.Error(), "0.25 cores") || !strings.Contains(err.Error(), "a fleet needs 0.5") {
		t.Fatalf("too small a budget: %v", err)
	}
	f.SetCloud(true, true, 0.5)
	if err := c.Check(ctx, 1); err == nil || !strings.Contains(err.Error(), "a fleet needs 1") {
		t.Fatalf("too small a budget for 0.5 + 0.5: %v", err)
	}
	f.SetCloud(true, true, 0)
	if err := c.Check(ctx, 0.5); err != nil {
		t.Fatalf("no cap: %v", err)
	}
	if b, _ := c.Budget(ctx); b.Capped {
		t.Fatalf("no max_cores should mean uncapped: %+v", b)
	}
}

func TestClusterLifecycle(t *testing.T) {
	ctx := context.Background()
	c, f, pack := client(t)
	cl, err := c.CreateCluster(ctx, pack, "db-migrate-demo-orders", "s3cret-password", 0.25)
	if err != nil {
		t.Fatal(err)
	}
	if cl.Address == "" || cl.User != "admin" || cl.Cores != 0.25 || cl.BranchID == "" {
		t.Fatalf("cluster %+v", cl)
	}
	// What Meko Cloud was asked for: a writer, the factory's password, a public endpoint that
	// admits only the factory's address, in the fleet's datapack, with a conversation.
	var create map[string]any
	for _, call := range f.Calls() {
		if call.Tool == "amp_cluster_create" {
			create = call.Args
		}
	}
	if create["with_writer"] != true || create["password"] != "s3cret-password" || create["connectivity_mode"] != "ingress_external" ||
		create["datapack_id"] != pack || create["conversation_id"] == "" || create["cpu"] != "250m" {
		t.Fatalf("create args %v", create)
	}
	if cidrs, _ := create["allowed_cidrs"].([]string); len(cidrs) != 1 || cidrs[0] != "203.0.113.4/32" {
		t.Fatalf("allowed_cidrs %v", create["allowed_cidrs"])
	}
	// Again: the same cluster, not a second one.
	again, err := c.CreateCluster(ctx, pack, "db-migrate-demo-orders", "s3cret-password", 0.25)
	if err != nil || again.ID != cl.ID {
		t.Fatalf("second create: %+v %v", again, err)
	}
	if b, _ := c.Budget(ctx); b.Used != 0.25 || b.Max != 2 || !b.Capped {
		t.Fatalf("budget %+v", b)
	}

	br, err := c.CreateBranch(ctx, pack, cl.ID, "db-migrate-test-1", 0.25)
	if err != nil || br.Address == "" || br.User != "admin" || br.Cores != 0.25 {
		t.Fatalf("branch %+v %v", br, err)
	}
	// The cluster and its test branch together: the free tier's 0.5 cores.
	if b, _ := c.Budget(ctx); b.Used != 0.5 {
		t.Fatalf("budget with a test branch %+v", b)
	}
	list, _ := c.ListBranches(ctx, pack, cl.ID)
	if len(list) != 1 || list[0].Name != "db-migrate-test-1" || list[0].CreatedAt.IsZero() {
		t.Fatalf("branches (the default one left out) %+v", list)
	}
	if err := c.DeleteBranch(ctx, pack, cl.ID, br.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteCluster(ctx, pack, cl.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.FindCluster(ctx, pack, "db-migrate-demo-orders"); got != nil {
		t.Fatalf("still there: %+v", got)
	}
	if b, _ := c.Budget(ctx); b.Used != 0 {
		t.Fatalf("cores not freed: %+v", b)
	}
}

func TestFullBudgetIsErrNoCores(t *testing.T) {
	ctx := context.Background()
	c, f, pack := client(t)
	f.SetCloud(true, true, 1)
	cl, err := c.CreateCluster(ctx, pack, "a", "password-a", 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateBranch(ctx, pack, cl.ID, "db-migrate-b1", 0.5); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateCluster(ctx, pack, "b", "password-b", 0.25); !errors.Is(err, target.ErrNoCores) {
		t.Fatalf("cluster past the cap: %v", err)
	}
	if _, err := c.CreateBranch(ctx, pack, cl.ID, "db-migrate-b2", 0.25); !errors.Is(err, target.ErrNoCores) {
		t.Fatalf("branch past the cap: %v", err)
	}
	// The branch whose endpoint didn't fit isn't left behind.
	if list, _ := c.ListBranches(ctx, pack, cl.ID); len(list) != 1 {
		t.Fatalf("branches %+v", list)
	}
}

func TestCores(t *testing.T) {
	for q, want := range map[string]float64{"500m": 0.5, "250m": 0.25, "2": 2, "1500m": 1.5, "": 0.25, "x": 0.25} {
		if got := cores(q, 0.25); got != want {
			t.Errorf("cores(%q) = %v, want %v", q, got, want)
		}
	}
}
