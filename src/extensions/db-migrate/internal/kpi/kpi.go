// Package kpi computes the DB Migrate pilot KPIs per run label
// from the local queue database.
package kpi

import (
	"context"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
)

type Row struct {
	Run             string         `json:"run"`
	Migrations      int            `json:"migrations"`
	ClassMix        map[string]int `json:"class_mix"`
	AvgHitRate      float64        `json:"avg_rule_hit_rate"`
	Prompts         int            `json:"human_prompts"`
	PromptsPerMig   float64        `json:"prompts_per_migration"`
	LLMTokens       int            `json:"llm_tokens"`
	LLMCostUSD      float64        `json:"llm_cost_usd"`
	Searches        int            `json:"context_searches"`
	PoorMatchRate   float64        `json:"poor_match_rate"`
	MekoTokensSaved int            `json:"meko_tokens_saved"`
	GapsOpened      int            `json:"context_requests_opened"`
	GapsResolved    int            `json:"context_requests_resolved"`
	// Translated counts the translate runs that wrote a whole schema, Tested the test runs whose
	// schema passed the compile gate, and CompileGateFails the ones whose schema didn't.
	Translated       int `json:"translated"`
	Tested           int `json:"tested"`
	CompileGateFails int `json:"compile_gate_failures"`
}

// ByRun returns one row per run label in start order.
func ByRun(ctx context.Context, env *mf.Env, fleet string) ([]Row, error) {
	rows, err := env.Store.DB.Query(ctx, "select label from runs where kind='run' order by started_at")
	if err != nil {
		return nil, err
	}
	var labels []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			rows.Close()
			return nil, err
		}
		labels = append(labels, l)
	}
	rows.Close()

	out := []Row{}
	for _, l := range labels {
		r := Row{Run: l, ClassMix: map[string]int{}}
		db := env.Store.DB
		// An interrupted assess run has no summary: it isn't counted.
		cr, err := db.Query(ctx, `select coalesce(s.summary->>'class',''), count(*), coalesce(avg(cast(s.summary->>'hit_rate' as real)),0)
			from stage_runs s join migrations m on m.id=s.migration_id
			where s.stage='assess' and s.summary is not null and s.run_label=$1 and ($2='' or m.fleet=$2) group by 1`, l, fleet)
		if err != nil {
			return nil, err
		}
		var hitSum float64
		for cr.Next() {
			var class string
			var n int
			var avg float64
			if err := cr.Scan(&class, &n, &avg); err != nil {
				cr.Close()
				return nil, err
			}
			r.ClassMix[class] = n
			r.Migrations += n
			hitSum += avg * float64(n)
		}
		cr.Close()
		if r.Migrations > 0 {
			r.AvgHitRate = hitSum / float64(r.Migrations)
		}
		_ = db.QueryRow(ctx, `select count(*) from reviews v join migrations m on m.id=v.migration_id
			where v.run_label=$1 and ($2='' or m.fleet=$2)`, l, fleet).Scan(&r.Prompts)
		var touched int
		_ = db.QueryRow(ctx, `select count(distinct s.migration_id) from stage_runs s join migrations m on m.id=s.migration_id
			where s.run_label=$1 and ($2='' or m.fleet=$2)`, l, fleet).Scan(&touched)
		if touched > 0 {
			r.PromptsPerMig = float64(r.Prompts) / float64(touched)
		}
		_ = db.QueryRow(ctx, `select coalesce(sum(input_tokens+output_tokens),0), coalesce(sum(cost_usd),0) from llm_usage
			where run_label=$1 and not cached and ($2='' or substr(migration_id,1,length($2)+1) = $2||'/')`, l, fleet).Scan(&r.LLMTokens, &r.LLMCostUSD)
		var poor int
		// Lookups answered by the rule table are not context_searches.
		_ = db.QueryRow(ctx, `select count(*), count(*) filter (where match <> 'good'), coalesce(sum(tokens_saved),0) from search_log
			where run_label=$1 and coalesce(via,'') <> 'table' and ($2='' or fleet=$2 or fleet='')`, l, fleet).Scan(&r.Searches, &poor, &r.MekoTokensSaved)
		var final, finalPoor int
		_ = db.QueryRow(ctx, `select count(*), count(*) filter (where match <> 'good') from search_log
			where run_label=$1 and purpose in ('rule_lookup','run_context','estimators') and ($2='' or fleet=$2 or fleet='')`, l, fleet).Scan(&final, &finalPoor)
		_ = poor
		// A fleet-scope miss followed by a global hit is not poor; the
		// poor-match rate counts the final lookup of each chain plus fleet hits.
		var fleetGood int
		_ = db.QueryRow(ctx, `select count(*) from search_log where run_label=$1 and purpose='rule_lookup_fleet' and match='good'
			and ($2='' or fleet=$2)`, l, fleet).Scan(&fleetGood)
		if final+fleetGood > 0 {
			r.PoorMatchRate = float64(finalPoor) / float64(final+fleetGood)
		}
		_ = db.QueryRow(ctx, "select count(*) from gaps where first_run=$1", l).Scan(&r.GapsOpened)
		_ = db.QueryRow(ctx, "select count(*) from gaps where resolved_run=$1", l).Scan(&r.GapsResolved)
		_ = db.QueryRow(ctx, `select count(*) filter (where s.stage='translate' and s.status='translated'),
			count(*) filter (where s.stage='test' and s.status='tested'), count(*) filter (where s.stage='test' and s.status='failed')
			from stage_runs s join migrations m on m.id=s.migration_id where s.run_label=$1 and ($2='' or m.fleet=$2)`,
			l, fleet).Scan(&r.Translated, &r.Tested, &r.CompileGateFails)
		out = append(out, r)
	}
	return out, nil
}
