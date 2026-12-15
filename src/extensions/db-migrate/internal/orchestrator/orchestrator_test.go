package orchestrator

import (
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
)

func ids(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestOrderSimpleFirst(t *testing.T) {
	c := []Candidate{
		{ID: "hard1", Class: "hard"},
		{ID: "med-long", Class: "medium", EstDuration: 9},
		{ID: "easy", Class: "easy"},
		{ID: "med-short", Class: "medium", EstDuration: 1},
		{ID: "med-prio", Class: "medium", EstDuration: 20, Priority: 5},
	}
	Order(c, runctx.Default().Ordering)
	want := []string{"easy", "med-prio", "med-short", "med-long", "hard1"}
	for i, w := range want {
		if c[i].ID != w {
			t.Fatalf("order %v, want %v", ids(c), want)
		}
	}
}

func TestAdmitRespectsBudgetAndHardRules(t *testing.T) {
	cc := runctx.Default().Concurrency // 8 slots; easy 1, medium 2, hard 4; reserve 25% (2)
	ord := runctx.Default().Ordering
	cands := []Candidate{
		{ID: "e1", Class: "easy"}, {ID: "e2", Class: "easy"},
		{ID: "m1", Class: "medium"}, {ID: "m2", Class: "medium"},
		{ID: "h1", Class: "hard"},
	}
	got := Admit(cands, cc, ord, 0, 0, 0)
	// Hard waits while easier work is queued; non-hard may use 8-2=6 pods.
	if len(got) != 4 || got[0].ID != "e1" || got[3].ID != "m2" {
		t.Fatalf("admitted %v", ids(got))
	}
	// Once only hard remains it starts, even though it needs 4 pods.
	got = Admit([]Candidate{{ID: "h1", Class: "hard"}}, cc, ord, 0, 0, 0)
	if len(got) != 1 {
		t.Fatalf("hard should start when the easy queue is empty: %v", ids(got))
	}
	// Never exceeds the budget.
	got = Admit([]Candidate{{ID: "h1", Class: "hard"}}, cc, ord, 6, 0, 3)
	if len(got) != 0 {
		t.Fatalf("hard must not exceed the budget: %v", ids(got))
	}
}

func TestAdmitHardNotBlockedByNonHardThatNeverFits(t *testing.T) {
	cc := runctx.Default().Concurrency
	cc.Mode, cc.WorkerSlots = "worker_slots", 2 // reserve 1: a medium (2 pods) never fits beside it
	ord := runctx.Default().Ordering
	got := Admit([]Candidate{{ID: "m1", Class: "medium"}, {ID: "h1", Class: "hard"}}, cc, ord, 0, 0, 0)
	if len(got) != 1 || got[0].ID != "h1" {
		t.Fatalf("the hard migration should start: %v", ids(got))
	}
}

func TestAdmitMaxParallelAndAging(t *testing.T) {
	cc := runctx.Default().Concurrency
	cc.MaxParallel = 2
	ord := runctx.Default().Ordering
	got := Admit([]Candidate{{ID: "a", Class: "easy"}, {ID: "b", Class: "easy"}, {ID: "c", Class: "easy"}}, cc, ord, 0, 0, 0)
	if len(got) != 2 {
		t.Fatalf("max_parallel_migrations ignored: %v", ids(got))
	}
	ord.HardMaxWaitMinutes = 10
	got = Admit([]Candidate{{ID: "e", Class: "easy"}, {ID: "old", Class: "hard", WaitedMin: 30}}, runctx.Default().Concurrency, ord, 0, 0, 0)
	if len(got) != 2 {
		t.Fatalf("an aged hard migration should start alongside easy ones: %v", ids(got))
	}
}

func TestBudgetChangeChangesSlots(t *testing.T) {
	cc := runctx.Default().Concurrency
	cands := []Candidate{{ID: "a", Class: "medium"}, {ID: "b", Class: "medium"}, {ID: "c", Class: "medium"}, {ID: "d", Class: "medium"}}
	if n := len(Admit(cands, cc, runctx.Default().Ordering, 0, 0, 0)); n != 4 {
		t.Fatalf("8 slots should admit 4 mediums, got %d", n)
	}
	cc.WorkerSlots = 4
	if n := len(Admit(cands, cc, runctx.Default().Ordering, 0, 0, 0)); n != 2 {
		t.Fatalf("4 slots should admit 2 mediums, got %d", n)
	}
}

func TestPipelineStopAfter(t *testing.T) {
	p := runctx.Pipeline{StopAfter: "plan"}
	if p.Stops("assess") || !p.Stops("plan") || !p.Stops("translate") {
		t.Fatal("stop_after plan: assess continues, plan and later stop")
	}
	if (runctx.Pipeline{}).Stops("verify") {
		t.Fatal("no stop_after runs everything")
	}
	for status, n := range next {
		if RetryStatus[n.stage] != status {
			t.Errorf("retry of a failed %s should resume from %s, got %s", n.stage, status, RetryStatus[n.stage])
		}
		if resume[n.running] != status {
			t.Errorf("a restart during %s should resume from %s", n.running, status)
		}
	}
}
