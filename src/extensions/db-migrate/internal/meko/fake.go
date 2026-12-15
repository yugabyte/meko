package meko

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// API is the subset of Meko that the factory uses.
type API interface {
	DatapackList(ctx context.Context, conv string) ([]Datapack, error)
	DatapackCreate(ctx context.Context, conv, name string) (string, error)
	DatapackDelete(ctx context.Context, conv, id string) error
	ConversationCreate(ctx context.Context, pack, title, sessionID string, meta map[string]any) (string, error)
	AddMessage(ctx context.Context, pack, conv string, t Turn) (string, error)
	ConversationGet(ctx context.Context, pack, conv string) (*Conversation, error)
	ContextSearch(ctx context.Context, pack, conv, query string, limit int) (*SearchResult, error)
	MemoryAdd(ctx context.Context, pack, conv, text string, meta map[string]any) (id, event, stored string, err error)
	MemoryUpdate(ctx context.Context, pack, conv, id, text string) error
	MemoryDeleteAll(ctx context.Context, pack, conv string) error
	MemoryPromote(ctx context.Context, pack, conv string, ids []string) error
	ArtifactPut(ctx context.Context, pack, conv, filename, contentType string, data []byte) (string, error)
	ArtifactGet(ctx context.Context, pack, conv, hash string) ([]byte, error)
	TrackTokens(ctx context.Context, pack, conv, model, name string, in, out int) error
	// Call runs any Meko tool by name (the target provider's amp_* tools, which only a Meko linked
	// to Meko Cloud has) and returns its JSON result.
	Call(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error)
	// CloudLinked says whether this Meko is linked to Meko Cloud.
	CloudLinked(ctx context.Context) (bool, error)
	// LocalDatapacks returns the ids of the datapacks kept on this computer rather than in Meko
	// Cloud, and whether this Meko can move one there (its Cloud Sync). A Meko that can't say
	// returns none and false.
	LocalDatapacks(ctx context.Context) (ids []string, canSync bool, err error)
	Kind() string
}

func (c *Client) Kind() string { return "live " + c.URL }

// Open returns the client for the Meko this extension runs beside. DB_MIGRATE_FAKE_MEKO names a file to
// run against the offline double instead (developing the UI and trying commands without a Meko:
// it keeps datapacks and projects). Its Postgres clusters are not real unless DB_MIGRATE_FAKE_PG names a
// Postgres to stand behind them, and <file>.link ("on" or "off") links and unlinks it while it runs.
func Open() (API, error) {
	if p := os.Getenv("DB_MIGRATE_FAKE_MEKO"); p != "" {
		return NewFake(p)
	}
	return New()
}

// Fake is an offline stand-in for Meko used by the unit tests.
// It persists to a JSON file so separate CLI invocations share state. Search
// is keyword coverage, not semantic, and it reports no token savings (it does
// not invent numbers). Like live Meko, promoted memories leave the memory
// store and are not returned by context_search.
type Fake struct {
	path string
	mu   sync.Mutex
	st   fakeState
	// turnErr, when set, is what AddMessage answers (SetTurnError).
	turnErr error
}

// SetTurnError makes AddMessage fail with err (nil: store turns again), as Meko Cloud does for a
// message it turns away.
func (f *Fake) SetTurnError(err error) {
	f.mu.Lock()
	f.turnErr = err
	f.mu.Unlock()
}

type fakeMemory struct {
	ID       string    `json:"id"`
	Pack     string    `json:"pack"`
	Text     string    `json:"text"`
	Promoted bool      `json:"promoted"`
	Created  time.Time `json:"created"`
}

