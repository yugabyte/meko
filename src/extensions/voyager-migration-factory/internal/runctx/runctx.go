// Package runctx defines the factory's run context (the policy document read from
// voyager-migration-factory/org, optionally overridden per fleet) and its merge rules.
package runctx

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type Strategy struct {
	Strategy             string `json:"strategy"`
	AutoApplyIfTestsPass bool   `json:"auto_apply_if_tests_pass"`
}

type Concurrency struct {
	Mode string `json:"mode"`
	// WorkerSlots is the number of worker slots (mode worker_slots); each class costs
	// per_class_pods of them.
	WorkerSlots     int            `json:"worker_slots"`
	MaxParallel     int            `json:"max_parallel_migrations"`
	VCPUBudget      int            `json:"vcpu_budget"`
	PodVCPU         int            `json:"pod_vcpu"`
	PerClassPods    map[string]int `json:"per_class_pods"`
	ReserveForHard  float64        `json:"reserve_for_hard"`
	AssessmentSlots int            `json:"assessment_slots"`
}

type Ordering struct {
	Strategy           string   `json:"strategy"`
	TieBreak           []string `json:"tie_break"`
	HardStartWhen      string   `json:"hard_start_when"`
	HardMaxWaitMinutes int      `json:"hard_max_wait_minutes"`
}

type Classification struct {
	EasyMinHitRate   float64  `json:"easy_min_hit_rate"`
	MediumMinHitRate float64  `json:"medium_min_hit_rate"`
	HardIfAny        []string `json:"hard_if_any"`
	HardIfUnknown    []string `json:"hard_if_unknown"`
}

type Unknown struct {
	LookupFirst      bool     `json:"lookup_first"`
	DataTypes        Strategy `json:"data_types"`
	Functions        Strategy `json:"functions"`
	Features         Strategy `json:"features"`
	StoredProcedures Strategy `json:"stored_procedures"`
	FunctionsCode    Strategy `json:"functions_code"`
	Triggers         Strategy `json:"triggers"`
	Views            Strategy `json:"views"`
	Unparseable      string   `json:"unparseable_or_wire_protocol"`
	MaxAttempts      int      `json:"max_attempts"`
	// ReviewIfPassRate sends a partial pass at or above this share of tests straight to review
	// (no more model attempts): a person or their agent can usually close the gap faster.
	ReviewIfPassRate float64 `json:"review_if_pass_rate"`
}

// Pipeline says how far the orchestrator takes migrations: "" runs all seven stages; assess, plan,
// translate, test, apply or migrate stop after that stage.
type Pipeline struct {
	StopAfter string `json:"stop_after"`
}

// AgentTasks configures who may answer agent tasks. Any enabled answerer may answer any kind;
// routing is only a preference order shown to answerers.
type AgentTasks struct {
	LeaseSeconds int `json:"lease_seconds"`
	Session      struct {
		Enabled bool `json:"enabled"`
	} `json:"session"`
	Headless struct {
		Enabled bool   `json:"enabled"`
		Command string `json:"command"`
		// ClaimAfterSeconds gives sessions the first chance at a task.
		ClaimAfterSeconds int      `json:"claim_after_seconds"`
		MaxConcurrent     int      `json:"max_concurrent"`
		DailyCap          int      `json:"daily_cap"`
		Kinds             []string `json:"kinds,omitempty"` // empty: every kind
	} `json:"headless"`
	Provider struct {
		Kind          string `json:"kind"`
		Key           string `json:"key"` // an env: reference, never a value
		MaxConcurrent int    `json:"max_concurrent"`
	} `json:"provider"`
	Routing map[string][]string `json:"routing"`
}

// Sandbox is the factory's budget for testing: each fleet under test has one throwaway branch of
// its target cluster, whose endpoint takes BranchCores (0.25 when not set). The branches stay under
// CoreCap cores in all (the factory's share of the account's Postgres cores), and branches older
// than BranchTTLMinutes that a crashed worker left behind are dropped.
type Sandbox struct {
	CoreCap          float64 `json:"core_cap"`
	BranchCores      float64 `json:"branch_cores"`
	BranchTTLMinutes int     `json:"branch_ttl_minutes"`
}

// Cores is the size of a test branch's endpoint.
func (s Sandbox) Cores() float64 {
	if s.BranchCores > 0 {
		return s.BranchCores
	}
	return DefaultEndpointCores
}

// DefaultEndpointCores is the size of an endpoint when policy gives none (target.DefaultCores).
const DefaultEndpointCores = 0.25

// TargetPolicy sizes a fleet's target cluster: its endpoint takes ClusterCores (0.25 when not
// set). It is read when the cluster is made; a cluster that exists keeps its size.
type TargetPolicy struct {
	ClusterCores float64 `json:"cluster_cores"`
}

