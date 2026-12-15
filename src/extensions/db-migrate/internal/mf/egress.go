package mf

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// egressURL answers a GET with the caller's public IP address as text.
const egressURL = "https://checkip.amazonaws.com"

// AllowedCIDRs is the source addresses the target's endpoints admit: DB_MIGRATE_ALLOWED_CIDRS when set
// (comma-separated CIDRs, for a host behind a NAT pool or a proxy), else this computer's public
// address as one host, asked of a public service once per run. An endpoint's list can't be changed
// later, so a computer whose public address changes loses reach to the clusters it made.
func (e *Env) AllowedCIDRs(ctx context.Context) ([]string, error) {
	if v := strings.TrimSpace(os.Getenv("DB_MIGRATE_ALLOWED_CIDRS")); v != "" {
		return ParseCIDRs(v)
	}
	e.mu.Lock()
	cached := e.egress
	e.mu.Unlock()
	if cached != "" {
		return []string{cached}, nil
	}
	u := egressURL
	if v := os.Getenv("DB_MIGRATE_EGRESS_IP_URL"); v != "" {
		u = v
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	fail := func(why any) ([]string, error) {
		return nil, fmt.Errorf("can't find this computer's public address (%v), which the target's endpoints must admit: set DB_MIGRATE_ALLOWED_CIDRS, e.g. 203.0.113.4/32", why)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	ip := net.ParseIP(strings.TrimSpace(string(b)))
	if resp.StatusCode != http.StatusOK || ip == nil {
		return fail(fmt.Sprintf("%s answered %d", u, resp.StatusCode))
	}
	cidr := ip.String() + "/32"
	if ip.To4() == nil {
		cidr = ip.String() + "/128"
	}
	e.mu.Lock()
	e.egress = cidr
	e.mu.Unlock()
	return []string{cidr}, nil
}

// ParseCIDRs reads a comma-separated list of CIDRs, refusing what Meko Cloud refuses: an entry
// without a prefix, or one broader than /24 (IPv4) or /48 (IPv6).
func ParseCIDRs(list string) ([]string, error) {
	var out []string
	for _, s := range strings.Split(list, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("DB_MIGRATE_ALLOWED_CIDRS: %q is not a CIDR such as 203.0.113.4/32", s)
		}
		ones, _ := n.Mask.Size()
		if (ip.To4() != nil && ones < 24) || (ip.To4() == nil && ones < 48) {
			return nil, fmt.Errorf("DB_MIGRATE_ALLOWED_CIDRS: %s is too broad (at most /24 for IPv4, /48 for IPv6)", s)
		}
		out = append(out, n.String())
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("DB_MIGRATE_ALLOWED_CIDRS is set but holds no CIDR")
	}
	return out, nil
}
