package mf

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/target"
)

// The account's Postgres cores are shared by everything the factory makes: each fleet's cluster
// holds one endpoint for good, and a fleet under test holds one more for its test branch. A new
// cluster is admitted only while one more test endpoint would still fit after it, so the clusters
// can never take every core and leave nothing to test on (which no later event would undo).

// Sizes is what a fleet's two endpoints take: its cluster's and its test branch's.
type Sizes struct {
	Cluster float64
	Branch  float64
}

// SizesOf reads the sizes from policy (0.25 each when it gives none).
func SizesOf(rc runctx.RunContext) Sizes {
	return Sizes{Cluster: rc.Target.Cores(), Branch: rc.Sandbox.Cores()}
}

// Need is the cores a fleet takes while it is tested.
func (s Sizes) Need() float64 { return s.Cluster + s.Branch }

// TargetBudget is the provider's budget, read at most every few seconds.
func (e *Env) TargetBudget(ctx context.Context) (target.Budget, error) {
	e.mu.Lock()
	b, at := e.tbudget, e.tbudgetAt
	e.mu.Unlock()
	if !at.IsZero() && time.Since(at) < 3*time.Second {
		return b, nil
	}
	b, err := e.Target.Budget(ctx)
	if err != nil {
		return b, err
	}
	e.mu.Lock()
	e.tbudget, e.tbudgetAt = b, time.Now()
	e.mu.Unlock()
	return b, nil
}

// Linked says whether Meko is linked to Meko Cloud, asked at most every few seconds. A Meko that
// can't say counts as not linked, with why.
func (e *Env) Linked(ctx context.Context) (bool, error) {
	e.mu.Lock()
	linked, err, at := e.linked, e.linkedErr, e.linkedAt
	e.mu.Unlock()
	if !at.IsZero() && time.Since(at) < 5*time.Second {
		return linked, err
	}
	linked, err = e.Meko.CloudLinked(ctx)
	e.mu.Lock()
	e.linked, e.linkedErr, e.linkedAt = linked, err, time.Now()
	e.mu.Unlock()
	return linked, err
}

// LinkWait is why a stage that needs Meko Cloud can't run now ("" when it can): the stages from
// test on write to a cluster there.
func (e *Env) LinkWait(ctx context.Context) string {
	linked, err := e.Linked(ctx)
	switch {
	case err != nil:
		return "can't tell whether Meko is linked to Meko Cloud: " + err.Error()
	case !linked:
		return target.NotLinked
	}
	return ""
}

// LocalDatapacks is Meko's answer to which datapacks it keeps on this computer, and whether it can
// move one to Meko Cloud, asked at most every 30 seconds (the board polls it).
func (e *Env) LocalDatapacks(ctx context.Context) ([]string, bool, error) {
	e.mu.Lock()
	ids, can, at := e.localIDs, e.localCan, e.localAt
	e.mu.Unlock()
	if !at.IsZero() && time.Since(at) < 30*time.Second {
		return ids, can, nil
	}
	ids, can, err := e.Meko.LocalDatapacks(ctx)
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	e.localIDs, e.localCan, e.localAt = ids, can, time.Now()
	e.mu.Unlock()
	return ids, can, nil
}

// ForgetLink drops what Linked and CheckTarget remember, so the next look asks Meko again.
func (e *Env) ForgetLink() {
	e.mu.Lock()
	e.linkedAt, e.tcheckAt, e.localAt = time.Time{}, time.Time{}, time.Time{}
	e.mu.Unlock()
}

// CheckTarget is the provider's Check for a fleet that takes need cores, asked at most every few
// seconds (the orchestrator asks on every cycle for every migration waiting to test).
func (e *Env) CheckTarget(ctx context.Context, need float64) error {
	e.mu.Lock()
	err, at, was := e.tcheck, e.tcheckAt, e.tcheckNeed
	e.mu.Unlock()
	if !at.IsZero() && was == need && time.Since(at) < 5*time.Second {
		return err
	}
	err = e.Target.Check(ctx, need)
	e.mu.Lock()
	e.tcheck, e.tcheckAt, e.tcheckNeed = err, time.Now(), need
	e.mu.Unlock()
	return err
}

func (e *Env) forgetBudget() {
	e.mu.Lock()
	e.tbudgetAt = time.Time{}
	e.mu.Unlock()
}