// Cores is the size of a new cluster's endpoint.
func (t TargetPolicy) Cores() float64 {
	if t.ClusterCores > 0 {
		return t.ClusterCores
	}
	return DefaultEndpointCores
}

type Models struct {
	Classify  string `json:"classify"`
	Translate string `json:"translate"`
	Novel     string `json:"novel"`
}

type LLM struct {
	MaxConcurrentRequests int  `json:"max_concurrent_requests"`
	Narratives            bool `json:"narratives"`
}

// ContextQuality thresholds are per Meko source because their scores are on
// different scales: memory raw similarity, KB rerank, conversation rerank.
type ContextQuality struct {
	GoodMin map[string]float64 `json:"good_min"`
	WeakMax map[string]float64 `json:"weak_max"`
}

type RunContext struct {
	Version            int               `json:"version"`
	Concurrency        Concurrency       `json:"concurrency"`
	Ordering           Ordering          `json:"ordering"`
	Classification     Classification    `json:"classification"`
	UnknownTranslation Unknown           `json:"unknown_translation"`
	Approvals          map[string]string `json:"approvals"`
	DataPolicy         struct {
		NeverStore []string `json:"never_store"`
	} `json:"data_policy"`
	CollationPolicy string         `json:"collation_policy"`
	Naming          string         `json:"naming"`
	Models          Models         `json:"models"`
	LLM             LLM            `json:"llm"`
	ContextQuality  ContextQuality `json:"context_quality"`
	Pipeline        Pipeline       `json:"pipeline"`
	AgentTasks      AgentTasks     `json:"agent_tasks"`
	Sandbox         Sandbox        `json:"sandbox"`
	Target          TargetPolicy   `json:"target"`
}

// Estimators drive the plan stage; calibrated from actuals in a later
// deliverable.
type Estimators struct {
	Version        int                `json:"version"`
	SizeFactor     float64            `json:"pg_size_factor"`
	ThroughputMBs  map[string]float64 `json:"throughput_mb_s"`
	HoursPerMiss   map[string]float64 `json:"hours_per_miss"`
	CDCThresholdGB float64            `json:"cdc_threshold_gb"`
}

// Default is the org run context `voyager init` writes (the solution sketch's document plus
// classification, collation, naming, models, quality, agent tasks and the sandbox budget).
func Default() RunContext {
	rc := RunContext{
		Version: 1,
		Concurrency: Concurrency{
			Mode: "worker_slots", WorkerSlots: 8, MaxParallel: 8, VCPUBudget: 8, PodVCPU: 1,
			PerClassPods:   map[string]int{"easy": 1, "medium": 2, "hard": 4},
			ReserveForHard: 0.25, AssessmentSlots: 3,
		},
		Ordering: Ordering{Strategy: "simple_first", TieBreak: []string{"priority", "est_duration_asc"},
			HardStartWhen: "easy_medium_done_then_release", HardMaxWaitMinutes: 0},
		Classification: Classification{
			EasyMinHitRate: 0.95, MediumMinHitRate: 0.6,
			HardIfAny:     []string{"clr", "linked_server", "cross_db", "unparseable"},
			HardIfUnknown: []string{"cursor", "dynamic_sql", "xml_methods", "hierarchyid"},
		},
		UnknownTranslation: Unknown{
			LookupFirst:      true,
			DataTypes:        Strategy{"create_ddl", true},
			Functions:        Strategy{"create_ddl", true},
			Features:         Strategy{"create_ddl", true},
			StoredProcedures: Strategy{"implement_test_prompt", false},
			FunctionsCode:    Strategy{"implement_test_prompt", false},
			Triggers:         Strategy{"implement_test_prompt", false},
			Views:            Strategy{"implement_test_prompt", false},
			Unparseable:      "escalate",
			MaxAttempts:      3,
			ReviewIfPassRate: 0.8,
		},
		Approvals: map[string]string{"new_translation_rule": "migration_lead",
			"promote_to_global": "dialect_owner", "cutover": "app_owner+migration_lead"},
		DataPolicy: struct {
			NeverStore []string `json:"never_store"`
		}{NeverStore: []string{"row_data", "credentials", "schema_names_in_global"}},
		CollationPolicy: "preserve_case",
		Naming:          "lower",
		Models:          Models{Classify: "claude-haiku-5-5", Translate: "claude-opus-5-5", Novel: "claude-opus-5-5"},
		LLM:             LLM{MaxConcurrentRequests: 4, Narratives: false},
		ContextQuality: ContextQuality{
			GoodMin: map[string]float64{"memory": 0.75, "knowledge_base": 0.8, "conversation": 0.8},
			WeakMax: map[string]float64{"memory": 0.45, "knowledge_base": 0.5, "conversation": 0.5},
		},
	}
	at := &rc.AgentTasks
	at.LeaseSeconds = 900
	at.Session.Enabled = true
	at.Headless.Enabled, at.Headless.Command, at.Headless.ClaimAfterSeconds = true, "claude", 0
	at.Headless.MaxConcurrent, at.Headless.DailyCap = 10, 200
	at.Provider.Kind, at.Provider.Key, at.Provider.MaxConcurrent = "anthropic", "env:ANTHROPIC_API_KEY", 4
	at.Routing = map[string][]string{
		"draft_ddl": {"headless", "provider", "session"}, "draft_impl": {"session", "headless", "provider"},
		"narrative": {"headless", "provider", "template"}, "gap_suggestion": {"headless", "provider", "template"}}
	rc.Sandbox = Sandbox{CoreCap: 1, BranchCores: DefaultEndpointCores, BranchTTLMinutes: 60}
	rc.Target = TargetPolicy{ClusterCores: DefaultEndpointCores}
	return rc
}