type fakeConv struct {
	Title    string         `json:"title"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type fakeState struct {
	Seq   int               `json:"seq"`
	Packs map[string]string `json:"packs"` // id -> name
	// Local are the datapacks made while the fake was unlinked: like Meko's, they stay on this
	// computer after it is linked, and Meko Cloud makes no cluster in them.
	Local     map[string]bool     `json:"local,omitempty"`
	Memories  []fakeMemory        `json:"memories"`
	Artifacts map[string][]byte   `json:"artifacts"`
	Messages  map[string][]Turn   `json:"messages"`
	Convs     map[string]string   `json:"convs"` // session id -> conv id
	ConvInfo  map[string]fakeConv `json:"conv_info,omitempty"`
	Tokens    map[string][2]int   `json:"tokens"`
	Meta      map[string]any      `json:"meta,omitempty"`
	// NoSync makes the fake a Meko without Cloud Sync (an older one).
	NoSync   bool         `json:"no_sync,omitempty"`
	AMP      fakeAMP      `json:"amp"`
	Projects fakeProjects `json:"projects"`
}

func NewFake(path string) (*Fake, error) {
	f := &Fake{path: path}
	f.st = fakeState{Packs: map[string]string{}, Artifacts: map[string][]byte{}, Messages: map[string][]Turn{},
		Convs: map[string]string{}, Tokens: map[string][2]int{}}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &f.st); err != nil {
			return nil, fmt.Errorf("fake meko state %s: %w", path, err)
		}
	}
	if f.st.ConvInfo == nil {
		f.st.ConvInfo = map[string]fakeConv{}
	}
	return f, os.MkdirAll(filepath.Dir(path), 0o700)
}

func (f *Fake) Kind() string { return "offline double (tests)" }

func (f *Fake) save() error {
	b, err := json.Marshal(f.st)
	if err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *Fake) id(prefix string) string {
	f.st.Seq++
	h := sha256.Sum256([]byte(fmt.Sprintf("%s-%d-%d", prefix, f.st.Seq, time.Now().UnixNano())))
	x := hex.EncodeToString(h[:16])
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

func (f *Fake) DatapackList(ctx context.Context, conv string) ([]Datapack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Datapack
	for id, n := range f.st.Packs {
		out = append(out, Datapack{ID: id, Name: n, Grant: "owner"})
	}
	return out, nil
}

func (f *Fake) DatapackCreate(ctx context.Context, conv, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, n := range f.st.Packs {
		if n == name {
			return "", &ToolError{"datapack_create", "name already exists"}
		}
		_ = id
	}
	id := f.id("pack")
	f.st.Packs[id] = name
	if f.st.AMP.Unlinked {
		if f.st.Local == nil {
			f.st.Local = map[string]bool{}
		}
		f.st.Local[id] = true
	}
	return id, f.save()
}

// LocalDatapacks returns the datapacks made while the fake was unlinked and not moved since.
func (f *Fake) LocalDatapacks(ctx context.Context) ([]string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id := range f.st.Local {
		if _, ok := f.st.Packs[id]; ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, !f.st.NoSync, nil
}

// SyncToCloud moves a datapack made before the link to the fake's Meko Cloud, as Meko's Cloud Sync
// does: it keeps its id.
func (f *Fake) SyncToCloud(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.st.Local, id)
	_ = f.save()
}

func (f *Fake) DatapackDelete(ctx context.Context, conv, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.st.Packs, id)
	return f.save()
}

func (f *Fake) ConversationCreate(ctx context.Context, pack, title, sessionID string, meta map[string]any) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sessionID != "" {
		if id, ok := f.st.Convs[sessionID]; ok {
			return id, nil
		}
	}
	id := f.id("conv")
	if sessionID != "" {
		f.st.Convs[sessionID] = id
	}
	f.st.ConvInfo[id] = fakeConv{Title: title, Metadata: meta}
	return id, f.save()
}

func (f *Fake) AddMessage(ctx context.Context, pack, conv string, t Turn) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.turnErr != nil {
		return "", f.turnErr
	}
	t.At = time.Now()
	f.st.Messages[conv] = append(f.st.Messages[conv], t)
	return f.id("msg"), f.save()
}

func (f *Fake) ConversationGet(ctx context.Context, pack, conv string) (*Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.st.ConvInfo[conv]
	if !ok && len(f.st.Messages[conv]) == 0 {
		return nil, &ToolError{"conversation_get", "conversation not found"}
	}
	return &Conversation{ID: conv, Title: info.Title, Metadata: info.Metadata, Turns: append([]Turn(nil), f.st.Messages[conv]...)}, nil
}

var wordRE = regexp.MustCompile(`[a-z0-9_]+`)

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordRE.FindAllString(strings.ToLower(s), -1) {
		out[w] = true
	}
	return out
}

func (f *Fake) ContextSearch(ctx context.Context, pack, conv, query string, limit int) (*SearchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := words(query)
	type scored struct {
		m fakeMemory
		s float64
	}
	var hits []scored
	for _, m := range f.st.Memories {
		if m.Pack != pack || m.Promoted {
			continue
		}
		d := words(m.Text)
		n := 0
		for w := range q {
			if d[w] {
				n++
			}
		}
		if len(q) == 0 {
			continue
		}
		s := float64(n) / float64(len(q))
		if s >= 0.3 {
			hits = append(hits, scored{m, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].s > hits[j].s })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	r := &SearchResult{}
	for _, h := range hits {
		r.Results.Memory = append(r.Results.Memory, MemoryHit{ID: h.m.ID, Memory: h.m.Text, Score: h.s, RawSim: h.s, AgentID: AgentID})
	}
	return r, nil
}

func (f *Fake) MemoryAdd(ctx context.Context, pack, conv, text string, meta map[string]any) (string, string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.id("mem")
	f.st.Memories = append(f.st.Memories, fakeMemory{ID: id, Pack: pack, Text: text, Created: time.Now()})
	return id, "ADD", text, f.save()
}

func (f *Fake) MemoryUpdate(ctx context.Context, pack, conv, id, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.st.Memories {
		if f.st.Memories[i].ID == id {
			f.st.Memories[i].Text = text
			return f.save()
		}
	}
	return &ToolError{"memory_update", "memory not found"}
}

func (f *Fake) MemoryDeleteAll(ctx context.Context, pack, conv string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keep []fakeMemory
	for _, m := range f.st.Memories {
		if m.Pack != pack || m.Promoted {
			keep = append(keep, m)
		}
	}
	f.st.Memories = keep
	return f.save()
}

func (f *Fake) MemoryPromote(ctx context.Context, pack, conv string, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	for i := range f.st.Memories {
		if set[f.st.Memories[i].ID] {
			f.st.Memories[i].Promoted = true
		}
	}
	return f.save()
}

func (f *Fake) ArtifactPut(ctx context.Context, pack, conv, filename, contentType string, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := sha256.Sum256(data)
	hash := hex.EncodeToString(h[:])
	f.st.Artifacts[hash] = data
	return hash, f.save()
}

func (f *Fake) ArtifactGet(ctx context.Context, pack, conv, hash string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.st.Artifacts[strings.TrimPrefix(hash, "sha256:")]
	if !ok {
		return nil, &ToolError{"artifact_get", "not found"}
	}
	return b, nil
}

func (f *Fake) TrackTokens(ctx context.Context, pack, conv, model, name string, in, out int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.st.Tokens[conv]
	f.st.Tokens[conv] = [2]int{t[0] + in, t[1] + out}
	return f.save()
}
