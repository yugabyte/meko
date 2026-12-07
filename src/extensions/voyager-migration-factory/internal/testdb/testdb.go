// Package testdb opens a throwaway factory database (SQLite in a temp folder) for tests.
package testdb

import (
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/config"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/store"
)

// Open returns a config whose home is a temp folder, the factory store in it, and its rule index.
func Open(t *testing.T) (config.Config, *store.Store, *store.RuleDB) {
	t.Helper()
	cfg := config.Config{Home: t.TempDir()}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return cfg, st, st.Rules()
}
