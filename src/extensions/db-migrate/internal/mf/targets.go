package mf

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/sandbox"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/source"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
)

// Target is where a migration lands. The user doesn't give one: the factory's provider
// (Env.Target; Meko Cloud's Postgres) is the only kind, and submit records it. A fleet has one
// cluster, in the fleet's targets datapack, and each of its migrations has a database of its own in
// it. The test stage of the fleet's first migration makes the cluster (ProvisionTarget); every
// migration records it here. Testing never writes to those databases: the sandbox (Env.Sandbox)
// borrows the cluster for a throwaway branch. A migration tested before clusters were per fleet
// keeps the cluster it has.
type Target struct {
	Kind string `json:"kind"`
	// Set by the factory when the test stage provisions the cluster.
	Space     string `json:"space,omitempty"`   // where the cluster lives: the id of the fleet's targets datapack
	Cluster   string `json:"cluster,omitempty"` // the cluster's name
	ClusterID string `json:"cluster_id,omitempty"`
	Address   string `json:"address,omitempty"` // host:port of its endpoint
	User      string `json:"user,omitempty"`    // the role to log in as
	// Cores is what the cluster's endpoint holds of the account's cores.
	Cores float64 `json:"cores,omitempty"`
	// Deleted is set when a person deleted the cluster (DeleteTarget); test makes a new one.
	Deleted bool `json:"deleted,omitempty"`
}

// Provisioned says the migration has a cluster to connect to.
func (t Target) Provisioned() bool { return t.ClusterID != "" && t.Address != "" && !t.Deleted }

// Describe names the target without credentials (for traces and the API).
func (t Target) Describe() string {
	switch {
	case t.Deleted:
		return fmt.Sprintf("Meko Cloud Postgres cluster %s (deleted)", t.Cluster)
	case t.Cluster != "":
		return fmt.Sprintf("Meko Cloud Postgres cluster %s at %s", t.Cluster, t.Address)
	}
	return "Meko Cloud Postgres"
}

var unsafeName = regexp.MustCompile(`[^a-z0-9-]+`)

// ClusterName is the target cluster a fleet's migrations land in: db-migrate-<fleet>.
func ClusterName(fleet string) string {
	n := strings.Trim(unsafeName.ReplaceAllString(strings.ToLower("db-migrate-"+fleet), "-"), "-")
	if len(n) > 60 {
		n = n[:60]
	}
	return n
}

// ProvisionTarget makes sure the cluster exists in space (the fleet's targets datapack), creating
// it the first time with an endpoint of cores vCPU and reusing it after, waits until Postgres
// answers, and records it in t. Migrations of one fleet that ask at the same time take turns, so
// the cluster is made once. A create the account's budget refuses waits and tries again; wait is
// told why.
func (e *Env) ProvisionTarget(ctx context.Context, t *Target, space, cluster string, cores float64, wait func(reason string)) error {
	e.mu.Lock()
	if e.making == nil {
		e.making = map[string]*sync.Mutex{}
	}
	lock := e.making[space+"/"+cluster]
	if lock == nil {
		lock = &sync.Mutex{}
		e.making[space+"/"+cluster] = lock
	}
	e.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()
	password, err := e.password("target/" + cluster)
	if err != nil {
		return err
	}
	var cl *target.Cluster
	for {
		var err error
		if cl, err = e.Target.CreateCluster(ctx, space, cluster, password, cores); err == nil {
			break
		}
		if !errors.Is(err, target.ErrNoCores) {
			return err
		}
		if wait != nil {
			wait("waiting for Postgres cores: the Meko Cloud account's budget is full")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(e.poll()):
		}
	}
	e.forgetBudget()
	if wait != nil {
		wait("")
	}
	*t = Target{Kind: e.Target.Kind(), Space: space, Cluster: cl.Name, ClusterID: cl.ID, Address: cl.Address, User: cl.User, Cores: cl.Cores}
	return e.ready()(ctx, target.DSN(cl.Address, cl.User, password, "postgres"), 3*time.Minute)
}

func (e *Env) ready() func(context.Context, string, time.Duration) error {
	if e.Ready != nil {
		return e.Ready
	}
	return target.WaitReady
}

func (e *Env) poll() time.Duration {
	if e.Poll > 0 {
		return e.Poll
	}
	return 10 * time.Second
}

// TargetDSN connects to the postgres database of a migration's provisioned target cluster.
func (e *Env) TargetDSN(t Target) (string, error) {
	if t.Deleted {
		return "", fmt.Errorf("the target cluster %s was deleted; the test stage makes a new one", t.Cluster)
	}
	if !t.Provisioned() {
		return "", fmt.Errorf("the target cluster isn't made yet (the test stage makes it)")
	}
	pw, err := e.password("target/" + t.Cluster)
	if err != nil {
		return "", err
	}
	return target.DSN(t.Address, t.User, pw, "postgres"), nil
}

