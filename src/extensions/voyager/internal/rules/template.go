package rules

import (
	"encoding/json"
	"strconv"
	"strings"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// RenderType renders a type rule for concrete args, e.g. numeric($1,$2) with
// [12 2] → numeric(12,2). $p1 clamps the first arg to Postgres' max
// fractional-seconds precision (6).
func (r Rule) RenderType(args []string) string {
	if len(args) > 0 && strings.EqualFold(args[0], "max") && r.PGMax != "" {
		return r.PGMax
	}
	if len(args) == 0 && r.PGDefault != "" {
		return r.PGDefault
	}
	out := r.PG
	if len(args) > 0 {
		p := args[0]
		if n, err := strconv.Atoi(p); err == nil && n > 6 {
			p = "6"
		}
		out = strings.ReplaceAll(out, "$p1", p)
	} else {
		out = strings.ReplaceAll(out, "($p1)", "")
	}
	for i := len(args); i >= 1; i-- {
		out = strings.ReplaceAll(out, "$"+strconv.Itoa(i), args[i-1])
	}
	// Drop unfilled parameter lists, e.g. varchar($1) with no args.
	if i := strings.Index(out, "($"); i >= 0 {
		if j := strings.Index(out[i:], ")"); j >= 0 {
			out = out[:i] + out[i+j+1:]
		}
	}
	return out
}

// RenderCall renders a function rule for call arguments.
func (r Rule) RenderCall(args []string) string {
	out := r.PG
	for i := len(args); i >= 1; i-- {
		out = strings.ReplaceAll(out, "$"+strconv.Itoa(i), args[i-1])
	}
	return out
}
