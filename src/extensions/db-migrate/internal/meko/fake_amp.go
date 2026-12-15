package meko

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// fakeAMP is the fake's stand-in for Postgres in Meko Cloud: clusters, branches and endpoints kept in
// memory, under a core cap. Nothing listens at the addresses it hands out.
type fakeAMP struct {
	Unlinked bool                    `json:"unlinked,omitempty"`
	NoAMP    bool                    `json:"no_amp,omitempty"`
	MaxCores float64                 `json:"max_cores,omitempty"` // 0: uncapped
	Clusters map[string]*fakeCluster `json:"clusters,omitempty"`
	Calls    []FakeCall              `json:"-"`
}

type fakeCluster struct {
	ID       string                 `json:"id"`
	Name     string                 `json:"name"`
	Pack     string                 `json:"pack"`
	Password string                 `json:"password"`
	Branches map[string]*fakeBranch `json:"branches"`
}

type fakeBranch struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Default  bool      `json:"default"`
	Endpoint string    `json:"endpoint,omitempty"` // "" for none
	Cores    float64   `json:"cores,omitempty"`    // what the endpoint holds; 0.5 when not recorded
	CIDRs    []string  `json:"cidrs,omitempty"`
	Created  time.Time `json:"created"`
}

// FakeCall is one tool call the fake saw.
type FakeCall struct {
	Tool string
	Args map[string]any
}

// SetCloud sets what the fake's Meko Cloud looks like: linked or not, offering Postgres or not, and the
// account's core cap (0 for none).
func (f *Fake) SetCloud(linked, amp bool, maxCores float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.AMP.Unlinked, f.st.AMP.NoAMP, f.st.AMP.MaxCores = !linked, !amp, maxCores
}

// Calls returns the tool calls made through Call, oldest first.
func (f *Fake) Calls() []FakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakeCall(nil), f.st.AMP.Calls...)
}

// AddEndpoint makes the fake hold cores for something outside the factory (another client of the
// account), as a cluster named name with one endpoint.
func (f *Fake) AddEndpoint(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newCluster("other", name, "x", nil, fakeEndpointCores)
}

// CloudLinked says whether the fake is linked. A server run on the fake (DB_MIGRATE_FAKE_MEKO) can be
// linked and unlinked while it runs, as a person links a Meko: a file beside the fake's state,
// <state>.link, holding "on" or "off", decides when it is there.
func (f *Fake) CloudLinked(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, err := os.ReadFile(f.path + ".link"); err == nil {
		switch strings.TrimSpace(string(b)) {
		case "on":
			f.st.AMP.Unlinked = false
		case "off":
			f.st.AMP.Unlinked = true
		}
	}
	return !f.st.AMP.Unlinked, nil
}

// fakeEndpoint is the address of a branch's endpoint. Nothing listens at the fake's own; with
// DB_MIGRATE_FAKE_PG=host:port every endpoint is that one real Postgres, so a server run on the fake can
// take a database through every stage on this computer (its branches are then not copies: the
// factory only makes scratch databases on them).
func fakeEndpoint(branchID string) string {
	if a := os.Getenv("DB_MIGRATE_FAKE_PG"); a != "" {
		return a
	}
	return "ep-" + branchID[:8] + ".fake.invalid:5432"
}

// fakeEndpointCores is the size of an endpoint made with no cpu, as on Meko Cloud.
const fakeEndpointCores = 0.5

func (b *fakeBranch) cores() float64 {
	switch {
	case b.Endpoint == "":
		return 0
	case b.Cores > 0:
		return b.Cores
	}
	return fakeEndpointCores
}

func (f *Fake) usedCores() float64 {
	var n float64
	for _, c := range f.st.AMP.Clusters {
		for _, b := range c.Branches {
			n += b.cores()
		}
	}
	return n
}

// fits says whether an endpoint of add cores fits under the cap.
func (f *Fake) fits(add float64) bool {
	a := &f.st.AMP
	return a.MaxCores == 0 || f.usedCores()+add <= a.MaxCores+1e-9
}

// cpuArg reads a tool call's cpu ("250m", "2"); the default size when there is none.
func cpuArg(args map[string]any) (float64, error) {
	q := str(args, "cpu")
	if q == "" {
		return fakeEndpointCores, nil
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(q, "m"), 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("400 invalid cpu %q", q)
	}
	if strings.HasSuffix(q, "m") {
		n /= 1000
	}
	return n, nil
}

func (f *Fake) newCluster(pack, name, password string, cidrs []string, cores float64) *fakeCluster {
	a := &f.st.AMP
	if a.Clusters == nil {
		a.Clusters = map[string]*fakeCluster{}
	}
	c := &fakeCluster{ID: f.id("cluster"), Name: name, Pack: pack, Password: password, Branches: map[string]*fakeBranch{}}
	b := &fakeBranch{ID: f.id("branch"), Name: "main", Default: true, Created: time.Now(), CIDRs: cidrs}
	b.Endpoint, b.Cores = fakeEndpoint(b.ID), cores
	c.Branches[b.ID] = b
	a.Clusters[c.ID] = c
	return c
}

func str(args map[string]any, k string) string { s, _ := args[k].(string); return s }

