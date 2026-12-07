package tasks

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/llm"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/store"
)

// A server stopped mid-answer leaves its answerers' claims; the next start hands them back at
// once, and leaves another owner's alone.
func TestReleaseOwned(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Store{St: st}
	for _, p := range []string{"a", "b"} {
		if _, err := s.File(ctx, llm.Request{Purpose: p, Prompt: p}, p); err != nil {
			t.Fatal(err)
		}
	}
	mine, err := s.Next(ctx, "headless@h", nil, 0)
	if err != nil || mine == nil {
		t.Fatalf("claim: %v %v", mine, err)
	}
	other, err := s.Next(ctx, "agent:someone", nil, 0)
	if err != nil || other == nil {
		t.Fatalf("claim: %v %v", other, err)
	}
	if err := s.ReleaseOwned(ctx, "headless@h", "provider@h"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, mine.ID); got.Status != Open || got.LeaseOwner != "" {
		t.Errorf("headless@h's claim: %s %q, want open", got.Status, got.LeaseOwner)
	}
	if got, _ := s.Get(ctx, other.ID); got.Status != Claimed {
		t.Errorf("another owner's claim: %s, want claimed", got.Status)
	}
}
