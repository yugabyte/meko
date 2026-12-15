package answer

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/store"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
)

// A shared policy may point the provider key only at an ANTHROPIC_* variable.
func TestProviderKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	t.Setenv("MEKO_TOKEN", "test-token")
	for ref, want := range map[string]string{
		"env:ANTHROPIC_API_KEY": "test-key", "env:MEKO_TOKEN": "", "env:HOME": "", "test-key": "", "": "",
	} {
		if got := ProviderKey(ref); got != want {
			t.Errorf("ProviderKey(%q) = %q, want %q", ref, got, want)
		}
	}
}

// A model that fails at once isn't called again and again: the task waits out its backoff.
func TestFailingAnswererBacksOff(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := &tasks.Store{St: st}
	if _, err := ts.File(ctx, llm.Request{Prompt: "p"}, "k"); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Tasks: ts, inflight: map[string]int{}}
	calls := 0
	fail := func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		return llm.Response{}, errors.New("claude CLI: not found")
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		tk, err := ts.Next(ctx, "headless@h", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if tk != nil {
			r.inflight["headless"]++
			r.answer(ctx, tk, "headless", fail)
		}
	}
	if calls > 2 {
		t.Errorf("a failing model was called %d times in a second", calls)
	}
}
