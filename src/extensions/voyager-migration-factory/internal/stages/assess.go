package stages

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/llm"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/rules"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/signature"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/source"
)

// SigStatus is one signature's assessment.
type SigStatus struct {
	Sig      string   `json:"sig"`
	Category string   `json:"category"`
	Objects  []string `json:"objects"`
	Known    bool     `json:"known"`
	Rule     string   `json:"rule,omitempty"` // marker of the rule used
	Scope    string   `json:"scope,omitempty"`
	Strategy string   `json:"strategy,omitempty"` // for unknowns
	// Where a known construct's rule came from: the migration that taught it, who approved it (a
	// person, or policy:auto_apply_if_tests_pass) and who promoted it to this scope.
	LearnedIn  string `json:"learned_in,omitempty"`
	ApprovedBy string `json:"approved_by,omitempty"`
	PromotedBy string `json:"promoted_by,omitempty"`
	Source     string `json:"source,omitempty"` // seed, auto, review, promotion
}

// AssessSummary is an earlier assessment of the same migration (a held migration is assessed
// again on release, with what the fleet learned meanwhile).
type AssessSummary struct {
	At      time.Time `json:"at"`
	Run     string    `json:"run,omitempty"`
	Class   string    `json:"class"`
	HitRate float64   `json:"hit_rate"`
	Known   int       `json:"known"`
	Total   int       `json:"total"`
}

// AssessObject is one object of the source schema and the constructs it uses. Kind is table, a
// code object's kind (function, view, proc, trigger), or alias type, synonym, assembly or batch (a
// batch that didn't parse).
type AssessObject struct {
	Name string   `json:"name"`
	Kind string   `json:"kind"`
	Sigs []string `json:"sigs"`
}

type Assessment struct {
	Database    string         `json:"database"`
	Tables      int            `json:"tables"`
	CodeObjects map[string]int `json:"code_objects"`
	// Objects is every table, then every code object in the order translate creates them, then the
	// other objects that use a construct: the rows translate.json and test.json have, so the
	// database page shows an object in the same place in each stage.
	Objects        []AssessObject  `json:"objects"`
	Signatures     []SigStatus     `json:"signatures"`
	Known          int             `json:"known"`
	Total          int             `json:"total"`
	HitRate        float64         `json:"hit_rate"`
	Class          string          `json:"class"`
	Reasons        []string        `json:"reasons"`
	Narrative      string          `json:"narrative,omitempty"`
	ContextSources []string        `json:"context_sources"`
	OrgContextV    int             `json:"org_context_version"`
	FleetContextV  int             `json:"fleet_context_version,omitempty"`
	At             time.Time       `json:"at"`
	Run            string          `json:"run,omitempty"`
	Previous       []AssessSummary `json:"previous,omitempty"` // earlier assessments, oldest first
}

// hardTokens maps a signature to the hard-classification tokens it carries.
func hardTokens(sig string) []string {
	rest := strings.TrimPrefix(sig, signature.Prefix)
	var out []string
	switch {
	case strings.HasPrefix(rest, "clr:"), rest == "function:clr":
		out = append(out, "clr")
	case rest == "unparseable":
		out = append(out, "unparseable")
	}
	for _, tok := range []string{"cursor", "dynamic_sql", "xml_methods", "hierarchyid", "linked_server", "cross_db", "merge", "temp_table", "try_catch"} {
		if strings.Contains(rest, tok) {
			out = append(out, tok)
		}
	}
	return out
}

