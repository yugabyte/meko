package mf

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/store"
)

// Match classes for a context_search.
const (
	Good = "good" // exact marker match, or top relevance >= good_min
	Near = "near" // results, but none match the key exactly
	Weak = "weak" // top relevance below weak_max
	Miss = "miss" // nothing from any source
)

// SearchReq describes one instrumented context_search.
type SearchReq struct {
	Pack    Pack
	Purpose string // rule_lookup, run_context, estimators, negative_examples, fleet_override
	Key     string // what is being looked up (e.g. a signature)
	Query   string
	Kind    string                 // marker kind of interest
	Match   func(meko.Marker) bool // exact match on the key
	// RaiseGap: a poor result here should become a context request. Set on
	// the final lookup of a chain (e.g. the global rule lookup), not on
	// intermediate scopes.
	RaiseGap      bool
	SuggestedPack string
	MigrationID   string
	Fleet         string
	Stage         string
	Limit         int
}

// Hit is one marker found in a search result.
type Hit struct {
	Marker   meko.Marker
	Source   string // memory or knowledge_base
	MemoryID string
	Score    float64
}

type SearchOut struct {
	Hits   []Hit // markers of the requested kind
	Exact  []Hit
	Via    string // how the exact match was found: search, table, or "" for none
	Class  string
	LogID  int64
	Raw    *meko.SearchResult
	GapKey string
}

// Monitor wraps context_search: it scores every call, records token savings,
// logs it, and turns poor matches into context requests (gaps).
type Monitor struct {
	env     *Env
	Quality runctx.ContextQuality
	qmu     sync.Mutex // guards Quality
	mu      sync.Mutex
	dirty   map[string]bool
	flushMu sync.Mutex
	// Suggest drafts suggestions for new context requests during Flush.
	Suggest SuggestFunc
}

func gapKey(purpose, key string) string { return purpose + "|" + key }

