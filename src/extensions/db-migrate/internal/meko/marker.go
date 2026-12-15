package meko

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Marker is the structured prefix of a pointer memory:
//
//	[mf:rule sig=sqlserver:type:money v=1 scope=global art=sha256:…] summary
//
// The exact payload lives in the artifact named by art=; the memory exists so
// context_search can find it.
type Marker struct {
	Kind    string
	Attrs   map[string]string
	Summary string
}

var markerRE = regexp.MustCompile(`\[mf:([a-z_]+)((?:\s+[a-z_]+=[^\s\]]+)*)\]\s*([^\n]*)`)

// Order of well-known attributes when formatting; others follow sorted.
var attrOrder = []string{"sig", "key", "v", "scope", "fleet", "mig", "status", "pack", "art"}

func (m Marker) String() string {
	var b strings.Builder
	b.WriteString("[mf:" + m.Kind)
	seen := map[string]bool{}
	write := func(k string) {
		if v, ok := m.Attrs[k]; ok && !seen[k] {
			fmt.Fprintf(&b, " %s=%s", k, v)
			seen[k] = true
		}
	}
	for _, k := range attrOrder {
		write(k)
	}
	var rest []string
	for k := range m.Attrs {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		write(k)
	}
	b.WriteString("]")
	if m.Summary != "" {
		b.WriteString(" " + m.Summary)
	}
	return b.String()
}

// ParseMarkers returns every marker found in text.
func ParseMarkers(text string) []Marker {
	var out []Marker
	for _, m := range markerRE.FindAllStringSubmatch(text, -1) {
		mk := Marker{Kind: m[1], Attrs: map[string]string{}, Summary: strings.TrimSpace(m[3])}
		for _, kv := range strings.Fields(m[2]) {
			if k, v, ok := strings.Cut(kv, "="); ok {
				mk.Attrs[k] = v
			}
		}
		out = append(out, mk)
	}
	return out
}

// SafeValue makes a value safe to embed in a marker (no spaces or brackets).
func SafeValue(s string) string {
	return strings.NewReplacer(" ", "_", "]", ")", "[", "(", "\n", "_").Replace(s)
}
