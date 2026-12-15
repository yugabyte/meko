package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/meko/internal/store"
)

// A word match past the distance cutoff is kept only once the reranker has scored it.
func TestKeptKB(t *testing.T) {
	score := 0.8
	res := []KBResult{
		{ID: "near", Distance: 0.3, MatchType: "semantic"},
		{ID: "far-semantic", Distance: 0.9, MatchType: "semantic", RerankScore: &score},
		{ID: "far-keyword-reranked", Distance: 0.9, MatchType: "keyword", RerankScore: &score},
		{ID: "far-hybrid-reranked", Distance: 0.65, MatchType: "hybrid", RerankScore: &score},
		{ID: "far-keyword-unranked", Distance: 0.9, MatchType: "keyword"},
	}
	kept := keptKB(res, 0.6)
	got := make([]string, 0, len(kept))
	for _, k := range kept {
		got = append(got, k.ID)
	}
	if want := "near far-keyword-reranked far-hybrid-reranked"; strings.Join(got, " ") != want {
		t.Errorf("kept %v, want %s", got, want)
	}
}

// Every search checks its filters itself, before anything else, so a caller that skips the
// tools' check (REST, the web UI, a test) still gets a bad request rather than a wrong answer.
func TestSearchesCheckFilters(t *testing.T) {
	s := &Service{} // nothing else is reached
	ctx := context.Background()
	for _, f := range []store.Filter{{"n": map[string]any{"eq": map[string]any{"gt": 1.0}}},
		{"created_at": map[string]any{"gte": "yesterday"}}} {
		_, err := s.ContextSearch(ctx, ContextSearch{DatapackID: "a", Query: "q", Filters: f})
		if !errors.Is(err, ErrBadRequest) {
			t.Errorf("ContextSearch %v: %v", f, err)
		}
		if _, err := s.SearchMemories(ctx, Search{DatapackID: "a", Query: "q", Filters: f}); !errors.Is(err, ErrBadRequest) {
			t.Errorf("SearchMemories %v: %v", f, err)
		}
		if _, err := s.SearchConversationsWhere(ctx, "a", "", "q", f); !errors.Is(err, ErrBadRequest) {
			t.Errorf("SearchConversationsWhere %v: %v", f, err)
		}
	}
}