// Search runs and records one context_search.
func (m *Monitor) Search(ctx context.Context, r SearchReq) (SearchOut, error) {
	if strings.HasSuffix(r.Pack.Name, "/context-gaps") && r.MigrationID != "" {
		return SearchOut{}, fmt.Errorf("voyager does not search context-gaps during a migration")
	}
	if r.Limit == 0 {
		r.Limit = 10
	}
	res, err := m.env.Meko.ContextSearch(ctx, r.Pack.ID, r.Pack.Conv, r.Query, r.Limit)
	if err != nil {
		return SearchOut{}, err
	}
	out := SearchOut{Raw: res}
	var topMem, topRaw, topKB, topKBDist, topConv float64
	for _, h := range res.Results.Memory {
		topMem, topRaw = max(topMem, h.Score), max(topRaw, h.RawSim)
		for _, mk := range meko.ParseMarkers(h.Memory) {
			if mk.Kind == r.Kind {
				out.Hits = append(out.Hits, Hit{mk, "memory", h.ID, h.RawSim})
			}
		}
	}
	for _, h := range res.Results.KnowledgeBase {
		if h.RerankScore > topKB {
			topKB, topKBDist = h.RerankScore, h.Distance
		}
		for _, mk := range meko.ParseMarkers(h.ChunkText) {
			if mk.Kind == r.Kind {
				out.Hits = append(out.Hits, Hit{mk, "knowledge_base", h.Metadata.MemoryID, h.RerankScore})
			}
		}
	}
	for _, h := range res.Results.Conversation.Hits {
		topConv = max(topConv, h.RerankScore)
	}
	for _, h := range out.Hits {
		if r.Match == nil || r.Match(h.Marker) {
			out.Exact = append(out.Exact, h)
		}
	}
	if len(out.Exact) > 0 {
		out.Via = "search"
	}
	nRes := len(res.Results.Memory) + len(res.Results.KnowledgeBase) + len(res.Results.Conversation.Hits)
	q := m.quality()
	switch {
	case len(out.Exact) > 0:
		out.Class = Good
	case nRes == 0:
		out.Class = Miss
	case len(out.Hits) > 0:
		out.Class = Near
	case topRaw < q.WeakMax["memory"] && topKB < q.WeakMax["knowledge_base"] && topConv < q.WeakMax["conversation"]:
		out.Class = Weak
	case topRaw >= q.GoodMin["memory"] || topKB >= q.GoodMin["knowledge_base"] || topConv >= q.GoodMin["conversation"]:
		// Relevant text exists but carries no marker of the requested kind:
		// still not usable as a rule, so it counts as near.
		out.Class = Near
	default:
		out.Class = Weak
	}

	ts := res.TokenSavings
	sent := 0
	for _, s := range []*meko.SourceSavings{ts.Memory, ts.Conversation, ts.KnowledgeBase} {
		if s != nil {
			sent += s.TokensSent
		}
	}
	if r.RaiseGap && out.Class != Good {
		out.GapKey = gapKey(r.Purpose, r.Key)
	}
	err = m.env.Store.DB.QueryRow(ctx, `insert into search_log(run_label, migration_id, fleet, stage, purpose, pack,
		lookup_key, query, match, exact, mem_hits, kb_hits, conv_hits, top_mem_score, top_mem_raw, top_kb_rerank,
		top_kb_distance, top_conv_rerank, tokens_total, tokens_saved, tokens_sent, gap_key, via)
		values($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,nullif($22,''),nullif($23,'')) returning id`,
		m.env.RunLabel, r.MigrationID, r.Fleet, r.Stage, r.Purpose, r.Pack.Name, r.Key, r.Query, out.Class,
		len(out.Exact) > 0, len(res.Results.Memory), len(res.Results.KnowledgeBase), len(res.Results.Conversation.Hits),
		topMem, topRaw, topKB, topKBDist, topConv, ts.TotalTokens, ts.TokensSaved, sent, out.GapKey, out.Via).Scan(&out.LogID)
	if err != nil {
		return out, err
	}

	if out.Class == Good {
		// A good result for a key with an open request resolves it.
		resolvedBy := out.Exact[0].MemoryID
		tag, err := m.env.Store.DB.Exec(ctx, `update gaps set status='resolved', resolved_by=$2, resolved_run=$3
			where key=$1 and status='open'`, gapKey(r.Purpose, r.Key), resolvedBy, m.env.RunLabel)
		if n, _ := rowsAffected(tag, err); n > 0 {
			m.markDirty(gapKey(r.Purpose, r.Key))
		}
		return out, err
	}
	if r.RaiseGap {
		best, bestScore := "", 0.0
		for _, h := range out.Hits {
			if h.Score >= bestScore {
				best, bestScore = h.Marker.String(), h.Score
			}
		}
		// The request belongs to the project whose migration first met it; a rule another project
		// misses too adds to its count.
		project, _ := m.env.ProjectFor(ctx, r.Fleet)
		_, err = m.env.Store.DB.Exec(ctx, `insert into gaps(key, pack, purpose, lookup_key, status, count, migrations, stages,
			best_match, best_score, suggested_pack, first_run, project)
			values($1,$2,$3,$4,'open',1,$5,$6,$7,$8,$9,$10,$11)
			on conflict(key) do update set count = gaps.count + 1, last_seen = now(),
			  status = case when gaps.status = 'dismissed' then 'dismissed' else 'open' end,
			  migrations = (select json_group_array(distinct value) from (select value from json_each(gaps.migrations)
			    union select value from json_each(excluded.migrations))),
			  stages = (select json_group_array(distinct value) from (select value from json_each(gaps.stages)
			    union select value from json_each(excluded.stages))),
			  best_match = coalesce(excluded.best_match, gaps.best_match), best_score = excluded.best_score`,
			out.GapKey, r.Pack.Name, r.Purpose, r.Key, jsonList(r.MigrationID), jsonList(r.Stage),
			nullIfEmpty(best), bestScore, r.SuggestedPack, m.env.RunLabel, project)
		m.markDirty(out.GapKey)
	}
	return out, err
}