// Classify applies the run context's classification policy.
func Classify(sigs []SigStatus, c runctx.Classification) (string, float64, []string) {
	known := 0
	any, unknownHard := map[string]bool{}, map[string]bool{}
	for _, s := range sigs {
		if s.Known {
			known++
		}
		for _, t := range hardTokens(s.Sig) {
			any[t] = true
			if !s.Known {
				unknownHard[t] = true
			}
		}
	}
	rate := 1.0
	if len(sigs) > 0 {
		rate = float64(known) / float64(len(sigs))
	}
	var reasons []string
	for _, t := range c.HardIfAny {
		if any[t] {
			reasons = append(reasons, fmt.Sprintf("uses %s, which always needs a human (classification.hard_if_any)", t))
		}
	}
	for _, t := range c.HardIfUnknown {
		if unknownHard[t] {
			reasons = append(reasons, fmt.Sprintf("uses %s with no validated rule yet (classification.hard_if_unknown)", t))
		}
	}
	if len(reasons) > 0 {
		return "hard", rate, reasons
	}
	switch {
	case rate >= c.EasyMinHitRate:
		return "easy", rate, []string{fmt.Sprintf("rule hit rate %.0f%% >= easy threshold %.0f%%", rate*100, c.EasyMinHitRate*100)}
	case rate >= c.MediumMinHitRate:
		return "medium", rate, []string{fmt.Sprintf("rule hit rate %.0f%% is between the medium (%.0f%%) and easy (%.0f%%) thresholds", rate*100, c.MediumMinHitRate*100, c.EasyMinHitRate*100)}
	}
	return "hard", rate, []string{fmt.Sprintf("rule hit rate %.0f%% is below the medium threshold %.0f%%", rate*100, c.MediumMinHitRate*100)}
}

// lookupAll resolves every signature concurrently.
func lookupAll(ctx context.Context, lk *rules.Lookup, sigs []signature.Sig, rc runctx.RunContext, onMiss func(signature.Sig, mf.SearchOut)) ([]SigStatus, map[string]*rules.Found, error) {
	out := make([]SigStatus, len(sigs))
	found := map[string]*rules.Found{}
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, s := range sigs {
		wg.Add(1)
		go func(i int, s signature.Sig) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			f, so, err := lk.Find(ctx, s.Key)
			st := SigStatus{Sig: s.Key, Category: string(s.Category), Objects: s.Objects}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			if f != nil {
				st.Known, st.Rule, st.Scope = true, f.Marker, f.Rule.Scope
				st.ApprovedBy, st.PromotedBy, st.Source = f.Rule.ApprovedBy, f.Rule.PromotedBy, f.Rule.Source
				st.LearnedIn = f.Rule.MigrationID
				if v, ok := f.Rule.Evidence["learned_in"].(string); ok && v != "" {
					st.LearnedIn = v
				} else if v, ok := f.Rule.Evidence["migration"].(string); ok && st.LearnedIn == "" {
					st.LearnedIn = v
				}
				found[s.Key] = f
			} else {
				kind := ""
				if s.Category == signature.Pattern {
					kind = codeKind(s.Key)
				}
				st.Strategy = rc.UnknownTranslation.StrategyFor(string(s.Category), kind).Strategy
				if onMiss != nil {
					onMiss(s, so)
				}
			}
			out[i] = st
		}(i, s)
	}
	wg.Wait()
	return out, found, firstErr
}

// assessObjects lists the schema's objects with the signatures each one uses: tables in schema
// order, code objects in translate's order (codeOrder), then alias types, synonyms, assemblies and
// unparseable batches, which are listed only when a construct names them.
func assessObjects(schema *model.Schema, sigs []signature.Sig) []AssessObject {
	uses := map[string][]string{}
	for _, s := range sigs {
		for _, o := range s.Objects {
			uses[o] = append(uses[o], s.Key)
		}
	}
	out := []AssessObject{}
	seen := map[string]bool{}
	add := func(name, kind string, always bool) {
		if seen[name] || !always && len(uses[name]) == 0 {
			return
		}
		seen[name] = true
		sg := uses[name]
		if sg == nil {
			sg = []string{}
		}
		out = append(out, AssessObject{Name: name, Kind: kind, Sigs: sg})
	}
	for _, t := range schema.Tables {
		add(t.Name.String(), "table", true)
	}
	for _, o := range codeOrder(schema.Code) {
		add(o.Name.String(), string(o.Kind), true)
	}
	for _, a := range schema.AliasTypes {
		add(a.Name.String(), "alias type", false)
	}
	for _, syn := range schema.Synonyms {
		add(syn.Name.String(), "synonym", false)
	}
	for _, a := range schema.Assemblies {
		add(a, "assembly", false)
	}
	for i := range schema.Unparsed {
		add(fmt.Sprintf("batch#%d", i+1), "batch", false)
	}
	return out
}

