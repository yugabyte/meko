package stages

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/llm"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/runctx"
)

type Plan struct {
	Class               string             `json:"class"`
	TargetDB            string             `json:"target_db,omitempty"`
	TargetCluster       string             `json:"target_cluster,omitempty"`
	SourceGB            float64            `json:"source_gb"`
	TargetGB            float64            `json:"target_gb"`
	CopyHours           float64            `json:"copy_hours"`
	TranslationHours    float64            `json:"translation_effort_hours"`
	EffortByCategory    map[string]float64 `json:"effort_by_category"`
	Strategy            string             `json:"strategy"`
	StrategyReason      string             `json:"strategy_reason"`
	TableOrder          []string           `json:"table_order"`
	Pods                int                `json:"pods"`
	EstDurationHours    float64            `json:"est_duration_hours"`
	Narrative           string             `json:"narrative,omitempty"`
	EstimatorsVersion   int                `json:"estimators_version"`
	EstimatorsFromBuilt bool               `json:"estimators_builtin,omitempty"`
	// SizeNotEstimated: the source gave no table sizes (schema files with no stats.json), so the
	// sizes and the copy time are 0 and mean "not estimated".
	SizeNotEstimated bool `json:"size_not_estimated,omitempty"`
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// BuildPlan computes the plan numbers from stats, estimators and misses.
// Numbers come from this formula, never from the model.
func BuildPlan(a Assessment, totalDataKB, totalIndexKB int64, est runctx.Estimators, pods int) Plan {
	p := Plan{Class: a.Class, Pods: pods, EffortByCategory: map[string]float64{}}
	p.SourceGB = round2(float64(totalDataKB+totalIndexKB) / 1024 / 1024)
	p.TargetGB = round2(p.SourceGB * est.SizeFactor)
	tp := est.ThroughputMBs[a.Class]
	if tp <= 0 {
		tp = 20
	}
	p.CopyHours = round2(float64(totalDataKB) / 1024 / tp / 3600 / float64(max(pods, 1)))
	for _, s := range a.Signatures {
		if !s.Known {
			p.EffortByCategory[s.Category] += est.HoursPerMiss[s.Category]
		}
		if s.Category == "escalate" {
			p.EffortByCategory["escalate"] += est.HoursPerMiss["escalate"]
		}
	}
	for _, h := range p.EffortByCategory {
		p.TranslationHours += h
	}
	p.TranslationHours = round2(p.TranslationHours)
	if p.SourceGB >= est.CDCThresholdGB {
		p.Strategy, p.StrategyReason = "online_cdc", fmt.Sprintf("source %.1f GB >= cdc_threshold_gb %.0f", p.SourceGB, est.CDCThresholdGB)
	} else {
		p.Strategy, p.StrategyReason = "offline", fmt.Sprintf("source %.1f GB < cdc_threshold_gb %.0f", p.SourceGB, est.CDCThresholdGB)
	}
	p.EstDurationHours = round2(p.CopyHours + p.TranslationHours)
	return p
}

// PlanStage runs stage 2.
func PlanStage(ctx context.Context, env *mf.Env, m *Migration) error {
	runID, err := stageRun(ctx, env, m, "plan")
	if err != nil {
		return err
	}
	res, err := env.ResolveContext(ctx, m.Fleet, m.ID, "plan")
	if err != nil {
		return err
	}
	var raw []byte
	if err := env.Store.DB.QueryRow(ctx, "select assessment from migrations where id=$1", m.ID).Scan(&raw); err != nil {
		return err
	}
	var a Assessment
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	stats, err := loadStats(m.Path)
	if err != nil {
		return err
	}
	schema, err := loadSchema(m.Path)
	if err != nil {
		return err
	}
	var dataKB, idxKB int64
	if stats != nil {
		for _, t := range stats.Tables {
			dataKB += t.DataKB
			idxKB += t.IndexKB
		}
	}
	pods := res.RC.Concurrency.Pods(a.Class)
	p := BuildPlan(a, dataKB, idxKB, res.Est, pods)
	if stats == nil {
		p.SizeNotEstimated = true
		p.StrategyReason = "no stats.json, so the source size is not known: " + p.StrategyReason
	}
	p.TableOrder = TableOrder(schema, stats)
	p.EstimatorsVersion = res.EstVersion
	p.EstimatorsFromBuilt = res.EstVersion == 0
	if res.RC.LLM.Narratives {
		size := fmt.Sprintf("source %.2f GB → target %.2f GB, copy %.2f h with %d pods", p.SourceGB, p.TargetGB, p.CopyHours, pods)
		if p.SizeNotEstimated {
			size = "size and copy time not estimated (no stats.json)"
		}
		prompt := fmt.Sprintf("Plan for %s (class %s): %s, translation effort %.1f h (%v), strategy %s (%s). Unknown constructs: %d. Write 2-3 sentences on the main risks and what to do first. No preamble.",
			m.ID, a.Class, size, p.TranslationHours, countsText(p.EffortByCategory), p.Strategy, p.StrategyReason, a.Total-a.Known)
		if resp, err := complete(ctx, env, m, "plan", llm.Request{Kind: llm.KindNarrative, Purpose: "plan narrative", Model: res.RC.Models.Classify,
			System: "You are the Voyager Migration Factory's planning agent for SQL Server to PostgreSQL migrations. Be concise and factual.", Prompt: prompt}); err == nil {
			p.Narrative = strings.TrimSpace(resp.Text)
		}
	}
	// Plan is numbers only. The target cluster is made by the test stage, the first one that needs it.
	md := planMarkdown(m, p)
	_ = os.WriteFile(filepath.Join(outDir(env, m), "plan.md"), []byte(md), 0o644)
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return err
	}
	art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-plan.json", "application/json", mustJSON(p))
	if err != nil {
		return err
	}
	if _, err := env.Store.DB.Exec(ctx, `update migrations set plan=$2, pods=$3, status=$4, updated_at=now() where id=$1`,
		m.ID, string(mustJSON(p)), pods, Planned); err != nil {
		return err
	}
	m.Status = Planned
	sizeLine := fmt.Sprintf("Target ~%.2f GB; copy ~%.2f h on %d pod(s)", p.TargetGB, p.CopyHours, pods)
	if p.SizeNotEstimated {
		sizeLine = "Size and copy time not estimated: the schema files have no stats.json"
	}
	return finishStage(ctx, env, m, runID, stageTurn{
		Stage: "plan",
		Input: "Plan the migration: estimate target size, duration and translation effort; choose a strategy.",
		Output: fmt.Sprintf("%s; translation effort ~%.1f h; strategy %s.\n%s",
			sizeLine, p.TranslationHours, p.Strategy, p.Narrative),
		Reasoning: fmt.Sprintf("Estimators v%d: size factor %.2f, throughput in MB/s by class: %s; hours per unknown construct: %s. %s.",
			res.EstVersion, res.Est.SizeFactor, countsText(res.Est.ThroughputMBs), countsText(res.Est.HoursPerMiss), p.StrategyReason),
		Plan: []string{"Read stats.json and the assessment", "Apply plan estimators from voyager-migration-factory/org",
			"Order tables parents-first, largest first", "Store the plan artifact"},
		Meta:     map[string]any{"artifacts": map[string]string{"plan": art}, "plan": p},
		Artifact: art, Status: "ok",
	})
}

func planMarkdown(m *Migration, p Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Plan: %s\n\n| | |\n|---|---|\n", m.ID)
	src, tgt, cp := fmt.Sprintf("%.2f GB", p.SourceGB), fmt.Sprintf("%.2f GB", p.TargetGB), fmt.Sprintf("%.2f h", p.CopyHours)
	if p.SizeNotEstimated {
		src, tgt, cp = "not estimated (no stats.json)", "not estimated", "not estimated"
	}
	fmt.Fprintf(&b, "| Class | %s (%d pods) |\n| Source size | %s |\n| Target size | %s |\n| Data copy | %s |\n| Translation effort | %.1f h (%s) |\n| Strategy | %s (%s) |\n",
		p.Class, p.Pods, src, tgt, cp, p.TranslationHours, countsText(p.EffortByCategory), p.Strategy, p.StrategyReason)
	fmt.Fprintf(&b, "\nTable order: %s\n", strings.Join(p.TableOrder, " → "))
	if p.Narrative != "" {
		fmt.Fprintf(&b, "\n%s\n", p.Narrative)
	}
	return b.String()
}
