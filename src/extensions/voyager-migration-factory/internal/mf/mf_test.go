package mf

import (
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
)

func TestCheckPolicy(t *testing.T) {
	for _, bad := range []string{
		"connect with postgres://u:p@host/db",
		"Server=x;User Id=sa;Password=secret",
		"token mko_tkn_abc",
	} {
		if CheckPolicy(bad) == nil {
			t.Errorf("policy should block %q", bad)
		}
	}
	if err := CheckPolicy("[mf:rule sig=sqlserver:type:money v=1 scope=global] MONEY maps to numeric(19,4)"); err != nil {
		t.Errorf("rule text blocked: %v", err)
	}
}

func TestLatestPicksHighestVersion(t *testing.T) {
	hits := []Hit{
		{Marker: meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "2"}}, MemoryID: "b"},
		{Marker: meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "10"}}, MemoryID: "c"},
		{Marker: meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "1"}}, MemoryID: "a"},
	}
	h, v, ok := latest(hits)
	if !ok || v != 10 || h.MemoryID != "c" {
		t.Fatalf("latest: %v %d", h.MemoryID, v)
	}
	if _, _, ok := latest(nil); ok {
		t.Fatal("no hits → not ok")
	}
}
