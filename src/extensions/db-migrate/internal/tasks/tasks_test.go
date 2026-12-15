package tasks

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/store"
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

// A task given back unanswered waits out a backoff before it can be claimed again, counts the
// attempt, and fails after MaxAttempts. The stage that asked for it is told once; asked again
// (the migration retried), it files a new task.
func TestReleaseBacksOffThenFails(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Store{St: st}
	req := llm.Request{Purpose: "p", Prompt: "p"}
	if _, err := s.Resolve(ctx, req, "k"); err != llm.ErrPending {
		t.Fatalf("first resolve: %v", err)
	}
	claimed, err := s.Next(ctx, "headless@h", nil, 0)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if err := s.Release(ctx, claimed.ID, "headless@h", "claude CLI: not found"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, claimed.ID)
	if got.Status != Open || got.Attempts != 1 || got.LeaseUntil == nil || time.Until(*got.LeaseUntil) < 5*time.Second || time.Until(*got.LeaseUntil) > 11*time.Second {
		t.Fatalf("after one release: %s, %d attempts, lease until %v", got.Status, got.Attempts, got.LeaseUntil)
	}
	if again, err := s.Next(ctx, "headless@h", nil, 0); err != nil || again != nil {
		t.Fatalf("claimed during its backoff: %v %v", again, err)
	}
	// The backoff doubles, and is at most 5 minutes.
	for i := 2; i <= MaxAttempts; i++ {
		if _, err := st.DB.Exec(ctx, "update agent_tasks set lease_until=null where id=$1", claimed.ID); err != nil {
			t.Fatal(err)
		}
		c, err := s.Next(ctx, "headless@h", nil, 0)
		if err != nil || c == nil {
			t.Fatalf("attempt %d: claim %v %v", i, c, err)
		}
		if err := s.Release(ctx, c.ID, "headless@h", "claude CLI: not found"); err != nil {
			t.Fatal(err)
		}
		got, _ = s.Get(ctx, c.ID)
		if i < MaxAttempts {
			want := min(backoffBase<<(i-1), backoffMax)
			if d := time.Until(*got.LeaseUntil); d > want+time.Second || d < want-5*time.Second {
				t.Errorf("attempt %d: backoff %v, want %v", i, d, want)
			}
		}
	}
	if got.Status != Failed || got.Attempts != MaxAttempts || got.Error != "claude CLI: not found" {
		t.Fatalf("after %d releases: %s, %d attempts, %q", MaxAttempts, got.Status, got.Attempts, got.Error)
	}
	if _, err := s.Resolve(ctx, req, "k"); err == nil || err == llm.ErrPending {
		t.Fatalf("resolve of a failed task: %v, want its error", err)
	}
	if _, err := s.Resolve(ctx, req, "k"); err != llm.ErrPending {
		t.Fatalf("resolve again: %v, want a new task", err)
	}
	all, _ := s.List(ctx, "", "", 0)
	if len(all) != 2 || all[0].Status != Open || all[1].Status != Failed {
		t.Errorf("tasks after retry: %d", len(all))
	}
}

// Two stages asking for the same answer at once file one task.
func TestFileOncePerKey(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Store{St: st}
	if id, err := s.File(ctx, llm.Request{Prompt: "p"}, "k"); err != nil || id == 0 {
		t.Fatalf("first file: %d %v", id, err)
	}
	if id, err := s.File(ctx, llm.Request{Prompt: "p"}, "k"); err != nil || id != 0 {
		t.Fatalf("second file: %d %v, want 0", id, err)
	}
}

// An answer lands only on a task still open, or claimed by the one answering.
func TestAnswerChecksStatusAndOwner(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Store{St: st}
	if _, err := s.File(ctx, llm.Request{Kind: llm.KindNarrative, Prompt: "p", MigrationID: "f/m"}, "k"); err != nil {
		t.Fatal(err)
	}
	c, err := s.Next(ctx, "headless@h", nil, 0)
	if err != nil || c == nil {
		t.Fatalf("claim: %v %v", c, err)
	}
	if err := s.Answer(ctx, c.ID, Answer{Text: "x", By: "session", Owner: "agent:other"}); err == nil {
		t.Error("answered a task claimed by another owner")
	}
	s.CancelFor(ctx, "f/m")
	if err := s.Answer(ctx, c.ID, Answer{Text: "x", By: "headless", Owner: "headless@h"}); err == nil {
		t.Error("answered a cancelled task")
	}
	if got, _ := s.Get(ctx, c.ID); got.Status != Cancelled {
		t.Errorf("status %s, want cancelled", got.Status)
	}
}
