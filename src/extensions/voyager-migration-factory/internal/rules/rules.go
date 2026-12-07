// Package rules stores, finds and promotes translation rules. A rule is a
// pointer memory ([mf:rule sig=... scope=...]) plus an exact JSON payload in
// an artifact. Scopes: private (one migration, fleet datapack), fleet
// (fleet datapack), global (translations/sqlserver).
package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/store"
)

// Actions.
const (
	Map      = "map"      // deterministic template (types, functions)
	Guidance = "guidance" // instructions + example for the translate agent
	Escalate = "escalate" // always route to a human
	Policy   = "policy"   // behavior driven by run-context policy
)

type Example struct {
	TSQL string `json:"tsql"`
	PG   string `json:"pg"`
}

// Rule is the exact payload of a translation rule.
type Rule struct {
	Kind        string         `json:"kind"`
	Signature   string         `json:"signature"`
	Category    string         `json:"category"`
	Version     int            `json:"version"`
	Scope       string         `json:"scope"`
	Fleet       string         `json:"fleet,omitempty"`
	MigrationID string         `json:"migration_id,omitempty"`
	Action      string         `json:"action"`
	PG          string         `json:"pg,omitempty"`     // template: $1, $2 args; $p1 = min($1,6)
	PGMax       string         `json:"pg_max,omitempty"` // when the first arg is MAX
	PGDefault   string         `json:"pg_default,omitempty"`
	Prelude     []string       `json:"prelude,omitempty"`
	Guidance    string         `json:"guidance,omitempty"`
	Example     *Example       `json:"example,omitempty"`
	Tests       []string       `json:"tests,omitempty"`
	Evidence    map[string]any `json:"evidence,omitempty"`
	ApprovedBy  string         `json:"approved_by,omitempty"`
	PromotedBy  string         `json:"promoted_by,omitempty"`
	Source      string         `json:"source"` // seed, auto, review, promotion
	SourceTrace string         `json:"source_trace,omitempty"`
	Summary     string         `json:"summary"`
}

// Found is a rule resolved for a lookup.
type Found struct {
	Rule     Rule
	MemoryID string
	Pack     string
	Marker   string
}

// Lookup finds the most specific rule for a signature: private (this
// migration) or fleet in the fleet datapack, else global.
type Lookup struct {
	Env         *mf.Env
	Fleet       string
	MigrationID string
	Stage       string

	mu    sync.Mutex
	cache map[string]*Found
}

func scopeRank(s string) int {
	switch s {
	case "private":
		return 3
	case "fleet":
		return 2
	case "global":
		return 1
	}
	return 0
}

func best(hits []mf.Hit) (mf.Hit, bool) {
	sort.SliceStable(hits, func(i, j int) bool {
		ri, rj := scopeRank(hits[i].Marker.Attrs["scope"]), scopeRank(hits[j].Marker.Attrs["scope"])
		if ri != rj {
			return ri > rj
		}
		vi, _ := strconv.Atoi(hits[i].Marker.Attrs["v"])
		vj, _ := strconv.Atoi(hits[j].Marker.Attrs["v"])
		return vi > vj
	})
	if len(hits) == 0 {
		return mf.Hit{}, false
	}
	return hits[0], true
}

// Find returns the rule for sig, or nil. The rule table answers exact
// signatures; when it has none, Meko is searched (which also finds rules
// written there by hand, and turns a miss into a context request). The
// SearchOut of the final lookup is returned so callers can record the
// outcome (and gap impact) of a miss.
func (l *Lookup) Find(ctx context.Context, sig string) (*Found, mf.SearchOut, error) {
	l.mu.Lock()
	if l.cache == nil {
		l.cache = map[string]*Found{}
	}
	if f, ok := l.cache[sig]; ok {
		l.mu.Unlock()
		return f, mf.SearchOut{Class: mf.Good}, nil
	}
	l.mu.Unlock()

	fleetPack, err := l.Env.Pack(ctx, l.Env.FleetPack(l.Fleet))
	if err != nil {
		return nil, mf.SearchOut{}, err
	}
	globalPack, err := l.Env.Pack(ctx, l.Env.Cfg.TranslationsPack())
	if err != nil {
		return nil, mf.SearchOut{}, err
	}
	f, out, err := l.fromTable(ctx, fleetPack, globalPack, sig)
	if err == nil && f == nil {
		f, out, err = l.search(ctx, fleetPack, globalPack, sig)
	}
	if err != nil {
		return nil, out, err
	}
	l.mu.Lock()
	l.cache[sig] = f
	l.mu.Unlock()
	return f, out, nil
}

