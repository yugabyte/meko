// Package sandbox is how the factory tests a target without touching it: a throwaway copy-on-write
// branch of a fleet's target cluster, with its own endpoint. A branch sees what its parent holds
// and nothing written on it reaches the target. Every test run on a cluster shares one branch
// (Acquire and Release): the first run makes it, the last one out drops it, and each run works in
// scratch databases of its own. On Meko Cloud a branch and its endpoint take about a minute to
// make. Workers ask the target provider for them; agents never hold a credential and never reach a
// sandbox: the worker runs every test itself.
//
// The target (package mf) is where a fleet's migrations land; the sandbox only borrows its cluster.
// Branches are named db-migrate-<tag>-<suffix>. The ones an earlier factory process left are dropped the
// first time a cluster's sandbox is used, and the sweeper drops any older than branch_ttl_minutes
// that isn't in use. Two limits hold a sandbox back: a Budget shared by every cluster keeps the
// cores of the factory's live sandboxes under sandbox.core_cap, and the provider's own budget (the
// account's, which counts target clusters and anything else the account runs) must have room.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
)

// AMP is the sandbox on one cluster: one live branch that every test run on the cluster shares,
// and the budget it counts against.
type AMP struct {
	P        target.Provider
	Space    string // where the cluster lives (the fleet's targets datapack)
	Cluster  string // cluster id
	Password string // the cluster's login password; branches inherit it
	Budget   *Budget
	// Cores is the size of the branch's endpoint (target.DefaultCores when zero).
	Cores float64
	// Ready waits until Postgres answers at a DSN (target.WaitReady unless a test replaces it).
	Ready func(ctx context.Context, dsn string, within time.Duration) error
	// Poll is how long a sandbox waits between looks at a full budget (5 s when zero).
	Poll time.Duration

	mu      sync.Mutex
	live    *Branch       // the branch in use, nil when there is none
	users   int           // test runs that hold live
	busy    chan struct{} // closed when the create or drop that is under way ends
	cleaned bool          // branches left by an earlier process were dropped
}

// For returns the sandbox on a cluster.
func For(p target.Provider, space, cluster, password string, b *Budget) *AMP {
	if b == nil {
		b = &Budget{}
	}
	return &AMP{P: p, Space: space, Cluster: cluster, Password: password, Budget: b, Ready: target.WaitReady}
}

// Budget is the factory's share of the cores for sandboxes, across clusters.
type Budget struct {
	CoreCap float64

	mu    sync.Mutex
	inUse float64
	wake  chan struct{}
}

// Branch is a live sandbox.
type Branch struct {
	ID        string    `json:"branch_id"`
	Name      string    `json:"name"`
	Addr      string    `json:"address"`
	CreatedAt time.Time `json:"created_at"`
	// DSN connects to the branch's postgres database.
	DSN   string  `json:"-"`
	cores float64 // reserved against CoreCap
}

var unsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// maxTag is the most of a tag a branch name keeps, so a name is at most 62 characters
// (db-migrate-, the tag, a dash and 13 digits of milliseconds): the longest branch names have been
// in Meko Cloud, whose own limit isn't known.
const maxTag = 37

// Name builds a sandbox branch name: db-migrate-<tag>-<unix ms>.
func Name(tag string) string {
	t := strings.Trim(unsafe.ReplaceAllString(strings.ToLower(tag), "-"), "-")
	if len(t) > maxTag {
		t = t[:maxTag]
	}
	return fmt.Sprintf("db-migrate-%s-%d", t, time.Now().UnixNano()/1e6)
}