func strs(v any) []string {
	var out []string
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func clusterJSON(c *fakeCluster) map[string]any {
	var def string
	for _, b := range c.Branches {
		if b.Default {
			def = b.ID
		}
	}
	return map[string]any{"id": c.ID, "name": c.Name, "storage_pool_id": c.Pack, "default_branch": map[string]any{"branch_id": def, "name": "main", "is_default": true}}
}

func computeJSON(c *fakeCluster, b *fakeBranch) map[string]any {
	return map[string]any{"id": "c-" + b.ID, "cluster_id": c.ID, "branch_id": b.ID, "role": "read_write", "address": b.Endpoint,
		"login_user": "admin", "resources": map[string]any{"cpu": fmt.Sprintf("%dm", int(b.cores()*1000+0.5)), "memory": fmt.Sprintf("%gGi", b.cores()*8)}}
}

// Call implements the amp_* tools Meko Cloud has. Like Meko, it needs a conversation_id; like Meko
// Cloud, a public endpoint needs an allow-list and a create past the core cap is refused.
func (f *Fake) Call(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &f.st.AMP
	a.Calls = append(a.Calls, FakeCall{tool, args})
	// Projects are Meko's own, linked to Meko Cloud or not.
	if strings.HasPrefix(tool, "project_") {
		return f.projectCall(tool, args)
	}
	if a.Unlinked || a.NoAMP {
		return nil, &ToolError{tool, fmt.Sprintf("unknown tool %q", tool)}
	}
	if str(args, "conversation_id") == "" {
		return nil, &ToolError{tool, "conversation_id_required"}
	}
	limit := &ToolError{tool, "HTTP 402 STANDARD_TIER_CORE_LIMIT: the account's vCPU cap is reached"}
	pack := str(args, "datapack_id")
	cl := a.Clusters[str(args, "cluster_id")]
	needCluster := func() error {
		if cl == nil || cl.Pack != pack {
			return &ToolError{tool, "cluster not found"}
		}
		return nil
	}
	public := func() ([]string, error) {
		cidrs := strs(args["allowed_cidrs"])
		if str(args, "connectivity_mode") != "ingress_external" || len(cidrs) == 0 {
			return nil, &ToolError{tool, "the fake only makes public endpoints: connectivity_mode ingress_external with allowed_cidrs"}
		}
		return cidrs, nil
	}
	var out any
	switch tool {
	case "amp_core_budget":
		m := map[string]any{"tier": "standard", "used_cores": f.usedCores(), "at_limit": a.MaxCores > 0 && f.usedCores() >= a.MaxCores-1e-9}
		if a.MaxCores > 0 {
			m["max_cores"] = a.MaxCores
		}
		out = m
	case "amp_cluster_list":
		list := []any{}
		for _, c := range a.Clusters {
			if c.Pack == pack {
				list = append(list, clusterJSON(c))
			}
		}
		out = list
	case "amp_cluster_create":
		if pack == "" {
			return nil, &ToolError{tool, "datapack_id is required"}
		}
		if f.st.Local[pack] {
			return nil, &ToolError{tool, "404 datapack not found: Meko Cloud doesn't hold it (it was made on this computer before the link)"}
		}
		for _, c := range a.Clusters {
			if c.Pack == pack && c.Name == str(args, "name") {
				return nil, &ToolError{tool, "409 conflict: a cluster with that name exists"}
			}
		}
		if w, _ := args["with_writer"].(bool); !w {
			return nil, &ToolError{tool, "the fake only makes clusters with_writer"}
		}
		cidrs, err := public()
		if err != nil {
			return nil, err
		}
		size, err := cpuArg(args)
		if err != nil {
			return nil, &ToolError{tool, err.Error()}
		}
		if !f.fits(size) {
			return nil, limit
		}
		out = clusterJSON(f.newCluster(pack, str(args, "name"), str(args, "password"), cidrs, size))
	case "amp_cluster_delete":
		if err := needCluster(); err != nil {
			return nil, err
		}
		delete(a.Clusters, cl.ID)
		out = map[string]any{"deleted": true, "id": cl.ID}
	case "amp_branch_list":
		if err := needCluster(); err != nil {
			return nil, err
		}
		list := []any{}
		for _, b := range cl.Branches {
			list = append(list, map[string]any{"branch_id": b.ID, "cluster_id": cl.ID, "name": b.Name, "is_default": b.Default, "created_at": b.Created.UTC().Format(time.RFC3339Nano)})
		}
		out = list
	case "amp_branch_create":
		if err := needCluster(); err != nil {
			return nil, err
		}
		b := &fakeBranch{ID: f.id("branch"), Name: str(args, "name"), Created: time.Now()}
		cl.Branches[b.ID] = b
		out = map[string]any{"branch_id": b.ID, "cluster_id": cl.ID, "name": b.Name, "is_default": false, "created_at": b.Created.UTC().Format(time.RFC3339Nano)}
	case "amp_branch_delete":
		if err := needCluster(); err != nil {
			return nil, err
		}
		b := cl.Branches[str(args, "branch_id")]
		if b == nil || b.Default {
			return nil, &ToolError{tool, "branch not found"}
		}
		delete(cl.Branches, b.ID)
		out = map[string]any{"deleted": true, "id": b.ID}
	case "amp_compute_list", "amp_compute_create":
		if err := needCluster(); err != nil {
			return nil, err
		}
		b := cl.Branches[str(args, "branch_id")]
		if b == nil {
			return nil, &ToolError{tool, "branch not found"}
		}
		if tool == "amp_compute_list" {
			list := []any{}
			if b.Endpoint != "" {
				list = append(list, computeJSON(cl, b))
			}
			out = list
			break
		}
		cidrs, err := public()
		if err != nil {
			return nil, err
		}
		if b.Endpoint != "" {
			return nil, &ToolError{tool, "the branch already has a read_write endpoint"}
		}
		size, err := cpuArg(args)
		if err != nil {
			return nil, &ToolError{tool, err.Error()}
		}
		if !f.fits(size) {
			return nil, limit
		}
		b.Endpoint, b.CIDRs, b.Cores = fakeEndpoint(b.ID), cidrs, size
		out = computeJSON(cl, b)
	default:
		return nil, &ToolError{tool, fmt.Sprintf("unknown tool %q", tool)}
	}
	raw, err := json.Marshal(out)
	return raw, err
}
