// Package amp is the factory's target provider (target.Provider) on Postgres in Meko Cloud. It
// holds no Meko Cloud credential: every operation is one of Meko's amp_* tools, called on the Meko this
// extension runs beside, which passes it on to the Meko Cloud it is linked to. A fleet's clusters
// live in the fleet's datapack. Endpoints are public and admit only the addresses in the allow-list
// (the factory's own), which can't be changed once an endpoint exists.
package amp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/target"
)

// Kind is the provider's name in a migration's stored target.
const Kind = "meko-cloud-amp"

// NotLinked is what Check says when Meko isn't linked to Meko Cloud.
const NotLinked = target.NotLinked

// Client is the provider over one Meko.
type Client struct {
	Meko meko.API
	// CIDRs returns the source addresses the endpoints admit (the factory's own).
	CIDRs func(ctx context.Context) ([]string, error)

	mu   sync.Mutex
	conv string
}

var _ target.Provider = (*Client)(nil)

func (c *Client) Kind() string { return Kind }

// call runs one amp_* tool. Every Meko call carries a conversation; the factory keeps one for these.
func (c *Client) call(ctx context.Context, tool, space string, args map[string]any, out any) error {
	c.mu.Lock()
	conv := c.conv
	c.mu.Unlock()
	if conv == "" {
		var err error
		if conv, err = c.Meko.ConversationCreate(ctx, "", "Voyager Migration Factory target operations", "voyager-target", nil); err != nil {
			return err
		}
		c.mu.Lock()
		c.conv = conv
		c.mu.Unlock()
	}
	if args == nil {
		args = map[string]any{}
	}
	args["conversation_id"] = conv
	if space != "" {
		args["datapack_id"] = space
	}
	raw, err := c.Meko.Call(ctx, tool, args)
	if err != nil {
		if noCores(err) {
			return fmt.Errorf("%w (%v)", target.ErrNoCores, err)
		}
		return err
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s: unexpected reply %s", tool, truncate(string(raw), 200))
		}
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// noCores recognizes Meko Cloud's tier-limit refusal (HTTP 402, a *_TIER_CORE_LIMIT code).
func noCores(err error) bool {
	s := strings.ToUpper(err.Error())
	return strings.Contains(s, "CORE_LIMIT") || strings.Contains(s, "TIER_LIMIT") || strings.Contains(s, " 402")
}

// unknownTool recognizes a Meko that has no such tool: one that isn't linked, or a Meko Cloud
// that doesn't offer Postgres.
func unknownTool(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unknown tool") || strings.Contains(s, "tool not found") || strings.Contains(s, "not found: amp_") ||
		strings.Contains(s, "no such tool")
}

// Check says why migrations can't go to Meko Cloud's Postgres right now: Meko isn't linked, the
// linked Meko Cloud doesn't offer Postgres databases, or the account's budget can't hold one
// fleet (need cores: its cluster's endpoint plus a test branch's).
func (c *Client) Check(ctx context.Context, need float64) error {
	linked, err := c.Meko.CloudLinked(ctx)
	if err != nil {
		return fmt.Errorf("can't tell whether Meko is linked to Meko Cloud: %w", err)
	}
	if !linked {
		return errors.New(NotLinked)
	}
	b, err := c.Budget(ctx)
	if err != nil {
		if unknownTool(err) {
			return errors.New("the Meko Cloud this Meko is linked to doesn't offer Postgres databases (no amp_core_budget tool), so there is nowhere to migrate to")
		}
		return fmt.Errorf("Meko Cloud's Postgres isn't answering: %w", err)
	}
	if b.Capped && b.Max+1e-9 < need {
		return fmt.Errorf("this Meko Cloud account's Postgres budget is %g cores (%s tier); a fleet needs %g: one endpoint for its cluster and one for testing",
			b.Max, b.Tier, need)
	}
	return nil
}

func (c *Client) Budget(ctx context.Context) (target.Budget, error) {
	var out struct {
		Tier string   `json:"tier"`
		Used float64  `json:"used_cores"`
		Max  *float64 `json:"max_cores"`
	}
	if err := c.call(ctx, "amp_core_budget", "", nil, &out); err != nil {
		return target.Budget{}, err
	}
	b := target.Budget{Tier: out.Tier, Used: out.Used}
	if out.Max != nil {
		b.Max, b.Capped = *out.Max, true
	}
	return b, nil
}

type cluster struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DefaultBranch struct {
		BranchID string `json:"branch_id"`
	} `json:"default_branch"`
}

type compute struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Address   string `json:"address"`
	LoginUser string `json:"login_user"`
	Resources struct {
		CPU string `json:"cpu"`
	} `json:"resources"`
}

// cores reads a Kubernetes CPU quantity ("250m", "2"); asked is what the factory asked for, used
// when Meko Cloud's reply doesn't say.
func cores(q string, asked float64) float64 {
	if strings.HasSuffix(q, "m") {
		if n, err := strconv.ParseFloat(strings.TrimSuffix(q, "m"), 64); err == nil {
			return n / 1000
		}
	}
	if n, err := strconv.ParseFloat(q, 64); err == nil && n > 0 {
		return n
	}
	return asked
}

// writer returns a branch's read_write endpoint, nil if it has none.
func (c *Client) writer(ctx context.Context, space, clusterID, branchID string) (*compute, error) {
	var list []compute
	if err := c.call(ctx, "amp_compute_list", space, map[string]any{"cluster_id": clusterID, "branch_id": branchID}, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Role == "read_write" && list[i].Address != "" {
			return &list[i], nil
		}
	}
	return nil, nil
}