func DefaultEstimators() Estimators {
	return Estimators{
		Version:        1,
		SizeFactor:     1.3,
		ThroughputMBs:  map[string]float64{"easy": 40, "medium": 25, "hard": 15},
		HoursPerMiss:   map[string]float64{"type": 0.5, "fn": 0.5, "feature": 1, "pattern": 4, "escalate": 16},
		CDCThresholdGB: 50,
	}
}

// Merge applies a partial override (any subset of fields, as JSON) onto base.
func Merge(base RunContext, override json.RawMessage) (RunContext, error) {
	if len(override) == 0 {
		return base, nil
	}
	b, _ := json.Marshal(base)
	var bm, om map[string]any
	if err := json.Unmarshal(b, &bm); err != nil {
		return base, err
	}
	if err := json.Unmarshal(override, &om); err != nil {
		return base, fmt.Errorf("fleet override is not a JSON object: %w", err)
	}
	merged, _ := json.Marshal(deepMerge(bm, om))
	var out RunContext
	if err := json.Unmarshal(merged, &out); err != nil {
		return base, err
	}
	return out, nil
}

func deepMerge(dst, src map[string]any) map[string]any {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				dst[k] = deepMerge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
	return dst
}

// SetPath sets a dotted path (e.g. classification.easy_min_hit_rate) in a
// JSON object, parsing value as JSON when possible.
func SetPath(doc map[string]any, path []string, value string) {
	var v any
	if json.Unmarshal([]byte(value), &v) != nil {
		v = value
	}
	cur := doc
	for i, p := range path {
		if i == len(path)-1 {
			cur[p] = v
			return
		}
		next, ok := cur[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
}

// Slots is the number of pod slots the budget allows: floor(vcpu_budget /
// pod_vcpu), or max_parallel_migrations in max_parallel mode. Running
// migrations are separately capped by max_parallel_migrations.
func (c Concurrency) Slots() int {
	if c.Mode == "worker_slots" {
		return max(c.WorkerSlots, 1)
	}
	if c.Mode == "max_parallel" {
		return max(c.MaxParallel, 1)
	}
	pod := max(c.PodVCPU, 1)
	return max(c.VCPUBudget/pod, 1)
}

// Pods is the pod cost of a class (default 1).
func (c Concurrency) Pods(class string) int {
	if c.Mode == "max_parallel" {
		return 1
	}
	if p := c.PerClassPods[class]; p > 0 {
		return p
	}
	return 1
}

// StrategyFor returns the unknown-translation strategy for a signature
// category / code kind.
func (u Unknown) StrategyFor(category, codeKind string) Strategy {
	switch category {
	case "type":
		return u.DataTypes
	case "fn":
		return u.Functions
	case "feature":
		return u.Features
	case "escalate":
		return Strategy{Strategy: "escalate"}
	}
	switch codeKind {
	case "proc":
		return u.StoredProcedures
	case "function":
		return u.FunctionsCode
	case "trigger":
		return u.Triggers
	case "view":
		return u.Views
	}
	return u.StoredProcedures
}

// Resolve reads an env: reference (env:NAME → $NAME); any other value is returned as is.
func Resolve(ref string) string {
	if name, ok := strings.CutPrefix(ref, "env:"); ok {
		return os.Getenv(name)
	}
	return ref
}

// Stops says whether the pipeline stops after stage (so the next one doesn't run).
func (p Pipeline) Stops(after string) bool {
	order := map[string]int{"assess": 1, "plan": 2, "translate": 3, "test": 4, "apply": 5, "migrate": 6, "verify": 7}
	s, ok := order[p.StopAfter]
	return ok && order[after] >= s
}
