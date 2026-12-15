package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/amp"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
)

func noWait(context.Context, string, time.Duration) error { return nil }

func fakeSandbox(t *testing.T, maxCores float64) (*AMP, *amp.Client, *meko.Fake, string) {
	t.Helper()
	ctx := context.Background()
	f, err := meko.NewFake(filepath.Join(t.TempDir(), "m.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.SetCloud(true, true, maxCores)
	pack, _ := f.DatapackCreate(ctx, "", "fleet")
	p := &amp.Client{Meko: f, CIDRs: func(context.Context) ([]string, error) { return []string{"203.0.113.4/32"}, nil }}
	cl, err := p.CreateCluster(ctx, pack, "db-migrate-demo", "password-1", 0.25)
	if err != nil {
		t.Fatal(err)
	}
	a := For(p, pack, cl.ID, "password-1", &Budget{CoreCap: 4})
	a.Ready, a.Poll = noWait, 10*time.Millisecond
	return a, p, f, pack
}

func TestAcquireAndRelease(t *testing.T) {
	ctx := context.Background()
	a, p, _, pack := fakeSandbox(t, 2)
	b, err := a.Acquire(ctx, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.Name, "db-migrate-demo-") || !strings.HasPrefix(b.DSN, "postgres://admin:password-1@") || !strings.Contains(b.DSN, "/postgres?sslmode=require") {
		t.Fatalf("branch %+v dsn %s", b, b.DSN)
	}
	if a.InUse() != 0.25 {
		t.Fatalf("one sandbox should hold 0.25 cores, holds %v", a.InUse())
	}
	// The cluster and its test branch: 0.5 cores of the account's.
	if bud, _ := p.Budget(ctx); bud.Used != 0.5 {
		t.Fatalf("account budget %+v", bud)
	}
	if err := a.Release(ctx, b); err != nil {
		t.Fatal(err)
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 0 || a.InUse() != 0 {
		t.Fatalf("after release: %v branches, %v cores", len(list), a.InUse())
	}
	// Policy can ask for a bigger endpoint for the next branch.
	a.SetCores(0.5)
	b, err = a.Acquire(ctx, "demo", nil)
	if err != nil || a.InUse() != 0.5 {
		t.Fatalf("a 0.5 branch: %v, %v cores", err, a.InUse())
	}
	_ = a.Release(ctx, b)
}

func branchCreates(f *meko.Fake) int {
	n := 0
	for _, c := range f.Calls() {
		if c.Tool == "amp_branch_create" {
			n++
		}
	}
	return n
}

// Every test run on a cluster shares one branch: runs that ask at the same time get the same one,
// made once, and it lives until the last of them gives it back.
func TestRunsShareOneBranch(t *testing.T) {
	ctx := context.Background()
	// 0.5 cores: the cluster and one test branch, and no second branch would fit.
	a, p, f, pack := fakeSandbox(t, 0.5)
	const runs = 6
	got := make(chan *Branch, runs)
	for i := 0; i < runs; i++ {
		go func() {
			b, err := a.Acquire(ctx, "demo", nil)
			if err != nil {
				t.Error(err)
			}
			got <- b
		}()
	}
	var all []*Branch
	for i := 0; i < runs; i++ {
		select {
		case b := <-got:
			all = append(all, b)
		case <-time.After(5 * time.Second):
			t.Fatal("a run never got the branch")
		}
	}
	for _, b := range all {
		if b == nil || b.ID != all[0].ID {
			t.Fatalf("runs got different branches: %+v and %+v", b, all[0])
		}
	}
	if n := branchCreates(f); n != 1 {
		t.Fatalf("%d branches made for %d runs, want 1", n, runs)
	}
	if bud, _ := p.Budget(ctx); bud.Used != 0.5 || a.InUse() != 0.25 {
		t.Fatalf("budget %+v, sandbox cores %v", bud, a.InUse())
	}
	// All but the last give it back: it stays.
	for _, b := range all[1:] {
		if err := a.Release(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 1 {
		t.Fatalf("the branch should live while a run holds it: %+v", list)
	}
	if err := a.Release(ctx, all[0]); err != nil {
		t.Fatal(err)
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 0 || a.InUse() != 0 {
		t.Fatalf("after the last release: %v branches, %v cores", len(list), a.InUse())
	}
	// A second release of a branch that is gone does nothing.
	if err := a.Release(ctx, all[0]); err != nil {
		t.Fatal(err)
	}
	// The next run makes a new branch.
	b, err := a.Acquire(ctx, "demo", nil)
	if err != nil || b.ID == all[0].ID || branchCreates(f) != 2 {
		t.Fatalf("after the branch was dropped: %+v %v, %d creates", b, err, branchCreates(f))
	}
	_ = a.Release(ctx, b)
}

// Branches an earlier factory process left hold cores a small account needs: the first run after a
// start drops them at once, and leaves anyone else's branch alone.
func TestLeftoversDroppedOnFirstUse(t *testing.T) {
	ctx := context.Background()
	a, p, _, pack := fakeSandbox(t, 0.5)
	if _, err := p.CreateBranch(ctx, pack, a.Cluster, "db-migrate-demo-1700000000000", 0.25); err != nil {
		t.Fatal(err)
	}
	// The account is full now: without the cleanup this would wait for the sweeper's hour.
	done := make(chan error, 1)
	var b *Branch
	go func() {
		var err error
		b, err = a.Acquire(ctx, "demo", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the leftover branch still holds the cores")
	}
	list, _ := p.ListBranches(ctx, pack, a.Cluster)
	if len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("branches after the first acquire: %+v", list)
	}
	_ = a.Release(ctx, b)
}

// The account's budget is full (the cluster and something else of the account's): the sandbox
// waits, says why, and goes ahead once cores are free.
func TestCreateWaitsForAccountCores(t *testing.T) {
	ctx := context.Background()
	a, p, f, _ := fakeSandbox(t, 0.75)
	f.AddEndpoint("someone-elses")
	var mu sync.Mutex
	var reasons []string
	done := make(chan error, 1)
	go func() {
		b, err := a.Acquire(ctx, "demo", func(r string) { mu.Lock(); reasons = append(reasons, r); mu.Unlock() })
		if err == nil {
			err = a.Release(ctx, b)
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("should be waiting for cores, returned %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	mu.Lock()
	if len(reasons) == 0 || !strings.Contains(reasons[0], "0.75 of 0.75 in use") {
		t.Fatalf("wait reasons %v", reasons)
	}
	mu.Unlock()
	// Free the other endpoint: delete its cluster.
	var other string
	if cl, _ := p.FindCluster(ctx, "other", "someone-elses"); cl != nil {
		other = cl.ID
	}
	if err := p.DeleteCluster(ctx, "other", other); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting after cores were freed")
	}
	mu.Lock()
	defer mu.Unlock()
	if reasons[len(reasons)-1] != "" {
		t.Fatalf("the wait reason should be cleared at the end: %v", reasons)
	}
}

func TestFailedCreateFreesCoresAndBranch(t *testing.T) {
	ctx := context.Background()
	a, p, _, pack := fakeSandbox(t, 2)
	a.Ready = func(context.Context, string, time.Duration) error { return context.DeadlineExceeded }
	if _, err := a.Acquire(ctx, "demo", nil); err == nil {
		t.Fatal("expected the readiness failure")
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 0 || a.InUse() != 0 {
		t.Fatalf("after a failed create: %v branches, %v cores", len(list), a.InUse())
	}
	// The next run tries again.
	a.Ready = noWait
	b, err := a.Acquire(ctx, "demo", nil)
	if err != nil {
		t.Fatalf("after a failed create: %v", err)
	}
	_ = a.Release(ctx, b)
}

func TestSweep(t *testing.T) {
	ctx := context.Background()
	a, p, _, pack := fakeSandbox(t, 4)
	if _, err := p.CreateBranch(ctx, pack, a.Cluster, "db-migrate-orphan-1", 0.25); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateBranch(ctx, pack, a.Cluster, "someone-elses-branch", 0.25); err != nil {
		t.Fatal(err)
	}
	if n, err := a.Sweep(ctx, time.Hour); err != nil || n != 0 {
		t.Fatalf("young branches swept: %d %v", n, err)
	}
	if n, err := a.Sweep(ctx, 0); err != nil || n != 1 {
		t.Fatalf("swept %d, want only the factory's one: %v", n, err)
	}
	list, _ := p.ListBranches(ctx, pack, a.Cluster)
	if len(list) != 1 || list[0].Name != "someone-elses-branch" {
		t.Fatalf("left: %+v", list)
	}
	// The branch in use is never swept, however old the sweep thinks it is.
	b, err := a.Acquire(ctx, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.Sweep(ctx, -time.Hour); err != nil || n != 0 {
		t.Fatalf("swept the live branch: %d %v", n, err)
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 2 {
		t.Fatalf("the live branch should be there: %+v", list)
	}
	_ = a.Release(ctx, b)
}

// TestLive makes a cluster in Meko Cloud, creates a sandbox branch of it, checks the branch sees the
// parent's data and that its writes don't reach the parent, drops it and deletes the cluster. It
// needs DB_MIGRATE_LIVE_AMP=1, a Meko linked to Meko Cloud, and DB_MIGRATE_LIVE_DATAPACK: the id of a datapack in
// that Meko Cloud to make the test cluster in. It uses 0.5 cores for about two minutes: a 0.25
// cluster and a 0.25 branch, which a free-tier account holds.
func TestLive(t *testing.T) {
	if os.Getenv("DB_MIGRATE_LIVE_AMP") != "1" {
		t.Skip("set DB_MIGRATE_LIVE_AMP=1 and DB_MIGRATE_LIVE_DATAPACK (a Meko Cloud datapack id)")
	}
	ctx := context.Background()
	mc, err := meko.New()
	if err != nil {
		t.Fatal(err)
	}
	space := os.Getenv("DB_MIGRATE_LIVE_DATAPACK")
	const password = "sandbox-test-0123456789"
	cidr := os.Getenv("DB_MIGRATE_ALLOWED_CIDRS")
	p := &amp.Client{Meko: mc, CIDRs: func(context.Context) ([]string, error) { return []string{cidr}, nil }}
	if err := p.Check(ctx, 0.5); err != nil {
		t.Fatal(err)
	}
	before, _ := p.Budget(ctx)
	cl, err := p.CreateCluster(ctx, space, "db-migrate-sandbox-test", password, 0.25)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := p.DeleteCluster(ctx, space, cl.ID); err != nil {
			t.Error(err)
		}
		if after, _ := p.Budget(ctx); after.Used != before.Used {
			t.Errorf("cores in use %v before, %v after", before.Used, after.Used)
		}
	}()
	dsn := target.DSN(cl.Address, cl.User, password, "postgres")
	if err := target.WaitReady(ctx, dsn, 3*time.Minute); err != nil {
		t.Fatal(err)
	}
	a := For(p, space, cl.ID, password, &Budget{CoreCap: 1})
	parent, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close(ctx)
	if _, err := parent.Exec(ctx, "drop table if exists db_migrate_probe; create table db_migrate_probe(a int); insert into db_migrate_probe values (42)"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	b, err := a.Acquire(ctx, "probe", func(r string) { t.Log("waiting:", r) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sandbox %s at %s in %s", b.Name, b.Addr, time.Since(start).Round(time.Millisecond))
	c, err := pgx.Connect(ctx, b.DSN)
	if err != nil {
		t.Fatal(err)
	}
	var v int
	if err := c.QueryRow(ctx, "select a from db_migrate_probe").Scan(&v); err != nil || v != 42 {
		t.Fatalf("branch should see the parent's row: %v %d", err, v)
	}
	if _, err := c.Exec(ctx, "insert into db_migrate_probe values (7)"); err != nil {
		t.Fatal(err)
	}
	c.Close(ctx)
	var n int
	_ = parent.QueryRow(ctx, "select count(*) from db_migrate_probe").Scan(&n)
	if n != 1 {
		t.Fatalf("branch write reached the parent: %d rows", n)
	}
	if list, err := p.ListBranches(ctx, space, cl.ID); err != nil || len(list) != 1 {
		t.Fatalf("branch list: %+v %v", list, err)
	}
	if during, _ := p.Budget(ctx); during.Used-before.Used > 0.5+1e-9 {
		t.Errorf("a cluster and its test branch took %v cores, want 0.5", during.Used-before.Used)
	}
	if err := a.Release(ctx, b); err != nil {
		t.Fatal(err)
	}
	if a.InUse() != 0 {
		t.Fatalf("cores still reserved: %v", a.InUse())
	}
}

// failingDeletes is a provider whose next branch deletes fail, as Meko Cloud does now and then.
type failingDeletes struct {
	target.Provider
	fail int
}

func (p *failingDeletes) DeleteBranch(ctx context.Context, space, clusterID, branchID string) error {
	if p.fail > 0 {
		p.fail--
		return errors.New("502 from Meko Cloud")
	}
	return p.Provider.DeleteBranch(ctx, space, clusterID, branchID)
}

// The last run's release can fail to delete the branch. It then still holds its cores, which on
// 0.5 cores are all there is to test on: the next run drops it before it makes its own, instead of
// waiting for the sweeper's hour.
func TestBranchWhoseDeleteFailedIsDroppedByTheNextRun(t *testing.T) {
	ctx := context.Background()
	a, p, _, pack := fakeSandbox(t, 0.5)
	fp := &failingDeletes{Provider: p}
	a.P = fp
	b, err := a.Acquire(ctx, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	fp.fail = 1
	if err := a.Release(ctx, b); err == nil {
		t.Fatal("the failed delete should be reported")
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 1 {
		t.Fatalf("the branch should still be there: %+v", list)
	}
	done := make(chan error, 1)
	var next *Branch
	go func() {
		var err error
		next, err = a.Acquire(ctx, "demo", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the next run waits for cores the leaked branch holds")
	}
	list, _ := p.ListBranches(ctx, pack, a.Cluster)
	if len(list) != 1 || list[0].ID != next.ID || next.ID == b.ID {
		t.Fatalf("branches after the next acquire: %+v (leaked %s, new %s)", list, b.ID, next.ID)
	}
	// A cleanup that fails too is tried again by the run after.
	fp.fail = 2 // this release, and the cleanup of the run after it
	_ = a.Release(ctx, next)
	a.Poll = 5 * time.Millisecond
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err = a.Acquire(cctx, "demo", nil)
	cancel()
	if err == nil {
		t.Fatal("with the leaked branch still there, no second branch fits")
	}
	last, err := a.Acquire(ctx, "demo", nil)
	if err != nil {
		t.Fatalf("after a cleanup that worked: %v", err)
	}
	if list, _ := p.ListBranches(ctx, pack, a.Cluster); len(list) != 1 || list[0].ID != last.ID {
		t.Fatalf("branches at the end: %+v", list)
	}
	_ = a.Release(ctx, last)
}

// A branch name keeps at most 37 characters of its tag, so it is never longer than 62 characters.
func TestNameLength(t *testing.T) {
	n := Name(strings.Repeat("Orders Core ", 10))
	if len(n) > 62 || !strings.HasPrefix(n, "db-migrate-orders-core-orders-core-orders-") {
		t.Fatalf("%s: %d characters", n, len(n))
	}
	if n := Name("hr"); !strings.HasPrefix(n, "db-migrate-hr-") {
		t.Fatalf("%s", n)
	}
}
