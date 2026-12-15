package meko

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Datapack struct {
	ID    string `json:"datapack_id"`
	Name  string `json:"datapack_name"`
	Grant string `json:"grant"`
}

func (c *Client) DatapackList(ctx context.Context, conv string) ([]Datapack, error) {
	raw, err := c.Call(ctx, "datapack_list", map[string]any{"conversation_id": conv})
	if err != nil {
		return nil, err
	}
	var out []Datapack
	if err := json.Unmarshal(raw, &out); err != nil {
		var wrapped struct {
			Datapacks []Datapack `json:"datapacks"`
		}
		if err2 := json.Unmarshal(raw, &wrapped); err2 != nil {
			return nil, fmt.Errorf("datapack_list: %w", err)
		}
		out = wrapped.Datapacks
	}
	return out, nil
}

// DatapackCreate creates a datapack and returns its id (looked up by name if
// the create response does not carry it).
func (c *Client) DatapackCreate(ctx context.Context, conv, name string) (string, error) {
	raw, err := c.Call(ctx, "datapack_create", map[string]any{"name": name, "conversation_id": conv})
	if err != nil {
		return "", err
	}
	if id := findString(raw, "datapack_id", "id"); id != "" {
		return id, nil
	}
	packs, err := c.DatapackList(ctx, conv)
	if err != nil {
		return "", err
	}
	for _, p := range packs {
		if p.Name == name {
			return p.ID, nil
		}
	}
	return "", fmt.Errorf("datapack_create %s: no id in response %s", name, raw)
}

func (c *Client) DatapackDelete(ctx context.Context, conv, id string) error {
	_, err := c.Call(ctx, "datapack_delete", map[string]any{"datapack_id": id, "conversation_id": conv})
	return err
}

