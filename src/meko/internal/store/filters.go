package store

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// Filter is a mem0 filter: field conditions and AND/OR/NOT lists of sub-filters, the grammar
// mem0's own vector stores accept.
//
//	{"user_id": "u"}                       equality ("*" matches anything)
//	{"role": ["user", "assistant"]}        a list means "in"
//	{"n": {"gte": 2}}                      eq ne gt gte lt lte in nin contains icontains
//	{"OR": [{...}, {...}]}                 also AND, NOT (none may match), and $or $and $not
//
// A filter that spells one operator both ways (OR and $or) is refused: mem0 keeps whichever came
// first, which a decoded JSON object no longer says.
type Filter map[string]any

// logicalOps maps mem0's spellings of the logical operators to one.
var logicalOps = map[string]string{"AND": "AND", "OR": "OR", "NOT": "NOT", "$and": "AND", "$or": "OR", "$not": "NOT"}

// field is the SQL a filter key tests: an expression, the arguments it takes first (a JSON path),
// and whether it's a time column, which holds UTC times as timeLayout text.
type field struct {
	expr string
	args []any
	time bool
}

// timeKeys are the keys that name a time column on memories (created_at, updated_at and mem0's
// spellings) and on conversations (created_at, updated_at).
var timeKeys = map[string]bool{"created_at": true, "createdAt": true, "updated_at": true, "updatedAt": true}

// CheckFilter says why f isn't a filter the store can run, or nil when it is: the same checks every
// search makes, so a caller can refuse a filter before any search starts.
func CheckFilter(f Filter) error {
	_, _, err := filterSQL(f, func(key string) field { return field{expr: "x", time: timeKeys[key]} })
	return err
}

// filterSQL compiles f into a SQL condition (with ? placeholders) over a row whose payload keys map
// to fields through col. Values are always bound as parameters, never spliced in.
func filterSQL(f Filter, col func(key string) field) (string, []any, error) {
	if len(f) == 0 {
		return "1", nil, nil
	}
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	sort.Strings(keys) // stable SQL, so statements cache and tests can compare
	var parts []string
	var args []any
	seen := map[string]bool{}
	for _, k := range keys {
		v := f[k]
		if op, ok := logicalOps[k]; ok {
			if seen[op] {
				return "", nil, fmt.Errorf("the filter uses both spellings of %s; use one", op)
			}
			seen[op] = true
			subs, ok := v.([]any)
			if !ok {
				return "", nil, fmt.Errorf("%s needs a list of filters", k)
			}
			var subSQL []string
			for _, s := range subs {
				sm, ok := s.(map[string]any)
				if !ok {
					return "", nil, fmt.Errorf("%s needs a list of filters", k)
				}
				q, a, err := filterSQL(sm, col)
				if err != nil {
					return "", nil, err
				}
				subSQL = append(subSQL, "("+q+")")
				args = append(args, a...)
			}
			switch {
			case op == "AND" && len(subSQL) == 0, op == "NOT" && len(subSQL) == 0:
				parts = append(parts, "1")
			case op == "OR" && len(subSQL) == 0:
				parts = append(parts, "0")
			case op == "AND":
				parts = append(parts, strings.Join(subSQL, " AND "))
			case op == "OR":
				parts = append(parts, "("+strings.Join(subSQL, " OR ")+")")
			default:
				parts = append(parts, "NOT ("+strings.Join(subSQL, " OR ")+")")
			}
			continue
		}
		q, a, err := condition(col(k), v)
		if err != nil {
			return "", nil, fmt.Errorf("filter on %q: %w", k, err)
		}
		parts = append(parts, q)
		args = append(args, a...)
	}
	return strings.Join(parts, " AND "), args, nil
}

// condition is one field's test. Its expression may itself take arguments (a JSON path), which come
// first.
func condition(fd field, v any) (string, []any, error) {
	if fd.time {
		return timeCondition(fd, v)
	}
	expr, exprArgs := fd.expr, fd.args
	with := func(q string, a ...any) (string, []any, error) {
		return q, append(append([]any{}, exprArgs...), a...), nil
	}
	switch v := v.(type) {
	case nil:
		return with(expr + " IS NULL")
	case string:
		if v == "*" {
			return "1", nil, nil
		}
		return with(expr+" = ?", v)
	case []any:
		return inList(expr, exprArgs, v, false)
	case map[string]any:
		if len(v) != 1 {
			return "", nil, fmt.Errorf("an operator object needs exactly one operator")
		}
		for op, arg := range v {
			if op != "in" && op != "nin" && !scalar(arg) {
				return "", nil, fmt.Errorf("%s needs a string, number, boolean or null", op)
			}
			switch op {
			case "eq":
				return condition(fd, arg)
			case "ne":
				if arg == nil {
					return with(expr + " IS NOT NULL")
				}
				return with(expr+" IS NOT ?", arg)
			case "gt", "gte", "lt", "lte":
				sym := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[op]
				return with(expr+" "+sym+" ?", arg)
			case "in", "nin":
				list, ok := arg.([]any)
				if !ok {
					return "", nil, fmt.Errorf("%s needs a list", op)
				}
				return inList(expr, exprArgs, list, op == "nin")
			case "contains":
				return with("(typeof("+expr+") = 'text' AND instr("+expr+", ?) > 0)", repeat(exprArgs, arg)...)
			case "icontains":
				return with("(typeof("+expr+") = 'text' AND instr(lower("+expr+"), lower(?)) > 0)",
					repeat(exprArgs, arg)...)
			}
			return "", nil, fmt.Errorf("unknown operator %q", op)
		}
	}
	return with(expr+" = ?", v) // numbers and booleans
}

