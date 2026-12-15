package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestConversations(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	c, created, err := s.CreateConversation(ctx, Conversation{ID: "c1", DatapackID: "a", AgentID: "ag", SessionID: "s",
		Title: "First", Metadata: map[string]any{"k": "v"}})
	if err != nil || !created || c.Title != "First" || c.Metadata["k"] != "v" || c.MessageCount != 0 {
		t.Fatalf("create: %+v %v %v", c, created, err)
	}
	// The same id again in the datapack is the same conversation, owner and all.
	again, created, err := s.CreateConversation(ctx, Conversation{ID: "c1", DatapackID: "a", AgentID: "other",
		Title: "Second"})
	if err != nil || created || again.AgentID != "ag" || again.Title != "First" {
		t.Fatalf("create again: %+v %v %v", again, created, err)
	}
	// Another datapack, or none, has its own.
	for _, dp := range []string{"b", ""} {
		if _, made, cerr := s.CreateConversation(ctx, Conversation{ID: "c1", DatapackID: dp, AgentID: "ag",
			Title: "t"}); cerr != nil || !made {
			t.Errorf("datapack %q: %v %v", dp, made, cerr)
		}
	}
	if _, made, _ := s.CreateConversation(ctx, Conversation{ID: "c1", AgentID: "ag", Title: "t"}); made {
		t.Error("a second conversation c1 in no datapack")
	}
	_, _, err = s.CreateConversation(ctx, Conversation{ID: "x", DatapackID: "nope", AgentID: "ag", Title: "t"})
	if !errors.Is(err, ErrNoDatapack) {
		t.Errorf("unknown datapack: %v", err)
	}

	m, created, err := s.AddMessage(ctx, "a", Message{ID: "m1", ConversationID: "c1", Input: "in", Output: "out",
		Plan: []string{"step"}}, []string{"in out"})
	if err != nil || !created || m.CreatedAt.IsZero() {
		t.Fatalf("add message: %+v %v %v", m, created, err)
	}
	dup, created, err := s.AddMessage(ctx, "a", Message{ID: "m1", ConversationID: "c1", Input: "changed"}, nil)
	if err != nil || created || dup.Input != "in" {
		t.Errorf("a repeated message: %+v %v %v", dup, created, err)
	}
	if _, _, err = s.AddMessage(ctx, "b", Message{ID: "m2", ConversationID: "nope"}, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("message to a missing conversation: %v", err)
	}
	if _, _, err = s.AddMessage(ctx, "a", Message{ID: "m2", ConversationID: "c1", Input: "second"}, nil); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Messages(ctx, "a", "c1", 10, 0)
	if err != nil || len(msgs) != 2 || msgs[0].ID != "m1" || msgs[0].Plan[0] != "step" || msgs[1].ID != "m2" {
		t.Fatalf("messages: %+v %v", msgs, err)
	}
	if msgs, _ := s.Messages(ctx, "a", "c1", 1, 1); len(msgs) != 1 || msgs[0].ID != "m2" {
		t.Errorf("a page of messages: %+v", msgs)
	}
	if c, _ := s.GetConversation(ctx, "a", "c1"); c.MessageCount != 2 {
		t.Errorf("message count %d", c.MessageCount)
	}

	title := "Renamed"
	if u, uerr := s.UpdateConversation(ctx, "a", "c1", &title, nil); uerr != nil || u.Title != "Renamed" ||
		u.Metadata["k"] != "v" {
		t.Errorf("update: %+v %v", u, uerr)
	}
	if _, err = s.UpdateConversation(ctx, "b", "nope", &title, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("update of a missing conversation: %v", err)
	}
	list, more, err := s.ListConversations(ctx, "a", "", 10, 0)
	if err != nil || more || len(list) != 1 || list[0].ID != "c1" {
		t.Errorf("list: %+v %v %v", list, more, err)
	}
	if list, _, _ := s.ListConversations(ctx, "a", "other", 10, 0); len(list) != 0 {
		t.Errorf("list by another agent: %+v", list)
	}
	if err := s.DeleteConversation(ctx, "a", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetConversation(ctx, "a", "c1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: %v", err)
	}
	if err := s.DeleteConversation(ctx, "a", "c1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	if _, err := s.GetConversation(ctx, "", "c1"); err != nil {
		t.Errorf("the conversation in no datapack went too: %v", err)
	}
}

