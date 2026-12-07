package stages

import (
	"context"
	"fmt"
	"strings"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/signature"
)

// Suggest drafts the "add this context" text for a context request. Types,
// functions and policies get a deterministic suggestion; code patterns get a
// short Haiku-drafted one naming what a reusable rule should contain.
func Suggest(env *mf.Env) mf.SuggestFunc {
	return func(ctx context.Context, g mf.Gap) string {
		migs := strings.Join(g.Migrations, ", ")
		switch g.Purpose {
		case "run_context":
			return fmt.Sprintf("Add a run-context document to %s ([mf:run_context scope=org]); the factory fell back to a last-known-good copy.", g.SuggestedPack)
		case "estimators":
			return fmt.Sprintf("Add plan estimators to %s ([mf:estimators scope=org]); plans used built-in defaults for %s.", g.SuggestedPack, migs)
		}
		cat := signature.CategoryOf(g.LookupKey)
		item := strings.TrimPrefix(g.LookupKey, signature.Prefix)
		switch cat {
		case signature.Type:
			return fmt.Sprintf("Add a %s rule for SQL Server type %s: Postgres type template, prelude (if any) and sample values. %d lookup(s) from %s found no validated rule and fell into create_ddl.",
				g.SuggestedPack, strings.TrimPrefix(item, "type:"), g.Count, migs)
		case signature.Func:
			return fmt.Sprintf("Add a %s rule for %s(): a Postgres expression template plus guidance for edge cases. %d lookup(s) from %s missed.",
				g.SuggestedPack, strings.ToUpper(strings.TrimPrefix(item, "fn:")), g.Count, migs)
		case signature.Feature:
			return fmt.Sprintf("Add guidance for %s to %s with a short T-SQL → PostgreSQL example. %d lookup(s) from %s missed.",
				strings.TrimPrefix(item, "feature:"), g.SuggestedPack, g.Count, migs)
		case signature.Escalate:
			return fmt.Sprintf("Add a guardrail rule for %s to %s (escalate, with what the human should check). Seen in %s.", item, g.SuggestedPack, migs)
		}
		base := fmt.Sprintf("Add a validated %s rule for %s (guidance + a tested T-SQL → PostgreSQL example). %d lookup(s) from %s missed and prompted the lead.",
			g.SuggestedPack, item, g.Count, migs)
		// A model-drafted suggestion would be a gap_suggestion agent task; the deterministic text is
		// enough to act on, so the factory doesn't spend a task on it.
		return base
	}
}
