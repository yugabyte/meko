// Package signature turns an extracted schema into normalized construct
// signatures, the keys the factory uses to look up translation rules.
package signature

import (
	"sort"
	"strings"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

// Category groups signatures by how a miss is resolved.
type Category string

const (
	Type     Category = "type"     // create_ddl
	Func     Category = "fn"       // create_ddl (expression mapping)
	Feature  Category = "feature"  // create_ddl or guidance
	Pattern  Category = "pattern"  // implement_test_prompt
	Escalate Category = "escalate" // always a human
)

// Sig is one distinct construct and the objects that use it.
type Sig struct {
	Key      string   `json:"sig"`
	Category Category `json:"category"`
	Objects  []string `json:"objects"`
}

// EscalateTags are code-object tags that always route to a human.
var EscalateTags = map[string]bool{"cross_db": true, "linked_server": true}

// Prefix is the dialect prefix for every signature.
const Prefix = "sqlserver:"

// PatternKey is the pattern signature of a code object, or "" when the
// object escalates (CLR, cross-database, linked server).
func PatternKey(o model.CodeObject) string {
	if o.FunctionKind == "clr" {
		return ""
	}
	var tags []string
	for _, t := range o.Tags {
		if EscalateTags[t] {
			return ""
		}
		if tsql.PatternTags[t] {
			tags = append(tags, t)
		}
	}
	sort.Strings(tags)
	pattern := "simple"
	if len(tags) > 0 {
		pattern = strings.Join(tags, "+")
	}
	kind := string(o.Kind)
	switch o.Kind {
	case model.Function:
		kind += ":" + o.FunctionKind
	case model.Trigger:
		kind += ":" + o.TriggerTiming
	}
	return Prefix + kind + ":pattern=" + pattern
}

// CategoryOf returns the category encoded in a signature key.
func CategoryOf(key string) Category {
	rest := strings.TrimPrefix(key, Prefix)
	switch {
	case strings.HasPrefix(rest, "type:"):
		return Type
	case strings.HasPrefix(rest, "fn:"):
		return Func
	case strings.HasPrefix(rest, "clr:"), rest == "unparseable",
		rest == "feature:cross_db", rest == "feature:linked_server", rest == "function:clr":
		return Escalate
	case strings.HasPrefix(rest, "feature:"):
		return Feature
	default:
		return Pattern
	}
}

// Of computes every distinct signature in a schema, sorted by key.
func Of(s *model.Schema) []Sig {
	acc := map[string]map[string]bool{}
	add := func(key, obj string) {
		if acc[key] == nil {
			acc[key] = map[string]bool{}
		}
		acc[key][obj] = true
	}
	expr := func(e, obj string) {
		funcs, feats := map[string]bool{}, map[string]bool{}
		tsql.ExprFeatures(tsql.Lex(e), funcs, feats)
		for f := range funcs {
			add(Prefix+"fn:"+f, obj)
		}
		for f := range feats {
			add(Prefix+"feature:"+f, obj)
		}
	}

	for _, t := range s.Tables {
		obj := t.Name.String()
		for _, c := range t.Columns {
			if c.Computed != "" {
				add(Prefix+"feature:computed_column", obj)
				expr(c.Computed, obj)
				continue
			}
			add(Prefix+"type:"+c.Type.Name, obj)
			if c.Identity != nil {
				add(Prefix+"feature:identity", obj)
			}
			if c.Default != "" {
				expr(c.Default, obj)
			}
			if strings.Contains(strings.ToUpper(c.Collation), "_CI_") {
				add(Prefix+"feature:ci_collation", obj)
			}
		}
		for _, c := range t.Constraints {
			if c.Kind == model.Check {
				expr(c.Expr, obj)
			}
		}
	}
	for _, ix := range s.Indexes {
		if ix.Where != "" {
			add(Prefix+"feature:filtered_index", ix.Table.String())
			expr(ix.Where, ix.Table.String())
		}
	}
	for _, a := range s.AliasTypes {
		add(Prefix+"type:alias", a.Name.String())
		add(Prefix+"type:"+a.Base.Name, a.Name.String())
	}
	for _, a := range s.Assemblies {
		add(Prefix+"clr:assembly", a)
	}
	for _, syn := range s.Synonyms {
		switch {
		case syn.Parts >= 4:
			add(Prefix+"feature:linked_server", syn.Name.String())
		case syn.Parts == 3:
			add(Prefix+"feature:cross_db", syn.Name.String())
		}
	}
	for _, o := range s.Code {
		obj := o.Name.String()
		if o.FunctionKind == "clr" {
			add(Prefix+"function:clr", obj)
			continue
		}
		for _, t := range o.Tags {
			if EscalateTags[t] {
				add(Prefix+"feature:"+t, obj)
			}
		}
		if k := PatternKey(o); k != "" {
			add(k, obj)
		}
		for _, f := range o.Funcs {
			add(Prefix+"fn:"+f, obj)
		}
		for _, f := range o.Features {
			add(Prefix+"feature:"+f, obj)
		}
		for _, t := range o.TypesUsed {
			add(Prefix+"type:"+t, obj)
		}
	}
	for i := range s.Unparsed {
		add(Prefix+"unparseable", "batch#"+itoa(i+1))
	}

	out := make([]Sig, 0, len(acc))
	for k, objs := range acc {
		sig := Sig{Key: k, Category: CategoryOf(k)}
		for o := range objs {
			sig.Objects = append(sig.Objects, o)
		}
		sort.Strings(sig.Objects)
		out = append(out, sig)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// ForObject returns the signatures one code object depends on.
func ForObject(o model.CodeObject) []string {
	var out []string
	if k := PatternKey(o); k != "" {
		out = append(out, k)
	}
	for _, f := range o.Funcs {
		out = append(out, Prefix+"fn:"+f)
	}
	for _, f := range o.Features {
		out = append(out, Prefix+"feature:"+f)
	}
	for _, t := range o.TypesUsed {
		out = append(out, Prefix+"type:"+t)
	}
	return out
}