// codeKind extracts proc/function/trigger/view from a pattern signature.
func codeKind(sig string) string {
	rest := strings.TrimPrefix(sig, signature.Prefix)
	k, _, _ := strings.Cut(rest, ":")
	return k
}

// Assess runs stage 1.
func Assess(ctx context.Context, env *mf.Env, m *Migration) error {
	runID, err := stageRun(ctx, env, m, "assess")
	if err != nil {
		return err
	}
	res, err := env.ResolveContext(ctx, m.Fleet, m.ID, "assess")
	if err != nil {
		return err
	}
	rc := res.RC
	var extracted []string
	if m.Live() {
		// Extraction is a dialect step in the worker: script the source from its catalog into the same
		// schema.sql + stats.json an offline export would give, and put both on the trace.
		db, err := env.SourceDB(m.SourceKind, m.SourceConn, m.SourceDBName)
		if err != nil {
			return err
		}
		err = source.Extract(ctx, db, m.Path)
		db.Close()
		if err != nil {
			return err
		}
		fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
		if err != nil {
			return err
		}
		for _, f := range []string{"schema.sql", "stats.json"} {
			b, err := os.ReadFile(filepath.Join(m.Path, f))
			if err != nil {
				return err
			}
			ct := "application/sql"
			if strings.HasSuffix(f, ".json") {
				ct = "application/json"
			}
			art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-source-"+f, ct, b)
			if err != nil {
				return err
			}
			extracted = append(extracted, f+" "+art)
		}
	}
	schema, err := loadSchema(m.Path)
	if err != nil {
		return err
	}
	if m.SourceDB == "" || m.SourceDB != schema.Database && schema.Database != "" {
		m.SourceDB = schema.Database
		_, _ = env.Store.DB.Exec(ctx, "update migrations set source_db=$2 where id=$1", m.ID, m.SourceDB)
	}
	sigs := signature.Of(schema)
	lk := &rules.Lookup{Env: env, Fleet: m.Fleet, MigrationID: m.ID, Stage: "assess"}
	statuses, _, err := lookupAll(ctx, lk, sigs, rc, func(s signature.Sig, so mf.SearchOut) {
		env.Monitor.Outcome(ctx, so, "unknown construct: "+rc.UnknownTranslation.StrategyFor(string(s.Category), codeKind(s.Key)).Strategy,
			map[string]float64{"unknown_constructs": 1, "objects_affected": float64(len(s.Objects))})
	})
	if err != nil {
		return err
	}
	class, rate, reasons := Classify(statuses, rc.Classification)

	a := Assessment{Database: schema.Database, Tables: len(schema.Tables), CodeObjects: map[string]int{}, Objects: assessObjects(schema, sigs),
		Signatures: statuses, Total: len(statuses), HitRate: rate, Class: class, Reasons: reasons,
		ContextSources: res.Sources, OrgContextV: res.OrgVersion, FleetContextV: res.FleetVersion,
		At: time.Now().UTC(), Run: env.RunLabel}
	var prevRaw string
	if env.Store.DB.QueryRow(ctx, "select coalesce(assessment,'') from migrations where id=$1", m.ID).Scan(&prevRaw) == nil && prevRaw != "" {
		var prev Assessment
		if json.Unmarshal([]byte(prevRaw), &prev) == nil && prev.Class != "" {
			a.Previous = append(prev.Previous, AssessSummary{At: prev.At, Run: prev.Run, Class: prev.Class, HitRate: prev.HitRate, Known: prev.Known, Total: prev.Total})
		}
	}
	for _, o := range schema.Code {
		a.CodeObjects[string(o.Kind)]++
	}
	var misses []string
	for _, s := range statuses {
		if s.Known {
			a.Known++
		} else {
			misses = append(misses, s.Sig)
		}
	}
	if rc.LLM.Narratives {
		prompt := fmt.Sprintf("Database %s: %d tables, code objects %v. %d of %d distinct constructs have validated translation rules (hit rate %.0f%%). Classified %s because: %s. Unknown constructs: %s.\nWrite 2-3 plain sentences for the migration lead explaining the classification and what will need attention. No preamble.",
			m.Name, a.Tables, a.CodeObjects, a.Known, a.Total, rate*100, class, strings.Join(reasons, "; "), strings.Join(misses, ", "))
		// A narrative task never holds the stage: unanswered, the assessment goes without prose.
		if resp, err := complete(ctx, env, m, "assess", llm.Request{Kind: llm.KindNarrative, Purpose: "assessment narrative", Model: rc.Models.Classify,
			System: "You are the Voyager Migration Factory's assessment agent for SQL Server to PostgreSQL migrations. Be concise and factual.", Prompt: prompt}); err == nil {
			a.Narrative = strings.TrimSpace(resp.Text)
		}
	}
	md := assessmentMarkdown(m, a)
	_ = os.WriteFile(filepath.Join(outDir(env, m), "assessment.md"), []byte(md), 0o644)
	fp, err := env.Pack(ctx, env.FleetPack(m.Fleet))
	if err != nil {
		return err
	}
	art, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-assessment.json", "application/json", mustJSON(a))
	if err != nil {
		return err
	}
	if _, err := env.PutFile(ctx, fp, m.Conv, m.Name+"-assessment.md", "text/markdown", []byte(md)); err != nil {
		return err
	}
	pods := rc.Concurrency.Pods(class)
	if _, err := env.Store.DB.Exec(ctx, `update migrations set class=$2, hit_rate=$3, assessment=$4, pods=$5, status=$6, updated_at=now() where id=$1`,
		m.ID, class, rate, string(mustJSON(a)), pods, Assessed); err != nil {
		return err
	}
	m.Class, m.HitRate, m.Status = class, rate, Assessed
	return finishStage(ctx, env, m, runID, stageTurn{
		Stage:  "assess",
		Input:  assessInput(m),
		Output: fmt.Sprintf("Classified %s. %d/%d constructs known (hit rate %.0f%%). %s%s\n%s", strings.ToUpper(class), a.Known, a.Total, rate*100, strings.Join(reasons, "; "), learnedText(m, a), a.Narrative),
		Reasoning: fmt.Sprintf("Classification policy from org run context v%d%s: easy >= %.2f, medium >= %.2f, hard_if_any=%v, hard_if_unknown=%v.",
			res.OrgVersion, fleetNote(res), rc.Classification.EasyMinHitRate, rc.Classification.MediumMinHitRate, rc.Classification.HardIfAny, rc.Classification.HardIfUnknown),
		Plan: []string{"Parse the exported schema into objects and signatures", "Look up every signature in the fleet datapack, then translations/sqlserver",
			"Classify by rule hit rate and hard features", "Store the assessment artifact"},
		Meta: map[string]any{"artifacts": map[string]string{"assessment": art}, "class": class, "hit_rate": rate, "unknown": misses,
			"context_sources": res.Sources, "extracted": extracted, "previous": a.Previous, "fleet_learned": fleetLearned(m, a)},
		Artifact: art, Status: "ok",
	})
}

