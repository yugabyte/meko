package mf

import (
	"context"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
)

// A fleet override that doesn't fit the run context is refused, and the fleet's policy still
// resolves; a good one is written.
func TestSetContextRefusesBadFleetValue(t *testing.T) {
	ctx := WithProject(context.Background(), "acme")
	e, _ := testEnv(t)
	project(t, e)
	pol, err := e.Pack(ctx, e.PolicyPack("acme"))
	if err != nil {
		t.Fatal(err)
	}
	rc := runctx.Default()
	rc.Version = 1
	if _, _, err := e.WritePointer(ctx, pol, "", meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "1", "scope": "org"}, Summary: "run context v1"}, "run_context.json", rc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.EnsureFleet(ctx, "acme", "demo"); err != nil {
		t.Fatal(err)
	}
	slots := []string{"concurrency", "worker_slots"}
	if _, err := e.SetContext(ctx, "fleet", "demo", slots, "lots"); err == nil || !strings.Contains(err.Error(), "invalid value") {
		t.Fatalf("a bad fleet value: %v", err)
	}
	e.dropContext("acme")
	if _, err := e.ResolveContext(ctx, "demo", "", "test"); err != nil {
		t.Fatalf("the fleet no longer resolves: %v", err)
	}
	if v, err := e.SetContext(ctx, "fleet", "demo", slots, "3"); err != nil || v != 1 {
		t.Fatalf("a good fleet value: v%d %v", v, err)
	}
	if _, err := e.SetContext(ctx, "fleet", "demo", slots, "lots"); err == nil {
		t.Fatal("a bad value over an existing override was written")
	}
	e.dropContext("acme")
	res, err := e.ResolveContext(ctx, "demo", "", "test")
	if err != nil || res.RC.Concurrency.WorkerSlots != 3 || res.FleetVersion != 1 {
		t.Fatalf("fleet policy: slots %d v%d %v", res.RC.Concurrency.WorkerSlots, res.FleetVersion, err)
	}
}
