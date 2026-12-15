package mf

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/amp"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
)

// targetEnv is a test Env whose Meko Cloud has a core cap, with a fleet datapack to make clusters in.
func targetEnv(t *testing.T, maxCores float64) (*Env, string) {
	t.Helper()
	t.Setenv("DB_MIGRATE_ALLOWED_CIDRS", "203.0.113.4/32")
	e, f := testEnv(t)
	f.SetCloud(true, true, maxCores)
	e.Ready = func(context.Context, string, time.Duration) error { return nil }
	e.Poll = 10 * time.Millisecond
	if _, _, err := e.CreateProject(context.Background(), "acme", ""); err != nil {
		t.Fatal(err)
	}
	p, _, err := e.EnsureFleet(context.Background(), "acme", "demo")
	if err != nil {
		t.Fatal(err)
	}
	return e, p.ID
}

func TestProvisionConnectDelete(t *testing.T) {
	ctx := context.Background()
	e, space := targetEnv(t, 2)
	var tg Target
	if got := ClusterName("Demo_Fleet"); got != "db-migrate-demo-fleet" {
		t.Fatalf("cluster name %q", got)
	}
	if err := e.ProvisionTarget(ctx, &tg, space, ClusterName("demo"), 0.25, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := e.TargetBudget(ctx); b.Used != 0.25 || tg.Cores != 0.25 {
		t.Fatalf("a cluster should hold 0.25 cores: budget %+v, target %+v", b, tg)
	}
	if tg.Kind != amp.Kind || tg.Cluster != "db-migrate-demo" || !tg.Provisioned() || tg.User != "admin" || tg.Space != space {
		t.Fatalf("target %+v", tg)
	}
	dsn, err := e.TargetDSN(tg)
	if err != nil || !strings.HasPrefix(dsn, "postgres://admin:") || !strings.Contains(dsn, "sslmode=require") {
		t.Fatalf("dsn %q %v", dsn, err)
	}
	c, err := e.ConnectionInfo(tg, "db_migrate_demo_orders_core")
	if err != nil || c.User != "admin" || c.Database != "db_migrate_demo_orders_core" || len(c.Password) != 32 || c.Port != "5432" ||
		!strings.Contains(c.URL, c.Password) || !strings.HasSuffix(c.URL, "/db_migrate_demo_orders_core?sslmode=require") {
		t.Fatalf("connection %+v %v", c, err)
	}
	// The same cluster again: reused, same password.
	var again Target
	if err := e.ProvisionTarget(ctx, &again, space, "db-migrate-demo", 0.25, nil); err != nil || again.ClusterID != tg.ClusterID {
		t.Fatalf("second provision %+v %v", again, err)
	}
	if err := e.DeleteTarget(ctx, &tg); err != nil {
		t.Fatal(err)
	}
	if !tg.Deleted || tg.Provisioned() {
		t.Fatalf("after delete %+v", tg)
	}
	if _, err := e.TargetDSN(tg); err == nil || !strings.Contains(err.Error(), "was deleted") {
		t.Fatalf("dsn of a deleted target: %v", err)
	}
	if _, err := e.ConnectionInfo(tg, "x"); err == nil {
		t.Fatal("connection of a deleted target")
	}
	if b, _ := e.TargetBudget(ctx); b.Used != 0 {
		t.Fatalf("cores not freed: %+v", b)
	}
}

var quarter = Sizes{Cluster: 0.25, Branch: 0.25}

func addMigration(t *testing.T, e *Env, fleet, name string, tg Target) {
	t.Helper()
	if _, err := e.Store.DB.Exec(context.Background(), `insert into migrations(id, fleet, name, path, status, target) values($1,$2,$3,'','TRANSLATED',$4)`,
		fleet+"/"+name, fleet, name, mustJSONString(tg)); err != nil {
		t.Fatal(err)
	}
}

// The free tier's 0.5 cores hold one fleet: every migration of it is admitted (they share the
// cluster), a second fleet waits, and it goes ahead once the first fleet's cluster is deleted.
func TestAdmitClusterOnePerFleet(t *testing.T) {
	ctx := context.Background()
	e, space := targetEnv(t, 0.5)
	for _, id := range []string{"demo/a", "demo/b", "demo/c"} {
		if ok, reason := e.AdmitCluster(ctx, id, "demo", Target{}, quarter); !ok {
			t.Fatalf("%s should be admitted: %s", id, reason)
		}
	}
	// The fleet's cluster is admitted and not yet made: another fleet's doesn't fit beside it.
	ok, reason := e.AdmitCluster(ctx, "other/x", "other", Target{}, quarter)
	if ok || !strings.Contains(reason, "waiting for Postgres cores: 0 of 0.5 in use") || !strings.Contains(reason, "fleet other needs a cluster (0.25) and 0.25 stays free for testing") {
		t.Fatalf("second fleet: %v %q", ok, reason)
	}
	// Asking again for an admitted one changes nothing.
	if ok, _ := e.AdmitCluster(ctx, "demo/a", "demo", Target{}, quarter); !ok {
		t.Fatal("an admitted migration stays admitted")
	}
	// The first migration makes the cluster; the place is held until the last one lets go.
	var tg Target
	if err := e.ProvisionTarget(ctx, &tg, space, ClusterName("demo"), 0.25, nil); err != nil {
		t.Fatal(err)
	}
	addMigration(t, e, "demo", "a", tg)
	for _, id := range []string{"demo/a", "demo/b", "demo/c"} {
		e.ReleaseCluster(id)
	}
	// A later migration of the fleet needs no cores: the cluster is there.
	if ok, reason := e.AdmitCluster(ctx, "demo/d", "demo", Target{}, quarter); !ok {
		t.Fatalf("a migration of a fleet with a cluster should be admitted: %s", reason)
	}
	// One whose cluster is recorded never waits either.
	if ok, _ := e.AdmitCluster(ctx, "demo/a", "demo", tg, quarter); !ok {
		t.Fatal("a provisioned migration should be admitted")
	}
	// The second fleet still waits, and is told which cluster holds the cores, once.
	addMigration(t, e, "demo", "b", tg)
	ok, reason = e.AdmitCluster(ctx, "other/x", "other", Target{}, quarter)
	if ok || !strings.Contains(reason, "0.25 of 0.5 in use") || !strings.Contains(reason, "Clusters holding cores: db-migrate-demo. Delete") {
		t.Fatalf("second fleet with the first one's cluster made: %v %q", ok, reason)
	}
	// Deleting the cluster frees the place.
	if err := e.DeleteTarget(ctx, &tg); err != nil {
		t.Fatal(err)
	}
	_, _ = e.Store.DB.Exec(ctx, "update migrations set target=$1 where fleet='demo'", mustJSONString(tg))
	if ok, reason := e.AdmitCluster(ctx, "other/x", "other", Target{}, quarter); !ok {
		t.Fatalf("after the delete: %q", reason)
	}
}

// 2 cores hold seven fleets' clusters and one test endpoint: the eighth fleet waits. Clusters
// admitted and not yet made count.
func TestAdmitClusterKeepsATestSlot(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t, 2)
	for i := 1; i <= 7; i++ {
		fleet := "f" + string(rune('0'+i))
		if ok, reason := e.AdmitCluster(ctx, fleet+"/a", fleet, Target{}, quarter); !ok {
			t.Fatalf("fleet %d should be admitted: %s", i, reason)
		}
	}
	if ok, reason := e.AdmitCluster(ctx, "f8/a", "f8", Target{}, quarter); ok || !strings.Contains(reason, "waiting for Postgres cores") {
		t.Fatalf("eighth fleet: %v %q", ok, reason)
	}
	// A fleet that gives its place back (its test never started) lets the next one in.
	e.ReleaseCluster("f7/a")
	if ok, reason := e.AdmitCluster(ctx, "f8/a", "f8", Target{}, quarter); !ok {
		t.Fatalf("after a release: %q", reason)
	}
	// Bigger endpoints from policy take more of the budget: 0.5 + 0.5 no longer fits beside seven.
	if ok, _ := e.AdmitCluster(ctx, "f9/a", "f9", Target{}, Sizes{Cluster: 0.5, Branch: 0.5}); ok {
		t.Fatal("a 0.5 + 0.5 fleet shouldn't fit")
	}
}