// Covering is the live rule a migration of fleet would use for sig (its own private rule, the fleet's,
// else a global one: the same choice lookups make), or nil when the rule table has none.
func Covering(ctx context.Context, env *mf.Env, fleet, migrationID, sig string) (*Learned, error) {
	fleetPack, err := env.Pack(ctx, env.FleetPack(fleet))
	if err != nil {
		return nil, err
	}
	globalPack, err := env.Pack(ctx, env.Cfg.TranslationsPack())
	if err != nil {
		return nil, err
	}
	var l Learned
	err = env.Rules.DB.QueryRow(ctx, `select memory_id, pack, sig, v, scope, coalesce(migration_id,'') from rules
		where sig=$1 and superseded_by is null and (
		  (pack_id=$2 and (scope='fleet' or (scope='private' and migration_id=$3))) or (pack_id=$4 and scope='global'))
		order by case scope when 'private' then 3 when 'fleet' then 2 else 1 end desc, v desc, created_at desc limit 1`,
		sig, fleetPack.ID, migrationID, globalPack.ID).Scan(&l.MemoryID, &l.Pack, &l.Sig, &l.V, &l.Scope, &l.MigrationID)
	if store.NoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// fromTable looks sig up in the rule table: private (this migration) or
// fleet rules in the fleet datapack, else a global rule.
func (l *Lookup) fromTable(ctx context.Context, fleetPack, globalPack mf.Pack, sig string) (*Found, mf.SearchOut, error) {
	var f Found
	var art string
	var payload []byte
	err := l.Env.Rules.DB.QueryRow(ctx, `select memory_id, pack, art, payload from rules
		where sig=$1 and superseded_by is null and (
		  (pack_id=$2 and (scope='fleet' or (scope='private' and migration_id=$3))) or (pack_id=$4 and scope='global'))
		order by case scope when 'private' then 3 when 'fleet' then 2 else 1 end desc, v desc, created_at desc limit 1`,
		sig, fleetPack.ID, l.MigrationID, globalPack.ID).Scan(&f.MemoryID, &f.Pack, &art, &payload)
	if store.NoRows(err) {
		return nil, mf.SearchOut{}, nil
	}
	if err != nil {
		return nil, mf.SearchOut{}, err
	}
	if err := jsonUnmarshal(payload, &f.Rule); err != nil {
		return nil, mf.SearchOut{}, err
	}
	mk := f.Rule.Marker()
	mk.Attrs["art"] = "sha256:" + strings.TrimPrefix(art, "sha256:")
	f.Marker = mk.String()
	req := mf.SearchReq{Pack: fleetPack, Purpose: "rule_lookup_fleet", Key: sig, Query: "rules table: " + sig, Kind: "rule",
		MigrationID: l.MigrationID, Fleet: l.Fleet, Stage: l.Stage}
	if f.Rule.Scope == "global" {
		req.Pack, req.Purpose = globalPack, "rule_lookup"
	}
	out, err := l.Env.Monitor.RecordTable(ctx, req, f.MemoryID)
	if err != nil {
		return nil, out, err
	}
	l.Env.Monitor.Outcome(ctx, out, "applied "+f.Rule.Scope+" rule", nil)
	return &f, out, nil
}

// search looks sig up with context_search, fleet datapack first, then
// global. Returns nil when neither has an exact match.
func (l *Lookup) search(ctx context.Context, fleetPack, globalPack mf.Pack, sig string) (*Found, mf.SearchOut, error) {
	query := "[mf:rule sig=" + sig + "]"
	out, err := l.Env.Monitor.Search(ctx, mf.SearchReq{Pack: fleetPack, Purpose: "rule_lookup_fleet", Key: sig,
		Query: query, Kind: "rule", MigrationID: l.MigrationID, Fleet: l.Fleet, Stage: l.Stage,
		Match: func(m meko.Marker) bool {
			if m.Attrs["sig"] != sig {
				return false
			}
			s := m.Attrs["scope"]
			return s == "fleet" || (s == "private" && m.Attrs["mig"] == meko.SafeValue(l.MigrationID))
		}})
	if err != nil {
		return nil, out, err
	}
	pack := fleetPack
	h, ok := best(out.Exact)
	if ok {
		l.Env.Monitor.Outcome(ctx, out, "applied "+h.Marker.Attrs["scope"]+" rule", nil)
	} else {
		out, err = l.Env.Monitor.Search(ctx, mf.SearchReq{Pack: globalPack, Purpose: "rule_lookup", Key: sig,
			Query: query, Kind: "rule", MigrationID: l.MigrationID, Fleet: l.Fleet, Stage: l.Stage,
			RaiseGap: true, SuggestedPack: globalPack.Name,
			Match: func(m meko.Marker) bool { return m.Attrs["sig"] == sig && m.Attrs["scope"] == "global" }})
		if err != nil {
			return nil, out, err
		}
		h, ok = best(out.Exact)
		pack = globalPack
		if ok {
			l.Env.Monitor.Outcome(ctx, out, "applied global rule", nil)
		}
	}
	if !ok {
		return nil, out, nil
	}
	var r Rule
	b, err := l.Env.Artifact(ctx, pack, h.Marker.Attrs["art"])
	if err != nil {
		return nil, out, err
	}
	if err := jsonUnmarshal(b, &r); err != nil {
		return nil, out, err
	}
	return &Found{Rule: r, MemoryID: h.MemoryID, Pack: pack.Name, Marker: h.Marker.String()}, out, nil
}

// Marker builds the pointer marker for a rule.
func (r Rule) Marker() meko.Marker {
	attrs := map[string]string{"sig": r.Signature, "v": strconv.Itoa(max(r.Version, 1)), "scope": r.Scope}
	if r.Fleet != "" && r.Scope != "global" {
		attrs["fleet"] = r.Fleet
	}
	if r.Scope == "private" {
		attrs["mig"] = meko.SafeValue(r.MigrationID)
	}
	if from, _ := r.Evidence["learned_in"].(string); from != "" && r.Scope == "fleet" {
		attrs["from"] = meko.SafeValue(from) // the migration that taught it
	}
	return meko.Marker{Kind: "rule", Attrs: attrs, Summary: oneLine(r.Summary)}
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 220 {
		s = s[:217] + "..."
	}
	return s
}

// Write stores a rule in a datapack and in the rule table.
func Write(ctx context.Context, env *mf.Env, packName, conv string, r Rule) (string, error) {
	p, err := env.Pack(ctx, packName)
	if err != nil {
		return "", err
	}
	if r.Kind == "" {
		r.Kind = "rule"
	}
	// One live rule per signature in a scope (per migration for private ones): a new one is the next
	// version and supersedes the live ones, so a lookup never chooses between siblings.
	var prev []string
	maxV := 0
	rows, err := env.Rules.DB.Query(ctx, `select memory_id, v from rules where pack_id=$1 and sig=$2 and scope=$3
		and superseded_by is null and ($3 <> 'private' or migration_id=$4)`, p.ID, r.Signature, r.Scope, r.MigrationID)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var mid string
		var v int
		if rows.Scan(&mid, &v) == nil {
			prev = append(prev, mid)
			maxV = max(maxV, v)
		}
	}
	rows.Close()
	if maxV > 0 {
		r.Version = maxV + 1
	}
	id, art, err := env.WritePointer(ctx, p, conv, r.Marker(), "rule.json", r)
	if err != nil {
		return "", err
	}
	if err := insert(ctx, env, p, id, art, r); err != nil {
		return id, err
	}
	for _, old := range prev {
		if err := Supersede(ctx, env, old, id); err != nil {
			return id, err
		}
	}
	if r.Scope != "global" {
		return id, nil
	}
	// The shared knowledge now has this rule: close the context requests for it.
	rows, err = env.Store.DB.Query(ctx, `update gaps set status='resolved', resolved_by=$2, resolved_run=$3
		where lookup_key=$1 and purpose='rule_lookup' and status='open' returning key`, r.Signature, id, env.RunLabel)
	if err != nil {
		return id, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			env.Monitor.MarkDirty(k)
		}
	}
	return id, rows.Err()
}