// fleetLearned lists the constructs this assessment found rules for that other migrations of the
// fleet taught: "signature (learned in X, approved by Y, promoted by Z)".
func fleetLearned(m *Migration, a Assessment) []string {
	var out []string
	for _, s := range a.Signatures {
		if !s.Known || s.Scope != "fleet" || s.LearnedIn == "" || s.LearnedIn == m.ID {
			continue
		}
		d := strings.TrimPrefix(s.Sig, signature.Prefix) + " (learned in " + s.LearnedIn
		if s.ApprovedBy != "" {
			d += ", approved by " + s.ApprovedBy
		}
		if s.PromotedBy != "" {
			d += ", promoted to the fleet by " + s.PromotedBy
		}
		out = append(out, d+")")
	}
	return out
}

// learnedText says, for a migration assessed again, what changed and which fleet rules did it.
func learnedText(m *Migration, a Assessment) string {
	learned := fleetLearned(m, a)
	var b strings.Builder
	if n := len(a.Previous); n > 0 {
		p := a.Previous[n-1]
		fmt.Fprintf(&b, "\nAssessed again: was %s (%d/%d known, %.0f%%%s), now %s (%d/%d, %.0f%%).", strings.ToUpper(p.Class), p.Known, p.Total, p.HitRate*100,
			map[bool]string{true: ", run " + p.Run, false: ""}[p.Run != ""], strings.ToUpper(a.Class), a.Known, a.Total, a.HitRate*100)
	}
	if len(learned) > 0 {
		fmt.Fprintf(&b, "\n%d construct(s) covered by fleet rules other migrations taught: %s.", len(learned), strings.Join(learned, "; "))
	}
	return b.String()
}