// Two migrations of a fleet that reach test together make one cluster between them.
func TestProvisionOnceForAFleet(t *testing.T) {
	ctx := context.Background()
	e, space := targetEnv(t, 0.5)
	const n = 5
	tgs := make([]Target, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) { errs <- e.ProvisionTarget(ctx, &tgs[i], space, ClusterName("demo"), 0.25, nil) }(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	for _, tg := range tgs {
		if tg.ClusterID == "" || tg.ClusterID != tgs[0].ClusterID {
			t.Fatalf("targets differ: %+v", tgs)
		}
	}
	if b, _ := e.TargetBudget(ctx); b.Used != 0.25 {
		t.Fatalf("one cluster should hold 0.25 cores: %+v", b)
	}
}

func TestAdmitClusterUnlinked(t *testing.T) {
	e, f := testEnv(t)
	f.SetCloud(false, true, 2)
	if ok, reason := e.AdmitCluster(context.Background(), "demo/a", "demo", Target{}, quarter); ok || reason != amp.NotLinked {
		t.Fatalf("unlinked: %v %q", ok, reason)
	}
}

// A create the account refuses (someone else took the cores) waits and goes through once they're free.
func TestProvisionWaitsOnFullBudget(t *testing.T) {
	ctx := context.Background()
	e, space := targetEnv(t, 0.25)
	var a Target
	if err := e.ProvisionTarget(ctx, &a, space, "db-migrate-a", 0.25, nil); err != nil {
		t.Fatal(err)
	}
	reasons := make(chan string, 100)
	done := make(chan error, 1)
	go func() {
		var b Target
		done <- e.ProvisionTarget(ctx, &b, space, "db-migrate-b", 0.25, func(r string) { reasons <- r })
	}()
	select {
	case r := <-reasons:
		if !strings.Contains(r, "budget is full") {
			t.Fatalf("reason %q", r)
		}
	case err := <-done:
		t.Fatalf("should wait, returned %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("no wait reason")
	}
	if err := e.DeleteTarget(ctx, &a); err != nil {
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
}

func TestSetWaiting(t *testing.T) {
	ctx := context.Background()
	e, _ := testEnv(t)
	_, _ = e.Store.DB.Exec(ctx, `insert into migrations(id, fleet, name, path, status) values('demo/a','demo','a','','ASSESSED')`)
	e.SetWaiting(ctx, "demo/a", "waiting for Postgres cores: 2 of 2 in use")
	var got string
	_ = e.Store.DB.QueryRow(ctx, "select coalesce(waiting_for,'') from migrations where id='demo/a'").Scan(&got)
	if !strings.Contains(got, "2 of 2") {
		t.Fatalf("waiting_for %q", got)
	}
	e.SetWaiting(ctx, "demo/a", "")
	_ = e.Store.DB.QueryRow(ctx, "select coalesce(waiting_for,'') from migrations where id='demo/a'").Scan(&got)
	if got != "" {
		t.Fatalf("not cleared: %q", got)
	}
}

func TestAllowedCIDRs(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("198.51.100.7\n")) }))
	defer srv.Close()
	t.Setenv("DB_MIGRATE_ALLOWED_CIDRS", "")
	t.Setenv("DB_MIGRATE_EGRESS_IP_URL", srv.URL)
	e, _ := testEnv(t)
	got, err := e.AllowedCIDRs(ctx)
	if err != nil || len(got) != 1 || got[0] != "198.51.100.7/32" {
		t.Fatalf("detected %v %v", got, err)
	}
	// Found once per run: the service going away doesn't matter after that.
	srv.Close()
	if got, err := e.AllowedCIDRs(ctx); err != nil || got[0] != "198.51.100.7/32" {
		t.Fatalf("cached %v %v", got, err)
	}
	// The override wins.
	t.Setenv("DB_MIGRATE_ALLOWED_CIDRS", "203.0.113.0/24, 2001:db8::/48")
	if got, err := e.AllowedCIDRs(ctx); err != nil || len(got) != 2 || got[0] != "203.0.113.0/24" {
		t.Fatalf("override %v %v", got, err)
	}
	for _, bad := range []string{"203.0.113.4", "203.0.0.0/16", "0.0.0.0/0", "2001:db8::/32", " , "} {
		if _, err := ParseCIDRs(bad); err == nil {
			t.Errorf("ParseCIDRs(%q) should fail", bad)
		}
	}
	// No answer and no override: say what to set.
	t.Setenv("DB_MIGRATE_ALLOWED_CIDRS", "")
	e2, _ := testEnv(t)
	if _, err := e2.AllowedCIDRs(ctx); err == nil || !strings.Contains(err.Error(), "DB_MIGRATE_ALLOWED_CIDRS") {
		t.Fatalf("unreachable service: %v", err)
	}
}