// findString looks for the first of keys at the top level or one level down.
func findString(raw json.RawMessage, keys ...string) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	for _, v := range m {
		if sub, ok := v.(map[string]any); ok {
			for _, k := range keys {
				if s, ok := sub[k].(string); ok && s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func (c *Client) ConversationCreate(ctx context.Context, pack, title, sessionID string, meta map[string]any) (string, error) {
	args := map[string]any{"agent_id": c.AgentID, "title": title}
	if pack != "" { // empty: the caller's default datapack (used to bootstrap datapack_create)
		args["datapack_id"] = pack
	}
	if sessionID != "" {
		args["session_id"] = sessionID
	}
	if meta != nil {
		args["metadata"] = mustJSON(meta)
	}
	raw, err := c.Call(ctx, "conversation_create", args)
	if err != nil {
		return "", err
	}
	id := findString(raw, "id", "conversation_id")
	if id == "" {
		return "", fmt.Errorf("conversation_create: no id in %s", raw)
	}
	return id, nil
}

// Turn is one stored conversation message.
type Turn struct {
	Input     string
	Output    string
	Reasoning string
	Plan      []string
	Metadata  map[string]any
	At        time.Time // set on read: when the message was stored
}

// Conversation is a stored conversation with its turns, oldest first.
type Conversation struct {
	ID       string
	Title    string
	Metadata map[string]any
	Turns    []Turn
}

func (c *Client) AddMessage(ctx context.Context, pack, conv string, t Turn) (string, error) {
	args := map[string]any{"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv,
		"input": t.Input, "output": t.Output}
	if t.Reasoning != "" {
		args["reasoning"] = t.Reasoning
	}
	if len(t.Plan) > 0 {
		args["plan"] = t.Plan
	}
	if t.Metadata != nil {
		args["metadata"] = mustJSON(t.Metadata)
	}
	raw, err := c.Call(ctx, "conversation_add_message", args)
	if err != nil {
		return "", err
	}
	return findString(raw, "message_id", "id"), nil
}

// ConversationGet reads a conversation the factory created, with every turn.
func (c *Client) ConversationGet(ctx context.Context, pack, conv string) (*Conversation, error) {
	const page = 100
	out := &Conversation{ID: conv}
	for offset := 0; ; offset += page {
		raw, err := c.Call(ctx, "conversation_get", map[string]any{"agent_id": c.AgentID, "datapack_id": pack,
			"conversation_id": conv, "include_messages": true, "limit": page, "offset": offset})
		if err != nil {
			return nil, err
		}
		var r struct {
			Title    string          `json:"title"`
			Metadata json.RawMessage `json:"metadata"`
			Count    int             `json:"message_count"`
			Messages []struct {
				Input     string          `json:"input"`
				Output    string          `json:"output"`
				Reasoning string          `json:"reasoning"`
				Plan      json.RawMessage `json:"plan"`
				Metadata  json.RawMessage `json:"metadata"`
				CreatedAt string          `json:"created_at"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("conversation_get: %w", err)
		}
		out.Title, out.Metadata = r.Title, jsonObject(r.Metadata)
		for _, m := range r.Messages {
			t := Turn{Input: m.Input, Output: m.Output, Reasoning: m.Reasoning, Metadata: jsonObject(m.Metadata)}
			t.At = parseTime(m.CreatedAt)
			if json.Unmarshal(m.Plan, &t.Plan) != nil {
				var s string
				if json.Unmarshal(m.Plan, &s) == nil {
					_ = json.Unmarshal([]byte(s), &t.Plan)
				}
			}
			out.Turns = append(out.Turns, t)
		}
		if len(r.Messages) < page || len(out.Turns) >= r.Count {
			return out, nil
		}
	}
}

// jsonObject decodes metadata that Meko returns either as an object or as
// the JSON string the factory sent.
func jsonObject(raw json.RawMessage) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		return m
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		_ = json.Unmarshal([]byte(s), &m)
	}
	return m
}

// MemoryHit is one memory returned by context_search.
type MemoryHit struct {
	ID          string  `json:"id"`
	Memory      string  `json:"memory"`
	Score       float64 `json:"score"`
	RawSim      float64 `json:"raw_similarity_score"`
	AgentID     string  `json:"agent_id"`
	CreatedAt   string  `json:"created_at"`
	RunID       string  `json:"run_id"`
	AttributeTo string  `json:"attributed_to"`
}

// KBHit is one knowledge-base chunk returned by context_search.
type KBHit struct {
	ID          string  `json:"id"`
	ChunkText   string  `json:"chunk_text"`
	Distance    float64 `json:"distance"`
	RerankScore float64 `json:"rerank_score"`
	MatchType   string  `json:"match_type"`
	Metadata    struct {
		Source   string `json:"source"`
		MemoryID string `json:"memory_id"`
	} `json:"metadata_filters"`
}

// ConvHit is one conversation-cache hit returned by context_search.
type ConvHit struct {
	Content     string  `json:"content"`
	Distance    float64 `json:"distance"`
	RerankScore float64 `json:"rerank_score"`
}

type SourceSavings struct {
	TokensSent  int `json:"tokens_sent"`
	TokensSaved int `json:"tokens_saved"`
}

// TokenSavings is Meko's estimate of input tokens a search saved.
type TokenSavings struct {
	TotalTokens   int            `json:"total_tokens"`
	TokensSaved   int            `json:"tokens_saved"`
	Memory        *SourceSavings `json:"memory,omitempty"`
	Conversation  *SourceSavings `json:"conversation,omitempty"`
	KnowledgeBase *SourceSavings `json:"knowledge_base,omitempty"`
}

type SearchResult struct {
	Results struct {
		KnowledgeBase []KBHit     `json:"knowledge_base"`
		Memory        []MemoryHit `json:"memory"`
		Conversation  struct {
			Hits []ConvHit `json:"hits"`
		} `json:"conversation"`
	} `json:"results"`
	TokenSavings TokenSavings `json:"token_savings"`
}

func (c *Client) ContextSearch(ctx context.Context, pack, conv, query string, limit int) (*SearchResult, error) {
	raw, err := c.Call(ctx, "context_search", map[string]any{
		"query": query, "conversation_id": conv, "datapack_id": pack, "agent_id": c.AgentID, "limit": limit,
	})
	if err != nil {
		return nil, err
	}
	var r SearchResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("context_search: %w", err)
	}
	return &r, nil
}

// KnowledgebaseSearch searches only the shared knowledge base.
func (c *Client) KnowledgebaseSearch(ctx context.Context, pack, conv, query string, limit int) ([]KBHit, error) {
	raw, err := c.Call(ctx, "knowledgebase_search", map[string]any{
		"query": query, "conversation_id": conv, "datapack_id": pack, "agent_id": c.AgentID, "limit": limit})
	if err != nil {
		return nil, err
	}
	var r struct {
		Results []KBHit `json:"results"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("knowledgebase_search: %w", err)
	}
	return r.Results, nil
}

// MemoryAdd stores text and returns the memory id and mem0 event (ADD,
// UPDATE, NONE...). Callers must check the event: anything but ADD means
// the extractor merged or dropped the text.
func (c *Client) MemoryAdd(ctx context.Context, pack, conv, text string, meta map[string]any) (id, event, stored string, err error) {
	args := map[string]any{"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "text": text}
	if meta != nil {
		args["metadata"] = mustJSON(meta)
	}
	raw, err := c.Call(ctx, "memory_add", args)
	if err != nil {
		return "", "", "", err
	}
	var r struct {
		Results []struct {
			ID     string `json:"id"`
			Memory string `json:"memory"`
			Event  string `json:"event"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", "", "", fmt.Errorf("memory_add: %w", err)
	}
	if len(r.Results) == 0 {
		return "", "NONE", "", nil
	}
	return r.Results[0].ID, r.Results[0].Event, r.Results[0].Memory, nil
}

func (c *Client) MemoryGet(ctx context.Context, pack, conv, id string) (string, error) {
	raw, err := c.Call(ctx, "memory_get_by_id", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "memory_id": id})
	if err != nil {
		return "", err
	}
	if s := findString(raw, "memory", "data", "text"); s != "" {
		return s, nil
	}
	return "", fmt.Errorf("memory_get_by_id: no text in %s", raw)
}

func (c *Client) MemoryUpdate(ctx context.Context, pack, conv, id, text string) error {
	_, err := c.Call(ctx, "memory_update", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "memory_id": id, "text": text})
	return err
}

func (c *Client) MemoryDelete(ctx context.Context, pack, conv, id string) error {
	_, err := c.Call(ctx, "memory_delete_by_id", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "memory_id": id})
	return err
}

// MemoryDeleteAll deletes every memory this agent wrote in a datapack.
func (c *Client) MemoryDeleteAll(ctx context.Context, pack, conv string) error {
	_, err := c.Call(ctx, "memory_delete_all", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv})
	return err
}

// MemoryPromote moves memories into the datapack's shared knowledge base.
// This is one-way: the memory leaves mem0 and becomes a KB chunk.
func (c *Client) MemoryPromote(ctx context.Context, pack, conv string, ids []string) error {
	_, err := c.Call(ctx, "memory_promote", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "memory_ids": ids})
	return err
}

func (c *Client) ArtifactPut(ctx context.Context, pack, conv, filename, contentType string, data []byte) (string, error) {
	raw, err := c.Call(ctx, "artifact_put", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "filename": filename,
		"content_type": contentType, "content_base64": base64.StdEncoding.EncodeToString(data)})
	if err != nil {
		return "", err
	}
	h := findString(raw, "content_hash", "sha256", "hash")
	if h == "" {
		return "", fmt.Errorf("artifact_put: no hash in %s", raw)
	}
	return h, nil
}

func (c *Client) ArtifactGet(ctx context.Context, pack, conv, hash string) ([]byte, error) {
	raw, err := c.Call(ctx, "artifact_get", map[string]any{
		"agent_id": c.AgentID, "datapack_id": pack, "conversation_id": conv, "content_hash": strings.TrimPrefix(hash, "sha256:")})
	if err != nil {
		return nil, err
	}
	var r struct {
		ContentBase64 string `json:"content_base64"`
		LocalPath     string `json:"local_path"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("artifact_get: %w", err)
	}
	if r.ContentBase64 == "" {
		return nil, fmt.Errorf("artifact_get %s: content not inline (local_path %q)", hash, r.LocalPath)
	}
	return base64.StdEncoding.DecodeString(r.ContentBase64)
}

func (c *Client) TrackTokens(ctx context.Context, pack, conv, model, name string, in, out int) error {
	_, err := c.Call(ctx, "track_token_usage", map[string]any{
		"datapack_id": pack, "conversation_id": conv, "model": model, "name": name,
		"input_tokens": in, "output_tokens": out})
	return err
}

// parseTime reads a turn's created_at: Meko Cloud's Postgres text form or Meko Local's RFC 3339.
func parseTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05.999999-07:00", time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