func assessInput(m *Migration) string {
	if m.Live() {
		return fmt.Sprintf("Assess live database %s on %s: extract the schema and stats over the read-only login, inventory objects, normalize constructs into signatures, look each up, classify.", m.SourceDBName, mf.DescribeConnection(m.SourceKind, m.SourceConn))
	}
	return fmt.Sprintf("Assess the export in %s/schema.sql: inventory objects, normalize constructs into signatures, look each up in Meko, classify.", filepath.Base(m.Path))
}

func fleetNote(res mf.Resolved) string {
	if res.FleetVersion > 0 {
		return fmt.Sprintf(" + fleet override v%d", res.FleetVersion)
	}
	return ""
}

func assessmentMarkdown(m *Migration, a Assessment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Assessment: %s\n\n**Class: %s** · hit rate %.0f%% (%d/%d constructs known)\n\n", m.ID, a.Class, a.HitRate*100, a.Known, a.Total)
	for _, r := range a.Reasons {
		fmt.Fprintf(&b, "- %s\n", r)
	}
	if a.Narrative != "" {
		fmt.Fprintf(&b, "\n%s\n", a.Narrative)
	}
	fmt.Fprintf(&b, "\nTables: %d · code objects: %s\n\n| Signature | Category | Known | Rule scope / strategy | Objects |\n|---|---|---|---|---|\n", a.Tables, countsText(a.CodeObjects))
	sigs := append([]SigStatus(nil), a.Signatures...)
	sort.SliceStable(sigs, func(i, j int) bool { return !sigs[i].Known && sigs[j].Known })
	for _, s := range sigs {
		known, how := "no", s.Strategy
		if s.Known {
			known, how = "yes", s.Scope
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s |\n", s.Sig, s.Category, known, how, strings.Join(s.Objects, ", "))
	}
	fmt.Fprintf(&b, "\nContext used: %s\n", strings.Join(a.ContextSources, "; "))
	return b.String()
}

// TableOrder returns tables parents-first (FK order), largest first within a level.
func TableOrder(s *model.Schema, stats *model.Stats) []string {
	size := map[string]int64{}
	if stats != nil {
		for _, t := range stats.Tables {
			size[strings.ToLower(t.Table)] = t.DataKB
		}
	}
	level := map[string]int{}
	var depth func(t *model.Table, seen map[string]bool) int
	depth = func(t *model.Table, seen map[string]bool) int {
		k := t.Name.Key()
		if l, ok := level[k]; ok {
			return l
		}
		if seen[k] {
			return 0
		}
		seen[k] = true
		d := 0
		for _, c := range t.Constraints {
			if c.Kind == model.ForeignKey && c.RefTable.Key() != k {
				if p := s.Table(c.RefTable); p != nil {
					d = max(d, depth(p, seen)+1)
				}
			}
		}
		level[k] = d
		return d
	}
	var names []string
	for _, t := range s.Tables {
		depth(t, map[string]bool{})
		names = append(names, t.Name.String())
	}
	sort.SliceStable(names, func(i, j int) bool {
		li, lj := level[strings.ToLower(names[i])], level[strings.ToLower(names[j])]
		if li != lj {
			return li < lj
		}
		return size[strings.ToLower(names[i])] > size[strings.ToLower(names[j])]
	})
	return names
}

// countsText renders counts by key in a stable order, e.g. "proc 2, view 1".
func countsText[V int | float64](m map[string]V) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %v", k, m[k])
	}
	return strings.Join(parts, ", ")
}