func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Admission is per fleet, not per cluster name. Two fleets can come to one cluster name
// (sales_eu and sales-eu are both db-migrate-sales-eu), each in its own targets datapack, and a cluster a
// migration got before clusters were per fleet can carry the name of another fleet's
// (db-migrate-demo-shipping). Each fleet needs cores of its own: on 0.5 cores the second one waits, or
// its cluster would take the cores the first one tests on.
func TestAdmitClusterIsPerFleetNotPerName(t *testing.T) {
	ctx := context.Background()
	e, space := targetEnv(t, 0.5)
	if ClusterName("sales_eu") != ClusterName("sales-eu") {
		t.Fatal("the two fleets should come to one cluster name")
	}
	// Admitted and not yet made: the other fleet doesn't join its place.
	if ok, reason := e.AdmitCluster(ctx, "sales_eu/a", "sales_eu", Target{}, quarter); !ok {
		t.Fatalf("first fleet: %s", reason)
	}
	if ok, reason := e.AdmitCluster(ctx, "sales-eu/a", "sales-eu", Target{}, quarter); ok || !strings.Contains(reason, "fleet sales-eu needs a cluster") {
		t.Fatalf("a fleet whose cluster name another fleet has pending: %v %q", ok, reason)
	}
	// Made: the other fleet still isn't taken for having it.
	var tg Target
	if err := e.ProvisionTarget(ctx, &tg, space, ClusterName("sales_eu"), 0.25, nil); err != nil {
		t.Fatal(err)
	}
	addMigration(t, e, "sales_eu", "a", tg)
	e.ReleaseCluster("sales_eu/a")
	if ok, reason := e.AdmitCluster(ctx, "sales-eu/a", "sales-eu", Target{}, quarter); ok || !strings.Contains(reason, "0.25 of 0.5 in use") {
		t.Fatalf("a fleet whose cluster name another fleet's cluster has: %v %q", ok, reason)
	}
	if ok, reason := e.AdmitCluster(ctx, "sales_eu/b", "sales_eu", Target{}, quarter); !ok {
		t.Fatalf("the fleet that has the cluster: %s", reason)
	}

	// Fleet demo's database shipping has an old cluster of its own, db-migrate-demo-shipping: fleet
	// demo-shipping, whose cluster would have that name, has no cluster, and neither has demo.
	e2, space2 := targetEnv(t, 0.5)
	var old Target
	if err := e2.ProvisionTarget(ctx, &old, space2, "db-migrate-demo-shipping", 0.25, nil); err != nil {
		t.Fatal(err)
	}
	addMigration(t, e2, "demo", "shipping", old)
	for _, fleet := range []string{"demo-shipping", "demo"} {
		if ok, reason := e2.AdmitCluster(ctx, fleet+"/x", fleet, Target{}, quarter); ok || !strings.Contains(reason, "waiting for Postgres cores") {
			t.Fatalf("fleet %s beside an old cluster named db-migrate-demo-shipping: %v %q", fleet, ok, reason)
		}
	}
}