// repeat is the arguments for a condition that names expr twice: expr's own arguments again,
// then arg. (with prepends the first copy.)
func repeat(exprArgs []any, arg any) []any {
	return append(append([]any{}, exprArgs...), arg)
}

func inList(expr string, exprArgs, list []any, negate bool) (string, []any, error) {
	for _, v := range list {
		if !scalar(v) {
			return "", nil, fmt.Errorf("a list holds strings, numbers, booleans or nulls")
		}
	}
	if len(list) == 0 {
		if negate {
			return "1", nil, nil
		}
		return "0", nil, nil
	}
	q := strings.TrimSuffix(strings.Repeat("?, ", len(list)), ", ")
	if negate { // a missing key isn't in any list, as in mem0 (NULL NOT IN ... is NULL in SQL)
		args := append(append(append([]any{}, exprArgs...), exprArgs...), list...)
		return "(" + expr + " IS NULL OR " + expr + " NOT IN (" + q + "))", args, nil
	}
	return expr + " IN (" + q + ")", append(append([]any{}, exprArgs...), list...), nil
}

// scalar says whether v is a value SQL can compare: a string, number, boolean or null.
func scalar(v any) bool {
	switch v.(type) {
	case []any, map[string]any:
		return false
	}
	return true
}

// timeCondition is a time column's test. The column holds UTC times as timeLayout text, nine
// fractional digits, so comparing the text compares the times once a value is written the same way.
// A value is an RFC 3339 time or a date (2006-01-02), and names the span its precision covers: a
// date its day, a time to the second its second, a time to the millisecond its millisecond. eq, in
// and ne test whether a time falls in that span, so a reply's created_at, given to the millisecond,
// finds its row; gt and lte compare with the span's end, gte and lt with its start, so lte
// "2026-12-12" takes in the whole day. contains and icontains test the text.
func timeCondition(fd field, v any) (string, []any, error) {
	expr := fd.expr
	in := func(vals []any) (string, []any, error) {
		if len(vals) == 0 {
			return "0", nil, nil
		}
		var parts []string
		var args []any
		for _, val := range vals {
			lo, hi, err := timeSpan(val)
			if err != nil {
				return "", nil, err
			}
			parts = append(parts, "("+expr+" >= ? AND "+expr+" < ?)")
			args = append(append(append(append(args, fd.args...), lo), fd.args...), hi)
		}
		return "(" + strings.Join(parts, " OR ") + ")", args, nil
	}
	not := func(q string, a []any, err error) (string, []any, error) {
		if err != nil {
			return "", nil, err
		}
		return "(" + expr + " IS NULL OR NOT " + q + ")", append(slices.Clone(fd.args), a...), nil
	}
	switch v := v.(type) {
	case nil:
		return expr + " IS NULL", slices.Clone(fd.args), nil
	case string:
		if v == "*" {
			return "1", nil, nil
		}
		return in([]any{v})
	case []any:
		return in(v)
	case map[string]any:
		if len(v) != 1 {
			return "", nil, fmt.Errorf("an operator object needs exactly one operator")
		}
		for op, arg := range v {
			switch op {
			case "contains", "icontains":
				return condition(field{expr: fd.expr, args: fd.args}, v)
			case "in", "nin":
				list, ok := arg.([]any)
				if !ok {
					return "", nil, fmt.Errorf("%s needs a list", op)
				}
				if op == "nin" {
					if len(list) == 0 {
						return "1", nil, nil
					}
					return not(in(list))
				}
				return in(list)
			case "eq":
				if !scalar(arg) { // as in condition: eq takes a value, never another operator or a list
					return "", nil, fmt.Errorf("eq needs a string, number, boolean or null")
				}
				return timeCondition(fd, arg)
			case "ne":
				if arg == nil {
					return expr + " IS NOT NULL", slices.Clone(fd.args), nil
				}
				return not(in([]any{arg}))
			case "gt", "gte", "lt", "lte":
				lo, hi, err := timeSpan(arg)
				if err != nil {
					return "", nil, err
				}
				bound := map[string]string{"gt": hi, "gte": lo, "lt": lo, "lte": hi}[op]
				sym := map[string]string{"gt": ">=", "gte": ">=", "lt": "<", "lte": "<"}[op]
				return expr + " " + sym + " ?", append(slices.Clone(fd.args), bound), nil
			}
			return "", nil, fmt.Errorf("unknown operator %q", op)
		}
	}
	return "", nil, fmt.Errorf("needs an RFC 3339 time or a date (2006-01-02)")
}

// timeSpan is the span a time value names, as timeLayout text in UTC: from its start, inclusive, to
// its end, exclusive. A date is its day; a time is as long as its last digit: a second, a
// millisecond, a nanosecond.
func timeSpan(v any) (lo, hi string, err error) {
	s, ok := v.(string)
	if !ok {
		return "", "", fmt.Errorf("needs an RFC 3339 time or a date (2006-01-02)")
	}
	if t, perr := time.Parse(time.DateOnly, s); perr == nil {
		return t.UTC().Format(timeLayout), t.AddDate(0, 0, 1).UTC().Format(timeLayout), nil
	}
	t, perr := time.Parse(time.RFC3339Nano, s)
	if perr != nil {
		return "", "", fmt.Errorf("%q isn't an RFC 3339 time or a date (2006-01-02)", s)
	}
	digits := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		for _, r := range s[i+1:] {
			if r < '0' || r > '9' {
				break
			}
			digits++
		}
	}
	unit := time.Duration(math.Pow10(9 - min(digits, 9)))
	return t.UTC().Format(timeLayout), t.Add(unit).UTC().Format(timeLayout), nil
}
