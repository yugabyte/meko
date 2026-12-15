package meko

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestContract runs against live Meko in a throwaway datapack. It is skipped
// unless DB_MIGRATE_CONTRACT=1, and deletes the datapack when done.
func TestContract(t *testing.T) {
	if os.Getenv("DB_MIGRATE_CONTRACT") != "1" {
		t.Skip("set DB_MIGRATE_CONTRACT=1 to run live Meko contract tests")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	boot, err := c.ConversationCreate(ctx, "", "db-migrate bootstrap", "db-migrate-bootstrap", nil)
	if err != nil {
		t.Fatalf("bootstrap conversation: %v", err)
	}
	name := fmt.Sprintf("db-migrate/test/contract-%d", time.Now().Unix())
	pack, err := c.DatapackCreate(ctx, boot, name)
	if err != nil {
		t.Fatalf("datapack_create: %v", err)
	}
	t.Logf("datapack %s = %s", name, pack)
	defer func() {
		if err := c.DatapackDelete(context.Background(), boot, pack); err != nil {
			t.Errorf("cleanup datapack_delete: %v", err)
		}
	}()

	conv, err := c.ConversationCreate(ctx, pack, "contract test", "", nil)
	if err != nil {
		t.Fatalf("conversation_create: %v", err)
	}

	hash, err := c.ArtifactPut(ctx, pack, conv, "rule.json", "application/json", []byte(`{"pg":"numeric(19,4)"}`))
	if err != nil {
		t.Fatalf("artifact_put: %v", err)
	}
	got, err := c.ArtifactGet(ctx, pack, conv, hash)
	if err != nil || string(got) != `{"pg":"numeric(19,4)"}` {
		t.Fatalf("artifact round trip: %q %v", got, err)
	}

	// Write a family of near-identical pointer memories; each must be its own ADD.
	sigs := []string{"money", "smallmoney", "datetime", "datetime2", "smalldatetime", "datetimeoffset", "int", "bigint", "tinyint", "smallint"}
	ids := map[string]string{}
	for _, s := range sigs {
		m := Marker{Kind: "rule", Attrs: map[string]string{"sig": "sqlserver:type:" + s, "v": "1", "scope": "global", "art": "sha256:" + hash},
			Summary: "SQL Server " + s + " maps to a Postgres type"}
		id, event, stored, err := c.MemoryAdd(ctx, pack, conv, m.String(), nil)
		if err != nil {
			t.Fatalf("memory_add %s: %v", s, err)
		}
		if event != "ADD" {
			t.Errorf("memory_add %s: event %s (stored %q)", s, event, stored)
		}
		if stored != m.String() {
			t.Errorf("memory_add %s rewrote text:\n got %q\nwant %q", s, stored, m.String())
		}
		ids[s] = id
	}

	// Exact-signature recall through context_search alone.
	misses := 0
	for _, s := range sigs {
		r, err := c.ContextSearch(ctx, pack, conv, "[mf:rule sig=sqlserver:type:"+s+"]", 10)
		if err != nil {
			t.Fatalf("context_search: %v", err)
		}
		found := false
		for _, h := range r.Results.Memory {
			for _, m := range ParseMarkers(h.Memory) {
				if m.Attrs["sig"] == "sqlserver:type:"+s {
					found = true
				}
			}
		}
		if !found {
			misses++
			t.Logf("recall miss for %s (got %d memory hits)", s, len(r.Results.Memory))
		}
		if r.TokenSavings.TotalTokens == 0 {
			t.Logf("no token_savings reported for %s", s)
		}
	}
	if misses > 0 {
		t.Errorf("%d/%d exact signatures not recalled", misses, len(sigs))
	}

	// Update then promote: the KB chunk must carry the updated marker.
	upd := strings.Replace(Marker{Kind: "rule", Attrs: map[string]string{"sig": "sqlserver:type:money", "v": "1", "scope": "global", "art": "sha256:" + hash}}.String(), "scope=global", "scope=fleet", 1)
	if err := c.MemoryUpdate(ctx, pack, conv, ids["money"], upd); err != nil {
		t.Fatalf("memory_update: %v", err)
	}
	if err := c.MemoryPromote(ctx, pack, conv, []string{ids["money"]}); err != nil {
		t.Fatalf("memory_promote: %v", err)
	}
	found := func(hits []KBHit) bool {
		for _, h := range hits {
			for _, m := range ParseMarkers(h.ChunkText) {
				if m.Attrs["sig"] == "sqlserver:type:money" && m.Attrs["scope"] == "fleet" {
					return true
				}
			}
		}
		return false
	}
	var inCtx, inKB bool
	for wait := 0; wait < 12 && !(inCtx && inKB); wait++ {
		time.Sleep(5 * time.Second)
		r, err := c.ContextSearch(ctx, pack, conv, "[mf:rule sig=sqlserver:type:money]", 10)
		if err != nil {
			t.Fatal(err)
		}
		inCtx = found(r.Results.KnowledgeBase)
		kb, err := c.KnowledgebaseSearch(ctx, pack, conv, "[mf:rule sig=sqlserver:type:money]", 10)
		if err != nil {
			t.Fatal(err)
		}
		inKB = found(kb)
		t.Logf("after %ds: context_search kb=%v (%d hits) knowledgebase_search=%v (%d hits)", (wait+1)*5, inCtx, len(r.Results.KnowledgeBase), inKB, len(kb))
	}
	if !inKB {
		t.Errorf("promoted rule not found by knowledgebase_search")
	}
	if !inCtx {
		t.Logf("promoted rule not returned by context_search's knowledge_base bucket")
	}
}

// TestContractConversation checks the conversation calls behind the Meko
// trail against live Meko: a turn written with conversation_add_message reads
// back through conversation_get (used by `db-migrate log`), and whether
// conversation_create reuses a session id (EnsurePacks keeps its own record
// of each pack's operations log either way).
func TestContractConversation(t *testing.T) {
	if os.Getenv("DB_MIGRATE_CONTRACT") != "1" {
		t.Skip("set DB_MIGRATE_CONTRACT=1 to run live Meko contract tests")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	boot, err := c.ConversationCreate(ctx, "", "db-migrate bootstrap", "db-migrate-bootstrap", nil)
	if err != nil {
		t.Fatalf("bootstrap conversation: %v", err)
	}
	name := fmt.Sprintf("db-migrate/test/conversation-%d", time.Now().Unix())
	pack, err := c.DatapackCreate(ctx, boot, name)
	if err != nil {
		t.Fatalf("datapack_create: %v", err)
	}
	defer func() {
		if err := c.DatapackDelete(context.Background(), boot, pack); err != nil {
			t.Errorf("cleanup datapack_delete: %v", err)
		}
	}()

	session := "db-migrate-contract-" + pack
	conv, err := c.ConversationCreate(ctx, pack, "Migrate Bookstore (SQL Server) → PostgreSQL · retail/bookstore", session,
		map[string]any{"fleet": "retail", "source_database": "Bookstore"})
	if err != nil {
		t.Fatalf("conversation_create: %v", err)
	}
	again, err := c.ConversationCreate(ctx, pack, "same session", session, nil)
	if err != nil {
		t.Fatalf("conversation_create (same session): %v", err)
	}
	t.Logf("conversation_create with a repeated session_id returns the same conversation: %v", again == conv)

	turn := Turn{Input: "[retail/bookstore · Bookstore] Submitted · by contract\nQueue this exported database.", Output: "Queued.",
		Reasoning: "contract test", Plan: []string{"Assess", "Plan"}, Metadata: map[string]any{"kind": "submitted", "fleet": "retail"}}
	if _, err := c.AddMessage(ctx, pack, conv, turn); err != nil {
		t.Fatalf("conversation_add_message: %v", err)
	}
	// Turns are readable after a short ingestion delay.
	var got *Conversation
	start := time.Now()
	for {
		got, err = c.ConversationGet(ctx, pack, conv)
		if err != nil {
			t.Fatalf("conversation_get: %v", err)
		}
		if len(got.Turns) > 0 || time.Since(start) > 2*time.Minute {
			break
		}
		time.Sleep(3 * time.Second)
	}
	t.Logf("turn readable after %s", time.Since(start).Round(time.Second))
	if got.Title != "Migrate Bookstore (SQL Server) → PostgreSQL · retail/bookstore" {
		t.Errorf("title %q", got.Title)
	}
	if len(got.Turns) != 1 {
		t.Fatalf("got %d turns, want 1", len(got.Turns))
	}
	g := got.Turns[0]
	if g.Input != turn.Input || g.Output != turn.Output || g.Reasoning != turn.Reasoning {
		t.Errorf("turn text did not round trip: %+v", g)
	}
	if g.Metadata["kind"] != "submitted" || g.At.IsZero() {
		t.Errorf("turn metadata %v, time %v", g.Metadata, g.At)
	}
	t.Logf("conversation metadata %v; plan %v", got.Metadata, g.Plan)
}
