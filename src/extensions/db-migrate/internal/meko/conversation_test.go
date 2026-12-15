package meko

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// TestConversationGetLive parses conversation_get as Meko returns it: the
// tool result wrapped in {"result": "<json>"}, metadata echoed back as the
// JSON string DB Migrate sent, and messages paged by offset.
func TestConversationGetLive(t *testing.T) {
	var offsets []float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal(b, &req)
		if req.Params.Name != "conversation_get" || req.Params.Arguments["include_messages"] != true {
			t.Errorf("unexpected call %s %v", req.Params.Name, req.Params.Arguments)
		}
		off := req.Params.Arguments["offset"].(float64)
		offsets = append(offsets, off)
		msgs := []map[string]any{}
		n := 100
		if off > 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			msgs = append(msgs, map[string]any{"input": "in", "output": "out", "plan": []string{"a", "b"},
				"metadata": `{"stage":"assess"}`, "created_at": "2026-10-07 14:02:03.004000+00:00"})
		}
		inner, _ := json.Marshal(map[string]any{"title": "Migrate Bookstore", "metadata": `{"fleet":"retail"}`,
			"message_count": 101, "messages": msgs})
		text, _ := json.Marshal(map[string]string{"result": string(inner)})
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}}})
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, AgentID: AgentID, HTTP: srv.Client()}
	conv, err := c.ConversationGet(context.Background(), "pack", "conv")
	if err != nil {
		t.Fatal(err)
	}
	if len(offsets) != 2 || offsets[1] != 100 {
		t.Fatalf("offsets %v, want [0 100]", offsets)
	}
	if conv.Title != "Migrate Bookstore" || conv.Metadata["fleet"] != "retail" || len(conv.Turns) != 101 {
		t.Fatalf("got title %q meta %v turns %d", conv.Title, conv.Metadata, len(conv.Turns))
	}
	t0 := conv.Turns[0]
	if t0.Metadata["stage"] != "assess" || len(t0.Plan) != 2 || t0.At.IsZero() || t0.At.Minute() != 2 {
		t.Fatalf("turn %+v", t0)
	}
}

func TestFakeConversationGet(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "meko.json")
	f, err := NewFake(path)
	if err != nil {
		t.Fatal(err)
	}
	conv, _ := f.ConversationCreate(ctx, "p", "Migrate Bookstore", "", map[string]any{"fleet": "retail"})
	for _, in := range []string{"submitted", "assess"} {
		if _, err := f.AddMessage(ctx, "p", conv, Turn{Input: in}); err != nil {
			t.Fatal(err)
		}
	}
	// A second process sees the same conversation.
	f2, err := NewFake(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f2.ConversationGet(ctx, "p", conv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Migrate Bookstore" || got.Metadata["fleet"] != "retail" || len(got.Turns) != 2 || got.Turns[1].Input != "assess" || got.Turns[0].At.IsZero() {
		t.Fatalf("got %+v", got)
	}
	if _, err := f2.ConversationGet(ctx, "p", "missing"); err == nil {
		t.Fatal("want an error for an unknown conversation")
	}
}