// Connection is how a person connects to a migration's database. It holds the password: it goes to
// the person who asked in the factory UI or CLI, and nowhere else (no trace, no Meko write, no agent).
type Connection struct {
	Host     string `json:"host"`
	Port     string `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	Password string `json:"password"`
	URL      string `json:"url"`
}

// ConnectionInfo is the connection to database db in a migration's target cluster.
func (e *Env) ConnectionInfo(t Target, db string) (*Connection, error) {
	if _, err := e.TargetDSN(t); err != nil {
		return nil, err
	}
	if db == "" {
		db = "postgres"
	}
	host, port, err := net.SplitHostPort(t.Address)
	if err != nil {
		return nil, err
	}
	pw, err := e.password("target/" + t.Cluster)
	if err != nil {
		return nil, err
	}
	// For a person's own client (psql, an app): the plain form, without the settings the factory's
	// driver needs.
	u := &url.URL{Scheme: "postgres", User: url.UserPassword(t.User, pw), Host: t.Address, Path: "/" + db, RawQuery: "sslmode=require"}
	return &Connection{Host: host, Port: port, Database: db, User: t.User, Password: pw, URL: u.String()}, nil
}

// DeleteTarget deletes the target cluster t names, with every database in it, and marks t deleted.
// Every other migration that holds the cluster must be marked too (Factory.DeleteCluster does).
func (e *Env) DeleteTarget(ctx context.Context, t *Target) error {
	if t.ClusterID == "" {
		return fmt.Errorf("there is no target cluster to delete")
	}
	if err := e.Target.DeleteCluster(ctx, t.Space, t.ClusterID); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.sandboxes, t.ClusterID)
	e.mu.Unlock()
	e.forgetBudget()
	t.MarkDeleted()
	return nil
}

// MarkDeleted records that t's cluster is gone.
func (t *Target) MarkDeleted() { t.ClusterID, t.Address, t.Cores, t.Deleted = "", "", 0, true }

// password derives the login password of a cluster the factory provisions from the factory's
// secret (its home folder's secret file, made on first use), so no password is stored or passed.
// A secret that can't be read is an error, never replaced: every cluster's password comes from it.
func (e *Env) password(name string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.passwordLocked(name)
}

func (e *Env) passwordLocked(name string) (string, error) {
	if e.secret == nil {
		b, err := e.loadSecret()
		if err != nil {
			return "", err
		}
		e.secret = b
	}
	m := hmac.New(sha256.New, e.secret)
	m.Write([]byte(name))
	return hex.EncodeToString(m.Sum(nil))[:32], nil
}

// loadSecret reads the factory's secret file, or makes it when there is none.
func (e *Env) loadSecret() ([]byte, error) {
	p := e.Cfg.Path("secret")
	b, err := os.ReadFile(p)
	if err == nil {
		if len(b) < 32 {
			return nil, fmt.Errorf("the factory's secret file %s is damaged: restore it from a backup", p)
		}
		return b, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the factory's secret: %w", err)
	}
	b = make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, fmt.Errorf("make the factory's secret: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return e.loadSecret() // another process made it first
	}
	if err != nil {
		return nil, fmt.Errorf("make the factory's secret: %w", err)
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return nil, fmt.Errorf("make the factory's secret: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(p)
		return nil, fmt.Errorf("make the factory's secret: %w", err)
	}
	return b, nil
}

// Sandbox returns the sandbox on a migration's target cluster: the throwaway branch the cluster's
// test runs share. Every cluster's sandbox counts against one budget, whose core cap budget sets.
func (e *Env) Sandbox(t Target, budget runctx.Sandbox) (*sandbox.AMP, error) {
	if !t.Provisioned() {
		return nil, fmt.Errorf("the target cluster isn't made yet (the test stage makes it)")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.budget == nil {
		e.budget = &sandbox.Budget{}
	}
	e.budget.SetCap(budget.CoreCap)
	if e.sandboxes == nil {
		e.sandboxes = map[string]*sandbox.AMP{}
	}
	a := e.sandboxes[t.ClusterID]
	if a == nil {
		pw, err := e.passwordLocked("target/" + t.Cluster)
		if err != nil {
			return nil, err
		}
		a = sandbox.For(e.Target, t.Space, t.ClusterID, pw, e.budget)
		a.Ready, a.Poll = e.ready(), e.Poll
		e.sandboxes[t.ClusterID] = a
	}
	a.SetCores(budget.Cores())
	return a, nil
}

// SandboxCores is the cores live sandboxes hold, across clusters.
func (e *Env) SandboxCores() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.budget == nil {
		return 0
	}
	return e.budget.InUse()
}

// SourceDB connects to one database of a source over the connection a submission gave: a literal
// URL (sqlserver://user:pass@host:port) or an env: reference resolved here, on the server.
func (e *Env) SourceDB(kind, connection, database string) (*sql.DB, error) {
	dsn, err := ResolveConnection(kind, connection)
	if err != nil {
		return nil, err
	}
	return source.Open(dsn, database)
}

// ResolveConnection checks a submission's source connection and returns the DSN to dial.
func ResolveConnection(kind, connection string) (string, error) {
	if kind != "" && kind != "sqlserver" {
		return "", fmt.Errorf("source kind %q is not supported (sqlserver only)", kind)
	}
	dsn := runctx.Resolve(connection)
	if dsn == "" {
		if strings.HasPrefix(connection, "env:") {
			return "", fmt.Errorf("connection %s: that variable isn't set in the factory's environment", connection)
		}
		return "", fmt.Errorf("a source connection is required")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "sqlserver" || u.Host == "" {
		return "", fmt.Errorf("source connection must be sqlserver://user:password@host:port (special characters percent-encoded)")
	}
	return dsn, nil
}

// DescribeConnection names a source connection without its credentials: "sqlserver at host:port
// (env:NAME)". This is the only form that reaches Meko, the trace or the API.
func DescribeConnection(kind, connection string) string {
	if kind == "" {
		kind = "sqlserver"
	}
	host := "?"
	if u, err := url.Parse(runctx.Resolve(connection)); err == nil && u.Host != "" {
		host = u.Host
	}
	d := kind + " at " + host
	if strings.HasPrefix(connection, "env:") {
		d += " (" + connection + ")"
	}
	return d
}
