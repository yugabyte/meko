//go:build bench

package memory

import "github.com/yugabyte/meko/src/meko/internal/store"

// withEndUser narrows r to one end user's memories and conversations, and says it could: this
// build's context_search takes filters. A build without them has a withEndUser that returns false.
func withEndUser(r *ContextSearch, user string) bool {
	r.Filters = store.Filter{"end_user_id": user}
	return true
}