// reserve waits until a sandbox's cores (cost) fit under CoreCap. One sandbox is always let through,
// so a cap smaller than one endpoint doesn't stop every test.
func (b *Budget) reserve(ctx context.Context, cost float64, wait func(string)) (float64, error) {
	for {
		b.mu.Lock()
		if b.wake == nil {
			b.wake = make(chan struct{})
		}
		if b.CoreCap <= 0 || b.inUse+cost <= b.CoreCap || b.inUse == 0 {
			b.inUse += cost
			b.mu.Unlock()
			return cost, nil
		}
		wake, inUse, limit := b.wake, b.inUse, b.CoreCap
		b.mu.Unlock()
		if wait != nil {
			wait(fmt.Sprintf("waiting for a test slot: the factory's tests hold %g of the %g cores sandbox.core_cap allows", inUse, limit))
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-wake:
		case <-time.After(5 * time.Second):
		}
	}
}

func (b *Budget) release(cost float64) {
	b.mu.Lock()
	b.inUse -= cost
	if b.wake != nil {
		close(b.wake)
		b.wake = nil
	}
	b.mu.Unlock()
}

// SetCap changes the core cap (policy can change it between runs).
func (b *Budget) SetCap(c float64) {
	b.mu.Lock()
	b.CoreCap = c
	b.mu.Unlock()
}

// InUse reports the cores live sandboxes hold.
func (b *Budget) InUse() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inUse
}

// SetCores sets the size of the endpoint of the next branch made.
func (a *AMP) SetCores(c float64) {
	a.mu.Lock()
	a.Cores = c
	a.mu.Unlock()
}

// InUse reports the cores live sandboxes hold (across clusters).
func (a *AMP) InUse() float64 { return a.Budget.InUse() }

// Acquire returns the cluster's test branch for one test run, which gives it back with Release.
// Every run on the cluster shares the branch: the first one makes it (a fork of the default branch
// with its own endpoint, about a minute on Meko Cloud) and the others join it. Each run works in
// scratch databases of its own, so runs don't see each other. Making the branch waits, for as long
// as it takes, while its cores don't fit: first under the factory's own cap, then in the account's
// budget. wait, when set, is told why it is waiting and "" once it no longer is.
func (a *AMP) Acquire(ctx context.Context, tag string, wait func(reason string)) (*Branch, error) {
	said := false
	defer func() {
		if said && wait != nil {
			wait("")
		}
	}()
	for {
		a.mu.Lock()
		if a.live != nil {
			a.users++
			b := a.live
			a.mu.Unlock()
			return b, nil
		}
		if busy := a.busy; busy != nil {
			a.mu.Unlock()
			if wait != nil {
				wait("waiting for the fleet's test branch: another test run is making it")
				said = true
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-busy:
			}
			continue
		}
		busy := make(chan struct{})
		a.busy = busy
		clean := !a.cleaned
		a.mu.Unlock()
		if clean {
			done := a.dropLeftovers(ctx)
			a.mu.Lock()
			a.cleaned = done
			a.mu.Unlock()
		}
		b, err := a.make(ctx, tag, wait)
		a.mu.Lock()
		if err == nil {
			a.live, a.users = b, 1
		}
		a.busy = nil
		a.mu.Unlock()
		close(busy)
		return b, err
	}
}

// Release gives the test branch back. The last run to do so drops the branch (its endpoint goes
// with it) and frees its cores.
func (a *AMP) Release(ctx context.Context, b *Branch) error {
	if b == nil {
		return nil
	}
	a.mu.Lock()
	if a.live != b {
		a.mu.Unlock()
		return nil
	}
	if a.users--; a.users > 0 {
		a.mu.Unlock()
		return nil
	}
	// A run that comes now waits for the drop, then makes a new branch: the cores are free by then.
	busy := make(chan struct{})
	a.live, a.busy = nil, busy
	a.mu.Unlock()
	err := a.P.DeleteBranch(ctx, a.Space, a.Cluster, b.ID)
	a.Budget.release(b.cores)
	a.mu.Lock()
	if err != nil {
		// The branch is still there, holding its cores: the next run drops it before it makes one.
		a.cleaned = false
	}
	a.busy = nil
	a.mu.Unlock()
	close(busy)
	return err
}