func (c *Client) FindCluster(ctx context.Context, space, name string) (*target.Cluster, error) {
	var list []cluster
	if err := c.call(ctx, "amp_cluster_list", space, nil, &list); err != nil {
		return nil, err
	}
	for _, cl := range list {
		if cl.Name != name {
			continue
		}
		out := &target.Cluster{ID: cl.ID, Name: cl.Name, BranchID: cl.DefaultBranch.BranchID}
		w, err := c.writer(ctx, space, cl.ID, out.BranchID)
		if err != nil {
			return nil, err
		}
		if w != nil {
			out.Address, out.User, out.Cores = w.Address, w.LoginUser, cores(w.Resources.CPU, target.DefaultCores)
		}
		return out, nil
	}
	return nil, nil
}

func (c *Client) connectivity(ctx context.Context, args map[string]any) error {
	cidrs, err := c.CIDRs(ctx)
	if err != nil {
		return err
	}
	args["connectivity_mode"], args["allowed_cidrs"] = "ingress_external", cidrs
	return nil
}

// CreateCluster makes the cluster with its writer endpoint, of size vCPU, in one call. A call that fails after
// Meko Cloud started the work (a timeout) may still have made the cluster, so it looks for it by
// name before giving up; a cluster found without an endpoint (the writer didn't fit the budget, or
// was removed) gets one.
func (c *Client) CreateCluster(ctx context.Context, space, name, password string, size float64) (*target.Cluster, error) {
	cl, err := c.FindCluster(ctx, space, name)
	if err != nil {
		return nil, err
	}
	if cl == nil {
		args := map[string]any{"name": name, "with_writer": true, "password": password, "cpu": target.CPU(size)}
		if err := c.connectivity(ctx, args); err != nil {
			return nil, err
		}
		cerr := c.call(ctx, "amp_cluster_create", space, args, nil)
		if errors.Is(cerr, target.ErrNoCores) {
			return nil, cerr
		}
		// Found or not, the listing is the truth; after a failed call give it time to appear.
		for i := 0; ; i++ {
			if cl, err = c.FindCluster(ctx, space, name); err != nil {
				return nil, err
			}
			if (cl != nil && cl.Address != "") || cerr == nil || i >= 36 {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
			}
		}
		if cl == nil {
			if cerr == nil {
				cerr = errors.New("it isn't in the datapack's cluster list")
			}
			return nil, fmt.Errorf("create cluster %s: %w", name, cerr)
		}
	}
	if cl.Address == "" {
		args := map[string]any{"cluster_id": cl.ID, "branch_id": cl.BranchID, "password": password, "cpu": target.CPU(size)}
		if err := c.connectivity(ctx, args); err != nil {
			return nil, err
		}
		var ep compute
		if err := c.call(ctx, "amp_compute_create", space, args, &ep); err != nil {
			return nil, fmt.Errorf("cluster %s: start its endpoint: %w", name, err)
		}
		cl.Address, cl.User, cl.Cores = ep.Address, ep.LoginUser, cores(ep.Resources.CPU, size)
	}
	if cl.Address == "" {
		return nil, fmt.Errorf("cluster %s has no endpoint address", name)
	}
	return cl, nil
}

func (c *Client) DeleteCluster(ctx context.Context, space, clusterID string) error {
	return c.call(ctx, "amp_cluster_delete", space, map[string]any{"cluster_id": clusterID}, nil)
}

type branch struct {
	ID        string    `json:"branch_id"`
	Name      string    `json:"name"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

func (c *Client) ListBranches(ctx context.Context, space, clusterID string) ([]target.Branch, error) {
	var list []branch
	if err := c.call(ctx, "amp_branch_list", space, map[string]any{"cluster_id": clusterID}, &list); err != nil {
		return nil, err
	}
	var out []target.Branch
	for _, b := range list {
		if !b.IsDefault {
			out = append(out, target.Branch{ID: b.ID, Name: b.Name, CreatedAt: b.CreatedAt})
		}
	}
	return out, nil
}

// CreateBranch forks the default branch and gives the fork an endpoint of size vCPU. The endpoint reuses the
// cluster's password. If the endpoint can't be made, the branch is removed again.
func (c *Client) CreateBranch(ctx context.Context, space, clusterID, name string, size float64) (*target.Branch, error) {
	var b branch
	if err := c.call(ctx, "amp_branch_create", space, map[string]any{"cluster_id": clusterID, "name": name}, &b); err != nil {
		return nil, err
	}
	if b.ID == "" {
		return nil, fmt.Errorf("branch %s: no id in Meko Cloud's reply", name)
	}
	args := map[string]any{"cluster_id": clusterID, "branch_id": b.ID, "cpu": target.CPU(size)}
	err := c.connectivity(ctx, args)
	var ep compute
	if err == nil {
		err = c.call(ctx, "amp_compute_create", space, args, &ep)
	}
	if err == nil && ep.Address == "" {
		// The call may have timed out on our side with the endpoint made: look.
		var w *compute
		if w, err = c.writer(ctx, space, clusterID, b.ID); err == nil && w != nil {
			ep = *w
		} else if err == nil {
			err = errors.New("no endpoint address")
		}
	}
	if err != nil {
		_ = c.DeleteBranch(context.WithoutCancel(ctx), space, clusterID, b.ID)
		return nil, fmt.Errorf("branch %s: start its endpoint: %w", name, err)
	}
	return &target.Branch{ID: b.ID, Name: name, Address: ep.Address, User: ep.LoginUser, Cores: cores(ep.Resources.CPU, size), CreatedAt: b.CreatedAt}, nil
}

func (c *Client) DeleteBranch(ctx context.Context, space, clusterID, branchID string) error {
	return c.call(ctx, "amp_branch_delete", space, map[string]any{"cluster_id": clusterID, "branch_id": branchID}, nil)
}
