package factory

import (
	"context"
	"sort"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/target"
)

// TargetStatus is where migrations go and what stands between them and it, for the board.
type TargetStatus struct {
	Name string `json:"name"` // Meko Cloud Postgres
	// Linked says Meko is linked to Meko Cloud. Without it databases are still submitted,
	// assessed, planned and translated: they wait at test, and WaitingLink counts the ones that
	// are waiting there now (in the project asked about).
	Linked      bool `json:"linked"`
	WaitingLink int  `json:"waiting_link"`
	// Ready is false while a database can't be tested; Problem says why, and NeedsLink that the
	// reason is the link (the board then offers Meko's settings page).
	Ready     bool    `json:"ready"`
	Problem   string  `json:"problem,omitempty"`
	NeedsLink bool    `json:"needs_link,omitempty"`
	Tier      string  `json:"tier,omitempty"`
	CoresUsed float64 `json:"cores_used"`
	CoresMax  float64 `json:"cores_max,omitempty"`
	Capped    bool    `json:"capped"`
	Waiting   int     `json:"waiting"` // migrations waiting for cores
	// LocalPacks are the project's datapacks still on this computer while Meko is linked to Meko
	// Cloud and can move them there (its Cloud Sync): the board recommends moving them, and
	// nothing waits on it.
	LocalPacks []LocalPack `json:"local_packs,omitempty"`
}

// LocalPack is a datapack of the factory's that Meko keeps on this computer.
type LocalPack struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// TargetStatus asks the target provider (cached for a few seconds, so the board can poll it).
// project narrows the counts and the datapacks to one project ("" for every project's).
func (f *Factory) TargetStatus(ctx context.Context, project string) TargetStatus {
	st := TargetStatus{Name: "Meko Cloud Postgres"}
	rows, err := f.Env.Store.DB.Query(ctx, "select coalesce(waiting_for,'') from migrations where coalesce(waiting_for,'') <> '' and "+mf.InProject("id", "$1"), project)
	if err == nil {
		for rows.Next() {
			var why string
			_ = rows.Scan(&why)
			switch waitsFor(why) {
			case "link":
				st.WaitingLink++
			case "cores":
				st.Waiting++
			}
		}
		rows.Close()
	}
	if why := f.Env.LinkWait(ctx); why != "" {
		st.Problem, st.NeedsLink = why, true
		return st
	}
	st.Linked = true
	st.LocalPacks = f.localPacks(ctx, project)
	// What a fleet needs is the project's policy (the defaults when no one project is asked about).
	need := 2 * target.DefaultCores
	if project != "" {
		if res, err := f.Env.ResolveContext(mf.WithProject(ctx, project), "", "", "status"); err == nil {
			need = mf.SizesOf(res.RC).Need()
		}
	}
	if err := f.Env.CheckTarget(ctx, need); err != nil {
		st.Problem = err.Error()
		return st
	}
	st.Ready = true
	if b, err := f.Env.TargetBudget(ctx); err == nil {
		st.Tier, st.CoresUsed, st.CoresMax, st.Capped = b.Tier, b.Used, b.Max, b.Capped
	}
	return st
}

// localPacks are the factory's datapacks (a project's, or every project's and the shared rules)
// that Meko still keeps on this computer, when this Meko can move them to Meko Cloud.
func (f *Factory) localPacks(ctx context.Context, project string) []LocalPack {
	ids, canSync, err := f.Env.LocalDatapacks(ctx)
	if err != nil || !canSync || len(ids) == 0 {
		return nil
	}
	local := map[string]bool{}
	for _, id := range ids {
		local[id] = true
	}
	rows, err := f.Env.Store.DB.Query(ctx, "select name, id from packs where $1='' or project=$1 or project=''", project)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LocalPack
	for rows.Next() {
		var p LocalPack
		if rows.Scan(&p.Name, &p.ID) == nil && local[p.ID] {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
