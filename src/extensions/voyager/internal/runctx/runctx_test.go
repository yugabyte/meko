package runctx

import (
	"encoding/json"
	"testing"
)

func TestMergeFleetOverride(t *testing.T) {
	base := Default()
	got, err := Merge(base, json.RawMessage(`{"collation_policy":"citext","classification":{"easy_min_hit_rate":0.9}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.CollationPolicy != "citext" || got.Classification.EasyMinHitRate != 0.9 {
		t.Fatalf("override not applied: %+v", got.Classification)
	}
	if got.Classification.MediumMinHitRate != base.Classification.MediumMinHitRate || len(got.Classification.HardIfAny) == 0 {
		t.Fatalf("override clobbered sibling fields: %+v", got.Classification)
	}
	if _, err := Merge(base, json.RawMessage(`[1]`)); err == nil {
		t.Fatal("non-object override must fail")
	}
}

func TestSetPath(t *testing.T) {
	doc := map[string]any{}
	SetPath(doc, []string{"concurrency", "vcpu_budget"}, "4")
	SetPath(doc, []string{"naming"}, "preserve")
	if doc["concurrency"].(map[string]any)["vcpu_budget"] != float64(4) || doc["naming"] != "preserve" {
		t.Fatalf("SetPath: %v", doc)
	}
}

func TestSlotsAndPods(t *testing.T) {
	c := Default().Concurrency
	if c.Slots() != 8 || c.Pods("hard") != 4 || c.Pods("unknown") != 1 {
		t.Fatalf("slots %d hard pods %d", c.Slots(), c.Pods("hard"))
	}
	c.WorkerSlots = 12
	if c.Slots() != 12 {
		t.Fatalf("worker_slots: %d", c.Slots())
	}
	c.Mode, c.VCPUBudget, c.PodVCPU = "vcpu_budget", 8, 2
	if c.Slots() != 4 {
		t.Fatalf("budget/pod_vcpu: %d", c.Slots())
	}
	c.Mode = "max_parallel"
	if c.Slots() != c.MaxParallel || c.Pods("hard") != 1 {
		t.Fatalf("max_parallel mode")
	}
}

func TestStrategyFor(t *testing.T) {
	u := Default().UnknownTranslation
	if u.StrategyFor("type", "").Strategy != "create_ddl" || !u.StrategyFor("type", "").AutoApplyIfTestsPass {
		t.Error("types: create_ddl with auto-apply")
	}
	if s := u.StrategyFor("pattern", "proc"); s.Strategy != "implement_test_prompt" || s.AutoApplyIfTestsPass {
		t.Error("procs: implement_test_prompt without auto-apply")
	}
	if u.StrategyFor("escalate", "").Strategy != "escalate" {
		t.Error("escalations always escalate")
	}
}

// A new project answers agent tasks by itself, without any policy set: the background agent is on,
// ten at once, and tasks for known patterns name the same model as novel ones.
func TestDefaultAgentTasks(t *testing.T) {
	rc := Default()
	h := rc.AgentTasks.Headless
	if !h.Enabled || h.MaxConcurrent != 10 {
		t.Errorf("headless: enabled %v, max_concurrent %d; want true, 10", h.Enabled, h.MaxConcurrent)
	}
	if rc.Models.Translate != "claude-opus-5-5" {
		t.Errorf("models.translate: %s; want claude-opus-5-5", rc.Models.Translate)
	}
}