// RecordTable logs a lookup answered by the rule table (no context_search),
// so the KPIs and the stage's search log still account for it. A hit
// resolves the open context request for the key, as a good search does.
func (m *Monitor) RecordTable(ctx context.Context, r SearchReq, memoryID string) (SearchOut, error) {
	out := SearchOut{Class: Good, Via: "table"}
	err := m.env.Store.DB.QueryRow(ctx, `insert into search_log(run_label, migration_id, fleet, stage, purpose, pack,
		lookup_key, query, match, exact, mem_hits, kb_hits, conv_hits, via)
		values($1,$2,$3,$4,$5,$6,$7,$8,$9,true,0,0,0,'table') returning id`,
		m.env.RunLabel, r.MigrationID, r.Fleet, r.Stage, r.Purpose, r.Pack.Name, r.Key, r.Query, out.Class).Scan(&out.LogID)
	if err != nil {
		return out, err
	}
	tag, err := m.env.Store.DB.Exec(ctx, `update gaps set status='resolved', resolved_by=$2, resolved_run=$3
		where key=$1 and status='open'`, gapKey(r.Purpose, r.Key), memoryID, m.env.RunLabel)
	if n, _ := rowsAffected(tag, err); n > 0 {
		m.markDirty(gapKey(r.Purpose, r.Key))
	}
	return out, err
}

// Outcome records what the factory did after a search (and the cost of a gap).
func (m *Monitor) Outcome(ctx context.Context, out SearchOut, outcome string, impact map[string]float64) {
	_, _ = m.env.Store.DB.Exec(ctx, "update search_log set outcome=$2 where id=$1", out.LogID, outcome)
	if out.GapKey == "" || len(impact) == 0 {
		return
	}
	// Add impact into the gap's running totals.
	var cur map[string]float64
	var raw string
	if err := m.env.Store.DB.QueryRow(ctx, "select impact from gaps where key=$1", out.GapKey).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &cur)
	}
	if cur == nil {
		cur = map[string]float64{}
	}
	for k, v := range impact {
		cur[k] += v
	}
	b, _ := json.Marshal(cur)
	_, _ = m.env.Store.DB.Exec(ctx, "update gaps set impact=$2 where key=$1", out.GapKey, string(b))
	m.markDirty(out.GapKey)
}

// MarkDirty queues a context request for the next Flush.
func (m *Monitor) MarkDirty(key string) { m.markDirty(key) }

func (m *Monitor) markDirty(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dirty == nil {
		m.dirty = map[string]bool{}
	}
	m.dirty[key] = true
}