// dropLeftovers deletes the factory's branches (db-migrate-*) that are on the cluster while none is in
// use: before this process made any (a crashed or restarted factory left them), and after a
// branch's delete failed. Test runs live in the factory's process and the caller holds the
// sandbox, so none of them is in use, and each holds cores a small account needs to test at all.
// It reports whether every one is gone; if not, the next run tries again.
func (a *AMP) dropLeftovers(ctx context.Context) bool {
	list, err := a.P.ListBranches(ctx, a.Space, a.Cluster)
	if err != nil {
		return false
	}
	ok := true
	for _, b := range list {
		if strings.HasPrefix(b.Name, "db-migrate-") {
			if a.P.DeleteBranch(ctx, a.Space, a.Cluster, b.ID) != nil {
				ok = false
			}
		}
	}
	return ok
}

func (a *AMP) make(ctx context.Context, tag string, wait func(string)) (*Branch, error) {
	a.mu.Lock()
	size := a.Cores
	a.mu.Unlock()
	if size <= 0 {
		size = target.DefaultCores
	}
	cost, err := a.Budget.reserve(ctx, size, wait)
	if err != nil {
		return nil, err
	}
	b, err := a.create(ctx, Name(tag), cost, wait)
	if wait != nil {
		wait("")
	}
	if err != nil {
		a.Budget.release(cost)
		return nil, err
	}
	b.cores = cost
	return b, nil
}

func (a *AMP) create(ctx context.Context, name string, cost float64, wait func(string)) (*Branch, error) {
	poll := a.Poll
	if poll <= 0 {
		poll = 5 * time.Second
	}
	pause := func(reason string) error {
		if wait != nil {
			wait(reason)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
			return nil
		}
	}
	var tb *target.Branch
	for {
		bud, err := a.P.Budget(ctx)
		if err != nil {
			return nil, err
		}
		if !bud.Fits(cost) {
			if err := pause(fmt.Sprintf("waiting for Postgres cores to test on: %g of %g in use in the Meko Cloud account", bud.Used, bud.Max)); err != nil {
				return nil, err
			}
			continue
		}
		tb, err = a.P.CreateBranch(ctx, a.Space, a.Cluster, name, cost)
		if err == nil {
			break
		}
		// Someone else took the cores between the look and the create: wait like any full budget.
		if !errors.Is(err, target.ErrNoCores) {
			return nil, fmt.Errorf("sandbox %s: %w", name, err)
		}
		if err := pause("waiting for Postgres cores to test on: the Meko Cloud account's budget is full"); err != nil {
			return nil, err
		}
	}
	b := &Branch{ID: tb.ID, Name: tb.Name, Addr: tb.Address, CreatedAt: tb.CreatedAt}
	b.DSN = target.DSN(tb.Address, tb.User, a.Password, "postgres")
	if err := a.Ready(ctx, b.DSN, 3*time.Minute); err != nil {
		_ = a.P.DeleteBranch(context.WithoutCancel(ctx), a.Space, a.Cluster, b.ID)
		return nil, fmt.Errorf("sandbox %s at %s: %w", name, b.Addr, err)
	}
	return b, nil
}

// Sweep drops factory branches (db-migrate-*) older than ttl that a crashed worker left behind. The branch
// in use is never one of them.
func (a *AMP) Sweep(ctx context.Context, ttl time.Duration) (int, error) {
	list, err := a.P.ListBranches(ctx, a.Space, a.Cluster)
	if err != nil {
		return 0, err
	}
	a.mu.Lock()
	var live string
	if a.live != nil {
		live = a.live.ID
	}
	making := a.busy != nil
	a.mu.Unlock()
	if making {
		return 0, nil // a branch is being made or dropped: look again next time
	}
	n := 0
	for _, b := range list {
		if b.ID != live && strings.HasPrefix(b.Name, "db-migrate-") && time.Since(b.CreatedAt) > ttl {
			if a.P.DeleteBranch(ctx, a.Space, a.Cluster, b.ID) == nil {
				n++
			}
		}
	}
	return n, nil
}
