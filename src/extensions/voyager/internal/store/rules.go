package store

import (
	"strconv"
	"strings"
)

// RuleDB is the rule index: translation rules keyed by exact signature. An exact signature is a key
// lookup, not a similarity search, so rules are read from this table rather than found with
// context_search (an earlier prototype found this). Rows mirror rule pointer memories in Meko: memory_id and
// art name the memory and artifact, payload is the artifact's exact JSON. A promoted rule is
// superseded by the rule written at the higher scope. Rows are keyed by datapack id as well as name.
type RuleDB struct {
	DB *DB
}

// In renders "$n, $n+1, ..." placeholders for a list, starting after the args already used, and
// returns the args extended with the list. SQLite has no arrays, so `= any($1)` becomes `in (...)`.
func In[T any](args []any, list []T) (string, []any) {
	ph := make([]string, len(list))
	for i, v := range list {
		args = append(args, v)
		ph[i] = "$" + strconv.Itoa(len(args))
	}
	if len(ph) == 0 {
		return "(null)", args
	}
	return "(" + strings.Join(ph, ", ") + ")", args
}