func jsonList(v string) string {
	if v == "" {
		return "[]"
	}
	b, _ := json.Marshal([]string{v})
	return string(b)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Gap is a context request.
type Gap struct {
	Key           string             `json:"key"`
	Project       string             `json:"project,omitempty"`
	Purpose       string             `json:"purpose"`
	LookupKey     string             `json:"lookup_key"`
	Pack          string             `json:"searched_pack"`
	Status        string             `json:"status"`
	Count         int                `json:"count"`
	Migrations    []string           `json:"migrations"`
	Stages        []string           `json:"stages"`
	FirstSeen     time.Time          `json:"first_seen"`
	LastSeen      time.Time          `json:"last_seen"`
	BestMatch     string             `json:"best_match,omitempty"`
	BestScore     float64            `json:"best_score"`
	Suggestion    string             `json:"suggestion"`
	SuggestedPack string             `json:"suggested_pack"`
	Impact        map[string]float64 `json:"impact"`
	MemoryID      string             `json:"memory_id,omitempty"`
	ResolvedBy    string             `json:"resolved_by,omitempty"`
	Dismissed     string             `json:"dismissed_reason,omitempty"`
	FirstRun      string             `json:"first_run,omitempty"`
	ResolvedRun   string             `json:"resolved_run,omitempty"`
}

const gapCols = `key, purpose, lookup_key, pack, status, count, migrations, stages, first_seen, last_seen,
	coalesce(best_match,''), coalesce(best_score,0), coalesce(suggestion,''), coalesce(suggested_pack,''), impact,
	coalesce(memory_id,''), coalesce(resolved_by,''), coalesce(dismissed_reason,''), coalesce(first_run,''), coalesce(resolved_run,''), project`

func (m *Monitor) scanGaps(ctx context.Context, where string, args ...any) ([]Gap, error) {
	rows, err := m.env.Store.DB.Query(ctx, "select "+gapCols+" from gaps "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gap{}
	for rows.Next() {
		var g Gap
		var migs, stages, impact []byte
		if err := rows.Scan(&g.Key, &g.Purpose, &g.LookupKey, &g.Pack, &g.Status, &g.Count, &migs, &stages,
			&g.FirstSeen, &g.LastSeen, &g.BestMatch, &g.BestScore, &g.Suggestion, &g.SuggestedPack, &impact,
			&g.MemoryID, &g.ResolvedBy, &g.Dismissed, &g.FirstRun, &g.ResolvedRun, &g.Project); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(migs, &g.Migrations)
		_ = json.Unmarshal(stages, &g.Stages)
		_ = json.Unmarshal(impact, &g.Impact)
		out = append(out, g)
	}
	return out, rows.Err()
}

// Gaps lists context requests matching a SQL where clause.
func (m *Monitor) Gaps(ctx context.Context, where string, args ...any) ([]Gap, error) {
	return m.scanGaps(ctx, where, args...)
}

// SuggestFunc drafts a suggestion for a gap (may call an LLM).
type SuggestFunc func(ctx context.Context, g Gap) string

// Flush writes changed context requests to the context-gaps datapack.
func (m *Monitor) Flush(ctx context.Context, suggest SuggestFunc) error {
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	if suggest == nil {
		suggest = m.Suggest
	}
	m.mu.Lock()
	keys := make([]string, 0, len(m.dirty))
	for k := range m.dirty {
		keys = append(keys, k)
	}
	m.dirty = nil
	m.mu.Unlock()
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	in, args := store.In(nil, keys)
	gaps, err := m.scanGaps(ctx, "where key in "+in, args...)
	if err != nil {
		return err
	}
	for _, g := range gaps {
		// A request no project owns (a lookup made outside any migration) stays in the factory's
		// own database: there is no context-gaps datapack to write it to.
		if g.Project == "" {
			continue
		}
		pack, err := m.env.Pack(ctx, m.env.GapsPack(g.Project))
		if err != nil {
			return err
		}
		if g.Suggestion == "" && suggest != nil {
			g.Suggestion = suggest(ctx, g)
			_, _ = m.env.Store.DB.Exec(ctx, "update gaps set suggestion=$2 where key=$1", g.Key, g.Suggestion)
		}
		mk := meko.Marker{Kind: "gap", Attrs: map[string]string{
			"key": meko.SafeValue(g.Purpose + ":" + g.LookupKey), "status": g.Status,
			"count": fmt.Sprint(g.Count), "pack": meko.SafeValue(g.SuggestedPack)},
			Summary: g.Suggestion}
		payload := map[string]any{"kind": "context_request", "request": g}
		if g.MemoryID == "" {
			id, art, err := m.env.WritePointer(ctx, pack, "", mk, "context-request.json", payload)
			if err != nil {
				return fmt.Errorf("write context request %s: %w", g.Key, err)
			}
			_, _ = m.env.Store.DB.Exec(ctx, "update gaps set memory_id=$2, art=$3 where key=$1", g.Key, id, art)
		} else {
			art, err := m.env.UpdatePointer(ctx, pack, g.MemoryID, mk, "context-request.json", payload)
			if err != nil {
				return fmt.Errorf("update context request %s: %w", g.Key, err)
			}
			_, _ = m.env.Store.DB.Exec(ctx, "update gaps set art=$2 where key=$1", g.Key, art)
		}
	}
	return nil
}

// StageSearchTotals summarizes the lookups made for one migration stage:
// rule-table lookups, and context_searches (scored).
type StageSearchTotals struct {
	TableHits   int     `json:"rule_table_lookups"`
	Searches    int     `json:"searches"`
	Good        int     `json:"good"`
	Poor        int     `json:"poor"`
	TokensSaved int     `json:"meko_tokens_saved"`
	TokensSent  int     `json:"meko_tokens_sent"`
	MeanTopRaw  float64 `json:"mean_top_memory_similarity"`
	LogArtifact string  `json:"search_log_artifact,omitempty"`
}

// FlushStageLog uploads a migration stage's search log as JSONL to the
// context-gaps datapack and returns totals for the stage turn.
func (m *Monitor) FlushStageLog(ctx context.Context, migrationID, stage string) (StageSearchTotals, error) {
	var t StageSearchTotals
	rows, err := m.env.Store.DB.Query(ctx, `select json_object('at', at, 'run_label', run_label, 'migration_id', migration_id, 'stage', stage, 'purpose', purpose,
		'pack', pack, 'lookup_key', lookup_key, 'query', query, 'match', match, 'exact', exact, 'via', via, 'mem_hits', mem_hits,
		'kb_hits', kb_hits, 'top_mem_raw', top_mem_raw, 'tokens_saved', tokens_saved, 'outcome', outcome, 'gap_key', gap_key), match, coalesce(via,''), coalesce(tokens_saved,0), coalesce(tokens_sent,0),
		coalesce(top_mem_raw,0) from search_log s where migration_id=$1 and stage=$2 and run_label=$3 order by id`,
		migrationID, stage, m.env.RunLabel)
	if err != nil {
		return t, err
	}
	var lines []string
	var sumRaw float64
	for rows.Next() {
		var line, match, via string
		var saved, sent int
		var raw float64
		if err := rows.Scan(&line, &match, &via, &saved, &sent, &raw); err != nil {
			rows.Close()
			return t, err
		}
		lines = append(lines, line)
		if via == "table" {
			t.TableHits++
			continue
		}
		t.Searches++
		if match == Good {
			t.Good++
		} else {
			t.Poor++
		}
		t.TokensSaved += saved
		t.TokensSent += sent
		sumRaw += raw
	}
	rows.Close()
	if len(lines) == 0 {
		return t, nil
	}
	if t.Searches > 0 {
		t.MeanTopRaw = sumRaw / float64(t.Searches)
	}
	fleet, _, _ := strings.Cut(migrationID, "/")
	project, err := m.env.ProjectOfFleet(ctx, fleet)
	if err != nil {
		return t, err
	}
	pack, err := m.env.Pack(ctx, m.env.GapsPack(project))
	if err != nil {
		return t, err
	}
	name := strings.NewReplacer("/", "_").Replace(migrationID) + "-" + stage + "-searches.jsonl"
	t.LogArtifact, err = m.env.PutFile(ctx, pack, "", name, "application/x-ndjson", []byte(strings.Join(lines, "\n")+"\n"))
	return t, err
}

func rowsAffected(r sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// SetQuality sets the thresholds Search judges results by. Stages of several migrations resolve
// their policy at the same time, and each sets it.
func (m *Monitor) SetQuality(q runctx.ContextQuality) {
	m.qmu.Lock()
	m.Quality = q
	m.qmu.Unlock()
}

func (m *Monitor) quality() runctx.ContextQuality {
	m.qmu.Lock()
	defer m.qmu.Unlock()
	return m.Quality
}