func insert(ctx context.Context, env *mf.Env, p mf.Pack, memoryID, art string, r Rule) error {
	payload, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = env.Rules.DB.Exec(ctx, `insert into rules(memory_id, pack_id, pack, sig, v, scope, fleet, migration_id, art, payload, summary, source)
		values($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) on conflict (memory_id) do nothing`,
		memoryID, p.ID, p.Name, r.Signature, max(r.Version, 1), r.Scope, r.Fleet, r.MigrationID, art, payload, r.Summary, r.Source)
	return err
}

// Learned is a rule in the rule table (for listing and promotion).
type Learned struct {
	MemoryID    string
	Pack        string
	Sig         string
	V           int
	Scope       string
	Art         string
	MigrationID string
	Fleet       string
	Summary     string
	Source      string
	Superseded  string
}

// ListLearned lists the rules in this account's datapacks that match cond
// (a SQL condition on the rules table, with $1… for args).
func ListLearned(ctx context.Context, env *mf.Env, cond string, args ...any) ([]Learned, error) {
	ids, err := packIDs(ctx, env)
	if err != nil {
		return nil, err
	}
	if cond == "" {
		cond = "1=1"
	}
	in, args := store.In(args, ids)
	rows, err := env.Rules.DB.Query(ctx, `select memory_id, pack, sig, v, scope, art, migration_id, fleet,
		coalesce(summary,''), coalesce(source,''), coalesce(superseded_by,'') from rules
		where pack_id in `+in+` and (`+cond+`) order by created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Learned{}
	for rows.Next() {
		var l Learned
		if err := rows.Scan(&l.MemoryID, &l.Pack, &l.Sig, &l.V, &l.Scope, &l.Art, &l.MigrationID, &l.Fleet, &l.Summary, &l.Source, &l.Superseded); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Taught is a rule a migration taught: the rule as it was saved for that migration, and the scope
// it has been promoted to since ("" while it is still the migration's own private rule, and when
// a wider rule that another migration taught covers it now).
type Taught struct {
	Rule       Rule
	PromotedTo string
}

// TaughtBy lists the rules a migration taught, one per signature, in the order they were saved.
// The rule table is the record: a migration's private rule stays in it, marked superseded, after
// it is promoted. packID is the fleet datapack's.
func TaughtBy(ctx context.Context, env *mf.Env, packID, migrationID string) ([]Taught, error) {
	rows, err := env.Rules.DB.Query(ctx, `select memory_id, sig, scope, coalesce(source,''), payload, coalesce(superseded_by,'')
		from rules where migration_id=$1 and pack_id=$2 order by created_at, v`, migrationID, packID)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, superseded string
		rule           Rule
	}
	var all []row
	for rows.Next() {
		var r row
		var sig, scope, source string
		var payload []byte
		if err := rows.Scan(&r.id, &sig, &scope, &source, &payload, &r.superseded); err != nil {
			rows.Close()
			return nil, err
		}
		// A payload that doesn't read still names a rule this migration taught.
		if jsonUnmarshal(payload, &r.rule) != nil || r.rule.Signature == "" {
			r.rule = Rule{Signature: sig, Scope: scope, Source: source, MigrationID: migrationID}
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	at := map[string]int{}
	out := []Taught{}
	for _, r := range all {
		t := Taught{Rule: r.rule}
		if r.superseded != "" {
			to, replaced, err := promotedTo(ctx, env, r.id, r.rule.Scope, r.superseded)
			if err != nil {
				return nil, err
			}
			if replaced {
				continue // a newer rule of this migration's own took its place: that one is listed
			}
			t.PromotedTo = to
		}
		if i, ok := at[r.rule.Signature]; ok {
			out[i] = t
			continue
		}
		at[r.rule.Signature] = len(out)
		out = append(out, t)
	}
	return out, nil
}

// promotedTo follows a superseded rule to what it became: the scope of the last rule made by
// promoting it (fleet, then perhaps global), or "" when the rule that took its place wasn't made
// from it (a wider rule already covered the signature). replaced is true when the rule that took
// its place has the same scope: a newer version.
func promotedTo(ctx context.Context, env *mf.Env, memoryID, scope, by string) (to string, replaced bool, err error) {
	from := memoryID
	for hop := 0; by != "" && hop < 4; hop++ {
		var nextScope, next string
		var payload []byte
		err := env.Rules.DB.QueryRow(ctx, "select scope, payload, coalesce(superseded_by,'') from rules where memory_id=$1", by).Scan(&nextScope, &payload, &next)
		if store.NoRows(err) {
			break
		}
		if err != nil {
			return "", false, err
		}
		if hop == 0 && nextScope == scope {
			return "", true, nil
		}
		var r Rule
		_ = jsonUnmarshal(payload, &r)
		if pf, _ := r.Evidence["promoted_from"].(string); !strings.HasSuffix(pf, ":"+from) {
			break
		}
		to, from, by = nextScope, by, next
	}
	return to, false, nil
}

// Promote raises a rule one scope: private → fleet, or fleet → global.
//
// Meko's memory_promote moves a memory into the shared knowledge base, where
// context_search's knowledge-base bucket does not return it (relevance
// cutoff). So promotion does two things: the source memory is rewritten as a
// rule_doc and promoted (collective knowledge, visible and governed in the
// Meko UI), and a new pointer memory at the higher scope is written so
// context_search keeps finding the rule.
func Promote(ctx context.Context, env *mf.Env, memoryID, to string, idents []string) (string, error) {
	ls, err := ListLearned(ctx, env, "memory_id=$1", memoryID)
	if err != nil {
		return "", err
	}
	if len(ls) == 0 {
		return "", fmt.Errorf("no learned rule with memory id %s (see `meko voyager rules`)", memoryID)
	}
	l := ls[0]
	if l.Superseded != "" {
		return "", fmt.Errorf("rule %s was already promoted (now %s)", memoryID, l.Superseded)
	}
	switch {
	case to == "fleet" && l.Scope != "private":
		return "", fmt.Errorf("only private rules can be promoted to fleet (this one is %s)", l.Scope)
	case to == "global" && l.Scope != "fleet":
		return "", fmt.Errorf("only fleet rules can be promoted to global (this one is %s); promote to fleet first", l.Scope)
	case to != "fleet" && to != "global":
		return "", fmt.Errorf("--to must be fleet or global")
	}
	src, err := env.Pack(ctx, l.Pack)
	if err != nil {
		return "", err
	}
	b, err := env.Artifact(ctx, src, l.Art)
	if err != nil {
		return "", err
	}
	var r Rule
	if err := jsonUnmarshal(b, &r); err != nil {
		return "", err
	}
	r.Scope, r.Source, r.PromotedBy = to, "promotion", mf.Name(mf.Actor(ctx))
	if r.Evidence == nil {
		r.Evidence = map[string]any{}
	}
	r.Evidence["promoted_from"] = l.Scope + ":" + memoryID
	if _, ok := r.Evidence["learned_in"]; !ok && r.MigrationID != "" {
		r.Evidence["learned_in"] = r.MigrationID // the migration that taught it, kept within the fleet
	}
	dest := l.Pack
	if to == "global" {
		dest = env.Cfg.TranslationsPack()
		r = Anonymize(r, idents)
		r.Fleet, r.MigrationID = "", ""
		delete(r.Evidence, "learned_in") // no customer names in global (data_policy)
	} else {
		r.MigrationID = ""
	}
	newID, err := Write(ctx, env, dest, "", r)
	if err != nil {
		return "", err
	}
	// Governance copy: rewrite the source pointer as documentation and promote
	// it into the source datapack's shared knowledge base.
	doc := r.Marker()
	doc.Kind = "rule_doc"
	doc.Attrs["promoted_to"] = to
	doc.Attrs["art"] = "sha256:" + strings.TrimPrefix(l.Art, "sha256:")
	if err := env.Meko.MemoryUpdate(ctx, src.ID, src.Conv, memoryID, doc.String()); err != nil {
		return newID, fmt.Errorf("rule promoted, but rewriting the source memory failed: %w", err)
	}
	if err := env.Meko.MemoryPromote(ctx, src.ID, src.Conv, []string{memoryID}); err != nil {
		return newID, fmt.Errorf("rule promoted, but memory_promote of the source failed: %w", err)
	}
	return newID, Supersede(ctx, env, memoryID, newID)
}

// Supersede marks a rule as replaced by another (promoted, or covered by a
// rule already at the higher scope), so lookups no longer return it.
func Supersede(ctx context.Context, env *mf.Env, memoryID, by string) error {
	_, err := env.Rules.DB.Exec(ctx, "update rules set superseded_by=$2 where memory_id=$1", memoryID, by)
	return err
}

// packIDs lists the ids of this account's datapacks that are set up.
func packIDs(ctx context.Context, env *mf.Env) ([]string, error) {
	names, err := env.ManagedPacks(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, n := range names {
		if p, err := env.Pack(ctx, n); err == nil {
			ids = append(ids, p.ID)
		}
	}
	return ids, nil
}

var identRE = regexp.MustCompile(`\[[^\]]+\]|@@\w+|@\w+|\b\w+\b`)

// sqlWords are never anonymized, even when a fleet has an object or column with the same name (a
// table called Order must not turn ORDER BY into objN BY): T-SQL and PostgreSQL keywords and types.
var sqlWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`add all alter and any as asc authorization backup begin between bigint binary bit break by
		cascade case cast char character check checkpoint close clustered coalesce collate column commit compute constraint contains
		continue convert create cross current current_date current_time current_timestamp current_user cursor database date datetime
		datetime2 datetimeoffset deallocate dec decimal declare default delete deny desc distinct do double drop else end errlvl escape
		except exec execute exists exit external fetch file fillfactor float for foreign freetext from full function goto grant group
		having hierarchyid holdlock identity if image in index inner insert int integer intersect into is join key kill language
		left level like limit lineno load local merge money national nchar next nocheck nocount nonclustered not ntext null nullif
		numeric nvarchar of off offsets on open opendatasource openquery openrowset openxml option or order out outer output over
		partition percent pivot plan precision primary print proc procedure public raiserror read readtext real reconfigure
		references replication restore restrict return returning returns revert revoke right rollback rowcount rowguidcol rows rule
		save schema select session_user set setuser shutdown smallint smallmoney some sql_variant statistics system_user table
		tablesample text textsize then throw ties time timestamp tinyint to top tran transaction trigger truncate try try_convert
		tsequal union unique uniqueidentifier unpivot update updatetext use user using values varbinary varchar varying view
		waitfor when where while with within writetext xml boolean bytea uuid serial bigserial timestamptz interval jsonb json
		language plpgsql sql perform raise exception notice diagnostics row_count found loop exit record returning least greatest
		window range preceding following unbounded first last nulls lateral`) {
		m[w] = true
	}
	return m
}()

// Anonymize replaces schema-specific identifiers (tables, columns, objects,
// parameters) in a rule's example and guidance with placeholders, as
// data_policy.never_store requires for global rules.
func Anonymize(r Rule, idents []string) Rule {
	set := map[string]bool{}
	for _, id := range idents {
		if len(id) > 1 {
			set[strings.ToLower(id)] = true
		}
	}
	names := map[string]string{}
	repl := func(s string) string {
		return identRE.ReplaceAllStringFunc(s, func(tok string) string {
			if strings.HasPrefix(tok, "@@") {
				return tok // system functions (@@ROWCOUNT, @@FETCH_STATUS)
			}
			bare := strings.ToLower(strings.Trim(tok, "[]\""))
			if sqlWords[bare] && !strings.HasPrefix(tok, "[") {
				return tok
			}
			isParam := strings.HasPrefix(tok, "@") && !strings.HasPrefix(tok, "@@")
			// PL/pgSQL variables derived from schema names: p_amount, v_invoiceid.
			derived := false
			for _, pre := range []string{"p_", "v_", "in_", "out_", "l_"} {
				if strings.HasPrefix(bare, pre) && set[strings.TrimPrefix(bare, pre)] {
					derived = true
				}
			}
			if !set[bare] && !isParam && !derived {
				return tok
			}
			if n, ok := names[bare]; ok {
				return n
			}
			n := fmt.Sprintf("obj%d", len(names)+1)
			if derived {
				n = fmt.Sprintf("v_%d", len(names)+1)
			}
			if isParam {
				n = fmt.Sprintf("@p%d", len(names)+1)
			}
			names[bare] = n
			return n
		})
	}
	if r.Example != nil {
		r.Example = &Example{TSQL: repl(r.Example.TSQL), PG: repl(r.Example.PG)}
	}
	r.Guidance = repl(r.Guidance)
	r.Summary = repl(r.Summary)
	r.Tests = nil // tests reference concrete schema objects
	for k := range r.Evidence {
		if k != "tests_passed" && k != "promoted_from" && k != "migrations_applied" {
			delete(r.Evidence, k)
		}
	}
	return r
}