// AdmitCluster says whether a migration of fleet may start test now, and if not, why it waits.
// Test makes the fleet's cluster first, the one cluster every migration of the fleet lands in. The
// migration may start when Meko is linked to Meko Cloud and the cluster exists or is already being
// made for another migration of the fleet. A fleet with no cluster is admitted when the budget
// holds its cluster's endpoint plus one test endpoint, counting the clusters of fleets already
// admitted and not yet made. An admitted migration holds its place until ReleaseCluster.
//
// The fleet is the key, not the cluster's name: two fleets can come to one cluster name
// (sales_eu and sales-eu are both mf-sales-eu), each in its own targets datapack, and each needs
// cores of its own.
func (e *Env) AdmitCluster(ctx context.Context, id, fleet string, t Target, sz Sizes) (bool, string) {
	if e.Deleting(fleet) {
		return false, "waiting for the target cluster of fleet " + fleet + " to be deleted"
	}
	if t.Provisioned() {
		if why := e.LinkWait(ctx); why != "" {
			return false, why
		}
		return true, ""
	}
	if err := e.CheckTarget(ctx, sz.Need()); err != nil {
		return false, err.Error()
	}
	b, err := e.TargetBudget(ctx)
	if err != nil {
		return false, "Meko Cloud's Postgres isn't answering: " + err.Error()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pending == nil {
		e.pending = map[string]*pendingCluster{}
	}
	p := e.pending[fleet]
	if p != nil && p.ids[id] {
		return true, ""
	}
	if p == nil && !e.fleetHasCluster(ctx, fleet) {
		var held float64
		for _, q := range e.pending {
			held += q.cores
		}
		if !b.Fits(held + sz.Need()) {
			reason := fmt.Sprintf("waiting for Postgres cores: %g of %g in use in the Meko Cloud account; fleet %s needs a cluster (%g) and %g stays free for testing",
				b.Used, b.Max, fleet, sz.Cluster, sz.Branch)
			if names := e.holders(ctx); len(names) > 0 {
				reason += ". Clusters holding cores: " + strings.Join(names, ", ") + ". Delete one you no longer need (Settings, the fleet's target cluster)"
			}
			return false, reason
		}
		p = &pendingCluster{ids: map[string]bool{}, cores: sz.Cluster}
		e.pending[fleet] = p
	}
	if p == nil {
		return true, "" // the cluster is there: it holds its cores already
	}
	p.ids[id] = true
	return true, ""
}

// pendingCluster is a fleet's cluster admitted and not yet made: the migrations waiting for it,
// and the cores its endpoint will take.
type pendingCluster struct {
	ids   map[string]bool
	cores float64
}

// ReleaseCluster gives back the place AdmitCluster held for a migration (its fleet's cluster is
// made and now counts in the budget, or the test stage ended without making it).
func (e *Env) ReleaseCluster(id string) {
	e.mu.Lock()
	for fleet, p := range e.pending {
		delete(p.ids, id)
		if len(p.ids) == 0 {
			delete(e.pending, fleet)
		}
	}
	e.mu.Unlock()
}

// fleetHasCluster says whether a migration of fleet already holds the fleet's cluster. A cluster
// one of its migrations got before clusters were per fleet (mf-<fleet>-<name>) isn't the fleet's.
func (e *Env) fleetHasCluster(ctx context.Context, fleet string) bool {
	rows, err := e.Store.DB.Query(ctx, "select coalesce(target,'') from migrations where fleet=$1", fleet)
	if err != nil {
		return false
	}
	defer rows.Close()
	name := ClusterName(fleet)
	for rows.Next() {
		var raw string
		var t Target
		if rows.Scan(&raw) == nil && json.Unmarshal([]byte(raw), &t) == nil && t.Provisioned() && t.Cluster == name {
			return true
		}
	}
	return false
}

// SetDeleting marks a fleet whose target cluster a person is deleting (on), until the delete is
// over (off). While it is marked none of the fleet's migrations starts a stage: the cluster still
// looks provisioned in the store until the delete has gone through.
func (e *Env) SetDeleting(fleet string, on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.deleting == nil {
		e.deleting = map[string]bool{}
	}
	if on {
		e.deleting[fleet] = true
	} else {
		delete(e.deleting, fleet)
	}
}

// Deleting says whether fleet's target cluster is being deleted.
func (e *Env) Deleting(fleet string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.deleting[fleet]
}

// targets returns the provisioned target of every migration.
func (e *Env) targets(ctx context.Context) []Target {
	rows, err := e.Store.DB.Query(ctx, "select coalesce(target,'') from migrations")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Target
	for rows.Next() {
		var raw string
		var t Target
		if rows.Scan(&raw) == nil && json.Unmarshal([]byte(raw), &t) == nil && t.Provisioned() {
			out = append(out, t)
		}
	}
	return out
}

// holders names the target clusters the factory's migrations hold, each once.
func (e *Env) holders(ctx context.Context) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range e.targets(ctx) {
		if !seen[t.ClusterID] {
			seen[t.ClusterID] = true
			out = append(out, t.Cluster)
		}
	}
	sort.Strings(out)
	return out
}

// SetWaiting records why a migration is waiting ("" when it no longer is), for the board.
func (e *Env) SetWaiting(ctx context.Context, id, reason string) {
	var cur string
	_ = e.Store.DB.QueryRow(ctx, "select coalesce(waiting_for,'') from migrations where id=$1", id).Scan(&cur)
	if cur == reason {
		return
	}
	_, _ = e.Store.DB.Exec(ctx, "update migrations set waiting_for=nullif($2,'') where id=$1", id, reason)
	if reason != "" {
		e.Store.Emit(ctx, "waiting", id, reason)
	}
}