func TestChunkSearch(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	for _, c := range []struct{ dp, id string }{{"a", "c1"}, {"a", "c2"}, {"b", "c3"}, {"", "c4"}} {
		conv := Conversation{ID: c.id, DatapackID: c.dp, AgentID: "ag", Title: "t"}
		if _, _, err := s.CreateConversation(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	add := func(dp, conv, id string, chunks ...string) {
		if _, _, err := s.AddMessage(ctx, dp, Message{ID: id, ConversationID: conv}, chunks); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "c1", "m1", "near", "far")
	add("a", "c2", "m2", "own conversation")
	add("b", "c3", "m3", "other datapack")
	add("", "c4", "m4", "no datapack")
	pending, err := s.PendingChunks(ctx, 100)
	if err != nil || len(pending) != 5 {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	vecs := map[string][]float32{"near": unit(1, 0.1, 0), "far": unit(0, 1, 0), "own conversation": unit(1, 0, 0),
		"other datapack": unit(1, 0, 0), "no datapack": unit(1, 0, 0)}
	ids := make([]int64, 0, len(pending))
	vs := make([][]float32, 0, len(pending))
	for _, c := range pending {
		ids, vs = append(ids, c.Rowid), append(vs, vecs[c.Text])
	}
	if err = s.PutChunkVectors(ctx, ids, vs); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingChunks(ctx, 100); len(p) != 0 {
		t.Errorf("still pending: %+v (the chunk in no datapack is dropped)", p)
	}
	hits, err := s.SearchChunks(ctx, "a", unit(1, 0, 0), 10, "c2")
	if err != nil || len(hits) != 2 || hits[0].Text != "near" || hits[0].MessageID != "m1" || hits[1].Text != "far" {
		t.Fatalf("hits: %+v %v", hits, err)
	}
	if hits[0].Distance > 0.01 || hits[1].Distance < 0.99 {
		t.Errorf("distances %f %f", hits[0].Distance, hits[1].Distance)
	}
	if hits, _ := s.SearchChunks(ctx, "a", unit(1, 0, 0), 10, ""); len(hits) != 3 {
		t.Errorf("excluding nothing: %d hits", len(hits))
	}
	if err := s.DeleteConversation(ctx, "a", "c1"); err != nil {
		t.Fatal(err)
	}
	if hits, _ := s.SearchChunks(ctx, "a", unit(1, 0, 0), 10, ""); len(hits) != 1 || hits[0].ConversationID != "c2" {
		t.Errorf("after deleting c1: %+v", hits)
	}
	var n int
	if err := s.r.QueryRow("SELECT count(*) FROM message_chunks_vec").Scan(&n); err != nil || n != 2 {
		t.Errorf("%d chunk vectors left, want 2: %v", n, err)
	}
}

func TestConversationSearchOptOut(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	if out, err := s.ConversationSearchOptOut(ctx, "a"); err != nil || out {
		t.Fatalf("default: %v %v", out, err)
	}
	if err := s.SetConversationSearchOptOut(ctx, "a", true); err != nil {
		t.Fatal(err)
	}
	if out, _ := s.ConversationSearchOptOut(ctx, "a"); !out {
		t.Error("not opted out")
	}
	if err := s.SetConversationSearchOptOut(ctx, "nope", true); !errors.Is(err, ErrNoDatapack) {
		t.Errorf("unknown datapack: %v", err)
	}

	// A turn that arrived before the opt-out, still waiting for its vector, isn't made searchable.
	if err := s.SetConversationSearchOptOut(ctx, "a", false); err != nil {
		t.Fatal(err)
	}
	c1 := Conversation{ID: "c1", DatapackID: "a", AgentID: "ag", Title: "t"}
	if _, _, err := s.CreateConversation(ctx, c1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddMessage(ctx, "a", Message{ID: "m1", ConversationID: "c1"}, []string{"waiting"}); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PendingChunks(ctx, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	if err = s.SetConversationSearchOptOut(ctx, "a", true); err != nil {
		t.Fatal(err)
	}
	if err = s.PutChunkVectors(ctx, []int64{pending[0].Rowid}, [][]float32{unit(1, 0, 0)}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := s.SearchChunks(ctx, "a", unit(1, 0, 0), 10, ""); len(hits) != 0 {
		t.Errorf("a turn embedded after the opt-out: %+v", hits)
	}
	if p, _ := s.PendingChunks(ctx, 10); len(p) != 0 {
		t.Errorf("still pending: %+v", p)
	}
}

// A vector embedded for a chunk deleted meanwhile never lands on a newer chunk: rowids aren't reused.
func TestChunkRowidsAreNotReused(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	for _, id := range []string{"c1", "c2"} {
		c := Conversation{ID: id, DatapackID: "a", AgentID: "ag", Title: "t"}
		if _, _, err := s.CreateConversation(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.AddMessage(ctx, "a", Message{ID: "m1", ConversationID: "c1"}, []string{"old"}); err != nil {
		t.Fatal(err)
	}
	old, err := s.PendingChunks(ctx, 10)
	if err != nil || len(old) != 1 {
		t.Fatalf("pending: %+v %v", old, err)
	}
	if err = s.DeleteConversation(ctx, "a", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.AddMessage(ctx, "a", Message{ID: "m2", ConversationID: "c2"}, []string{"new"}); err != nil {
		t.Fatal(err)
	}
	if err = s.PutChunkVectors(ctx, []int64{old[0].Rowid}, [][]float32{unit(1, 0, 0)}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingChunks(ctx, 10); len(p) != 1 || p[0].Text != "new" || p[0].Rowid == old[0].Rowid {
		t.Errorf("the new chunk took the deleted one's vector or rowid: %+v (old %d)", p, old[0].Rowid)
	}
}

func TestLatestMessages(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	c1 := Conversation{ID: "c1", DatapackID: "a", AgentID: "ag", Title: "t"}
	if _, _, err := s.CreateConversation(ctx, c1); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if _, _, err := s.AddMessage(ctx, "a", Message{ID: fmt.Sprint("m", i), ConversationID: "c1"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(limit, offset int) string {
		msgs, err := s.LatestMessages(ctx, "a", "c1", limit, offset)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(msgs))
		for _, m := range msgs {
			out = append(out, m.ID)
		}
		return strings.Join(out, " ")
	}
	if got := ids(2, 0); got != "m4 m5" {
		t.Errorf("newest two: %s", got)
	}
	if got := ids(2, 2); got != "m2 m3" {
		t.Errorf("the two before them: %s", got)
	}
}

// A filter keeps the chunks of the conversations whose metadata, columns or local user match, and
// runs before the vector ranking, so a match comes back however many nearer chunks it drops.
func TestChunkSearchFiltered(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	convs := []Conversation{
		{ID: "c1", DatapackID: "a", AgentID: "ag", Title: "t", Metadata: map[string]any{"end_user_id": "alice", "n": 1}},
		{ID: "c2", DatapackID: "a", AgentID: "ag", Title: "t", Metadata: map[string]any{"end_user_id": "bob", "n": 2}},
		{ID: "c3", DatapackID: "a", AgentID: "other", Title: "t"},
	}
	for _, c := range convs {
		if _, _, err := s.CreateConversation(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	// Bob's chunks are all nearer the query than Alice's one, more of them than any candidate count a
	// scan would take for one result.
	for i := range 50 {
		if _, _, err := s.AddMessage(ctx, "a", Message{ID: fmt.Sprintf("b%d", i), ConversationID: "c2"},
			[]string{fmt.Sprintf("bob %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []struct{ conv, id, text string }{{"c1", "a1", "alice"}, {"c3", "o1", "other"}} {
		if _, _, err := s.AddMessage(ctx, "a", Message{ID: m.id, ConversationID: m.conv}, []string{m.text}); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := s.PendingChunks(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(pending))
	vs := make([][]float32, 0, len(pending))
	for _, c := range pending {
		v := unit(1, 0.01, 0)
		if c.Text == "alice" || c.Text == "other" {
			v = unit(1, 0.5, 0)
		}
		ids, vs = append(ids, c.Rowid), append(vs, v)
	}
	if err = s.PutChunkVectors(ctx, ids, vs); err != nil {
		t.Fatal(err)
	}
	search := func(f Filter) []string {
		t.Helper()
		hits, serr := s.SearchChunksWhere(ctx, "a", unit(1, 0, 0), 2, "", f, "me")
		if serr != nil {
			t.Fatalf("%v: %v", f, serr)
		}
		texts := make([]string, 0, len(hits))
		for _, h := range hits {
			texts = append(texts, h.Text)
		}
		return texts
	}
	if got := search(Filter{"end_user_id": "alice"}); len(got) != 1 || got[0] != "alice" {
		t.Errorf("alice's: %v", got)
	}
	hits, err := s.SearchChunksWhere(ctx, "a", unit(1, 0, 0), 1, "", Filter{"end_user_id": "alice"}, "me")
	if err != nil || len(hits) != 1 || hits[0].ConversationID != "c1" || hits[0].MessageID == "" {
		t.Errorf("alice's, top 1: %+v, %v", hits, err)
	} else if want := 1 - float64(unit(1, 0.5, 0)[0]); math.Abs(hits[0].Distance-want) > 0.001 {
		t.Errorf("distance %f, want the exact %f", hits[0].Distance, want)
	}
	excluded, err := s.SearchChunksWhere(ctx, "a", unit(1, 0, 0), 2, "c1", Filter{"end_user_id": "alice"}, "me")
	if err != nil || len(excluded) != 0 {
		t.Errorf("the excluded conversation: %+v, %v", excluded, err)
	}
	if got, _ := s.SearchChunksWhere(ctx, "b", unit(1, 0, 0), 2, "", Filter{"end_user_id": "alice"}, "me"); len(got) != 0 {
		t.Errorf("another datapack: %+v", got)
	}
	if got := search(Filter{"n": map[string]any{"gte": 2}}); len(got) != 2 || got[0][:3] != "bob" {
		t.Errorf("n >= 2: %v", got)
	}
	if got := search(Filter{"agent_id": "other"}); len(got) != 1 || got[0] != "other" {
		t.Errorf("by agent: %v", got)
	}
	if got := search(Filter{"user_id": "me", "end_user_id": "alice"}); len(got) != 1 {
		t.Errorf("the local user: %v", got)
	}
	if got := search(Filter{"user_id": "someone else"}); len(got) != 0 {
		t.Errorf("another user: %v", got)
	}
	alicesOrOthers := Filter{"OR": []any{map[string]any{"end_user_id": "alice"}, map[string]any{"agent_id": "other"}}}
	if got := search(alicesOrOthers); len(got) != 2 {
		t.Errorf("OR: %v", got)
	}
	if got := search(nil); len(got) != 2 || got[0][:3] != "bob" {
		t.Errorf("no filter: %v", got)
	}
	bad := Filter{"n": map[string]any{"near": 1}}
	if _, err := s.SearchChunksWhere(ctx, "a", unit(1, 0, 0), 2, "", bad, "me"); !errors.Is(err, ErrBadFilter) {
		t.Errorf("a bad filter: %v", err)
	}
}

func TestCheckFilter(t *testing.T) {
	for _, f := range []Filter{nil, {"k": "v"}, {"k": []any{"a", 1.0}}, {"n": map[string]any{"gt": 1.0}},
		{"AND": []any{map[string]any{"k": "v"}}, "NOT": []any{map[string]any{"k": nil}}}} {
		if err := CheckFilter(f); err != nil {
			t.Errorf("%v: %v", f, err)
		}
	}
	for _, f := range []Filter{{"n": map[string]any{"near": 1.0}}, {"n": map[string]any{"gt": 1.0, "lt": 2.0}},
		{"AND": "x"}, {"AND": []any{"x"}}, {"OR": []any{}, "$or": []any{}}, {"n": map[string]any{"gt": []any{1.0}}},
		{"k": []any{map[string]any{}}}, {"n": map[string]any{"in": "x"}},
		// eq takes a value, not another operator or a list.
		{"n": map[string]any{"eq": map[string]any{"gt": 1.0}}}, {"n": map[string]any{"eq": []any{1.0, 2.0}}},
		// A time takes an RFC 3339 time or a date.
		{"created_at": map[string]any{"gte": "yesterday"}}, {"updated_at": 1.0},
		// Nor does eq on a time take an operator or a list.
		{"created_at": map[string]any{"eq": map[string]any{"gt": "2026-12-12"}}},
		{"updatedAt": map[string]any{"eq": []any{"2026-12-12", "2026-12-13"}}}} {
		if err := CheckFilter(f); err == nil {
			t.Errorf("%v was accepted", f)
		}
	}
}

// A conversation's created_at and updated_at filter as times, as a memory's do (TestTimeFilters).
func TestChunkSearchTimeFilters(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	for id, at := range map[string]string{ // created_at; updated_at is a day later
		"early": "2026-12-12T09:00:00Z",
		"half":  "2026-12-12T10:00:00.5Z",
		"late":  "2026-12-12T22:30:00-05:00", // 2026-12-13T03:30:00Z
	} {
		c := Conversation{ID: id, DatapackID: "a", AgentID: "ag", Title: "t"}
		if _, _, err := s.CreateConversation(ctx, c); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AddMessage(ctx, "a", Message{ID: "m", ConversationID: id}, []string{id}); err != nil {
			t.Fatal(err)
		}
		ts, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.w.ExecContext(ctx, "UPDATE conversations SET created_at = ?, updated_at = ? WHERE id = ?",
			ts.UTC().Format(timeLayout), ts.Add(24*time.Hour).UTC().Format(timeLayout), id); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := s.PendingChunks(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(pending))
	vs := make([][]float32, 0, len(pending))
	for _, c := range pending {
		ids, vs = append(ids, c.Rowid), append(vs, unit(1, 0, 0))
	}
	if err = s.PutChunkVectors(ctx, ids, vs); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		f    Filter
		want string
	}{
		{Filter{"created_at": "2026-12-12T10:00:00.500Z"}, "half"}, // a reply's milliseconds
		{Filter{"created_at": "2026-12-12T04:00:00-05:00"}, "early"},
		{Filter{"created_at": map[string]any{"gte": "2026-12-12T10:00:00Z"}}, "half,late"},
		{Filter{"created_at": map[string]any{"lte": "2026-12-12T10:00:00Z"}}, "early,half"},
		{Filter{"created_at": "2026-12-12"}, "early,half"},
		{Filter{"updated_at": "2026-12-14"}, "late"},
		{Filter{"updatedAt": map[string]any{"lt": "2026-12-13"}}, ""},
	} {
		hits, serr := s.SearchChunksWhere(ctx, "a", unit(1, 0, 0), 10, "", c.f, "me")
		if serr != nil {
			t.Errorf("%v: %v", c.f, serr)
			continue
		}
		got := make([]string, 0, len(hits))
		for _, h := range hits {
			got = append(got, h.ConversationID)
		}
		slices.Sort(got)
		if g := strings.Join(got, ","); g != c.want {
			t.Errorf("%v: %s, want %s", c.f, g, c.want)
		}
	}
}