// While a person deletes a fleet's cluster none of the fleet's migrations is admitted, with or
// without a cluster on record: the store still shows the cluster until the delete is through.
func TestAdmitClusterWaitsWhileTheClusterIsDeleted(t *testing.T) {
	ctx := context.Background()
	e, space := targetEnv(t, 2)
	var tg Target
	if err := e.ProvisionTarget(ctx, &tg, space, ClusterName("demo"), 0.25, nil); err != nil {
		t.Fatal(err)
	}
	e.SetDeleting("demo", true)
	for _, have := range []Target{tg, {}} {
		if ok, reason := e.AdmitCluster(ctx, "demo/a", "demo", have, quarter); ok || !strings.Contains(reason, "to be deleted") {
			t.Fatalf("during the delete: %v %q", ok, reason)
		}
	}
	if ok, reason := e.AdmitCluster(ctx, "other/a", "other", Target{}, quarter); !ok {
		t.Fatalf("another fleet: %s", reason)
	}
	e.SetDeleting("demo", false)
	if ok, reason := e.AdmitCluster(ctx, "demo/a", "demo", tg, quarter); !ok {
		t.Fatalf("after the delete: %s", reason)
	}
}

// The secret every cluster password comes from is made once, and a secret that can't be read is an
// error: it is never replaced.
func TestSecretIsNeverReplaced(t *testing.T) {
	cfg := config.Config{Home: t.TempDir()}
	e := &Env{Cfg: cfg}
	pw, err := e.password("target/x")
	if err != nil || len(pw) != 32 {
		t.Fatalf("first password: %q %v", pw, err)
	}
	if pw2, err := (&Env{Cfg: cfg}).password("target/x"); err != nil || pw2 != pw {
		t.Fatalf("a later process derived %q, %v", pw2, err)
	}
	if os.Getuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	p := cfg.Path("secret")
	before, _ := os.ReadFile(p)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(p, 0o600) }()
	if _, err := (&Env{Cfg: cfg}).password("target/x"); err == nil {
		t.Fatal("an unreadable secret gave a password")
	}
	_ = os.Chmod(p, 0o600)
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("an unreadable secret was replaced")
	}
}
