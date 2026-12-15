// Package target is what the factory needs from the place migrations land: clusters to migrate
// into, throwaway branches of them to test on, and the compute budget both draw from. The stages
// and the sandbox use only this interface. One implementation exists (package amp: Postgres in
// Meko Cloud), and the user doesn't choose: the factory picks it.
package target

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultCores is the size of an endpoint when policy gives none: 0.25 vCPU. A fleet's cluster and
// its test branch at this size fit the smallest account (the free tier's 0.5 cores).
const DefaultCores = 0.25

// CPU writes cores as a Kubernetes CPU quantity ("250m").
func CPU(cores float64) string {
	if cores <= 0 {
		cores = DefaultCores
	}
	return fmt.Sprintf("%dm", int(math.Round(cores*1000)))
}

// NotLinked is what a provider's Check says when Meko isn't linked to Meko Cloud. Nothing before
// the test stage needs the link: a database is assessed, planned and translated without it, and
// waits at test with this as its reason.
const NotLinked = "Meko isn't linked to Meko Cloud, where the translation is tested and the data goes. Link it in Meko's Settings › Meko Cloud, or run `meko cloud-link`: every database waiting for it continues by itself"

// ErrNoCores is a create refused because the account's compute budget is used up: wait and try
// again, it isn't a failure.
var ErrNoCores = errors.New("no Postgres cores left in the account's budget")

// Cluster is a cluster with a read_write endpoint on its default branch.
type Cluster struct {
	ID       string
	Name     string
	BranchID string  // the default branch
	Address  string  // host:port of its endpoint
	User     string  // the role to log in as
	Cores    float64 // what its endpoint holds
}

// Branch is a copy-on-write branch of a cluster with its own endpoint.
type Branch struct {
	ID        string
	Name      string
	Address   string
	User      string
	Cores     float64
	CreatedAt time.Time
}

// Budget is the account's compute budget, across everything it runs (not only the factory).
type Budget struct {
	Tier   string
	Used   float64
	Max    float64
	Capped bool // false: no limit, Max means nothing
}

// Fits says whether cores more would fit.
func (b Budget) Fits(cores float64) bool { return !b.Capped || b.Used+cores <= b.Max+1e-9 }

// Provider creates and removes clusters and branches. space is where a fleet's clusters live (for
// Postgres in Meko Cloud, the fleet's datapack).
type Provider interface {
	// Kind names the provider in a migration's stored target.
	Kind() string
	// Check says why the provider can't be used right now, in words for the user; nil when it can.
	// need is the cores one fleet takes: its cluster's endpoint and one test endpoint.
	Check(ctx context.Context, need float64) error
	Budget(ctx context.Context) (Budget, error)
	// FindCluster returns the cluster called name, or nil.
	FindCluster(ctx context.Context, space, name string) (*Cluster, error)
	// CreateCluster makes a cluster with a read_write endpoint of cores vCPU whose login password is
	// password. A cluster of that name that exists is returned as it is.
	CreateCluster(ctx context.Context, space, name, password string, cores float64) (*Cluster, error)
	DeleteCluster(ctx context.Context, space, clusterID string) error
	// CreateBranch forks the cluster's default branch and starts an endpoint of cores vCPU on the
	// fork. The branch's login is the cluster's.
	CreateBranch(ctx context.Context, space, clusterID, name string, cores float64) (*Branch, error)
	// ListBranches returns the cluster's branches other than the default one (Address not set).
	ListBranches(ctx context.Context, space, clusterID string) ([]Branch, error)
	DeleteBranch(ctx context.Context, space, clusterID, branchID string) error
}

// DSN connects as user to database db at an endpoint address, over TLS. The endpoints' certificates
// come from the provider's private CA, so the connection is encrypted but the certificate isn't
// checked. The three empty ssl settings keep it that way on a computer that has Postgres client
// files in ~/.postgresql: with a root.crt there, a driver checks the certificate against it under
// sslmode=require (and fails: it isn't that CA's), and with a postgresql.crt it would offer the
// user's own client certificate to the endpoint.
func DSN(addr, user, password, db string) string {
	return (&url.URL{Scheme: "postgres", User: url.UserPassword(user, password), Host: addr,
		Path: "/" + db, RawQuery: "sslmode=require&sslrootcert=&sslcert=&sslkey="}).String()
}

// WaitReady waits until Postgres at dsn accepts a connection. A new endpoint's hostname reaches DNS
// some seconds after the endpoint is made, one name server at a time, and a lookup before that is
// remembered as "no such host" by the resolvers on the way for up to 15 minutes (the zone's
// negative-answer lifetime). So it first asks every one of the zone's own name servers, which no
// resolver caches, until they all have the name, and only then connects. within is how long
// Postgres gets once the name is there; a resolver that still remembers the name as missing is
// waited out.
func WaitReady(ctx context.Context, dsn string, within time.Duration) error {
	if u, err := url.Parse(dsn); err == nil {
		if err := waitDNS(ctx, u.Hostname(), time.Now().Add(within)); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(within)
	for {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		c, err := pgx.Connect(cctx, dsn)
		cancel()
		if err == nil {
			c.Close(ctx)
			return nil
		}
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			// The name exists (its name servers said so): a resolver is still answering from memory.
			if time.Now().After(deadline.Add(negativeDNS)) {
				return fmt.Errorf("this computer's DNS resolver still doesn't know the endpoint's name: %w", err)
			}
		} else if time.Now().After(deadline) {
			return fmt.Errorf("postgres never answered (if this computer's public address changed, the endpoint no longer admits it: set DB_MIGRATE_ALLOWED_CIDRS and make the cluster again): %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// negativeDNS is how long a resolver may remember that an endpoint's name didn't exist.
const negativeDNS = 15 * time.Minute

// waitDNS waits until every one of host's own name servers answers for it. It returns at once for an
// IP address, and when the name servers can't be found or asked (then the connect loop is all there is).
func waitDNS(ctx context.Context, host string, deadline time.Time) error {
	if host == "" || net.ParseIP(host) != nil {
		return nil
	}
	servers := nameServers(ctx, host)
	if len(servers) == 0 {
		return nil
	}
	for {
		asked, have := false, 0
		for _, ns := range servers {
			r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ns, "53"))
			}}
			qctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			addrs, err := r.LookupHost(qctx, host)
			cancel()
			var de *net.DNSError
			if err == nil && len(addrs) > 0 {
				have++
			} else if errors.As(err, &de) && de.IsNotFound {
				asked = true
			}
		}
		if have > 0 && !asked {
			return nil // every name server that answered has it
		}
		if have == 0 && !asked {
			return nil // the name servers can't be reached from here: don't wait on them
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the endpoint's name %s never appeared in DNS", host)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// nameServers returns the addresses of the name servers of the closest zone above host.
func nameServers(ctx context.Context, host string) []string {
	for zone := host; strings.Count(zone, ".") >= 2; {
		_, zone, _ = strings.Cut(zone, ".")
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		nss, err := net.DefaultResolver.LookupNS(qctx, zone)
		cancel()
		if err != nil || len(nss) == 0 {
			continue
		}
		var out []string
		for _, ns := range nss {
			qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			addrs, err := net.DefaultResolver.LookupHost(qctx, ns.Host)
			cancel()
			if err == nil && len(addrs) > 0 {
				out = append(out, addrs[0])
			}
		}
		return out
	}
	return nil
}
