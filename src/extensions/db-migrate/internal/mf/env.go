// Package mf is the DB Migrate extension's runtime: datapack resolution, pointer
// memories, the instrumented context_search monitor, context gaps, and the
// run-context resolver. Every Meko read goes through Monitor.Search.
package mf

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/amp"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/sandbox"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/store"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
)

// Pack is a resolved datapack and the conversation the factory's memory writes
// in it are traced under.
type Pack struct {
	Name string
	ID   string
	Conv string
}

type Env struct {
	Cfg      config.Config
	Store    *store.Store
	Rules    *store.RuleDB
	Meko     meko.API
	LLM      *llm.Client
	RunLabel string
	Monitor  *Monitor
	// Target is where migrations land: Meko Cloud's Postgres, through this Meko. The user doesn't
	// choose it.
	Target target.Provider
	// Ready waits until Postgres answers at a DSN, and Poll is how long a wait for cores sleeps
	// between looks; tests replace them.
	Ready func(ctx context.Context, dsn string, within time.Duration) error
	Poll  time.Duration
	// Command is the db-migrate command line being run, recorded in ops logs.
	Command string
	// Warn receives best-effort failures (ops-log writes); nil discards them.
	Warn func(format string, a ...any)

	// Tasks counts a migration's unanswered agent tasks (set by the server).
	Tasks interface {
		Pending(ctx context.Context, migrationID string) int
	}

	targetsMu  sync.Mutex // EnsureTargets, one at a time
	mu         sync.Mutex
	sandboxes  map[string]*sandbox.AMP
	secret     []byte          // derives the passwords of the clusters the factory provisions
	budget     *sandbox.Budget // the sandboxes' share of the cores, across clusters
	tbudget    target.Budget   // the account's budget as last read, and when
	tbudgetAt  time.Time
	tcheck     error // the provider's Check as last asked, when, and for how many cores
	tcheckAt   time.Time
	tcheckNeed float64
	linked     bool // whether Meko is linked to Meko Cloud as last asked, and when
	linkedErr  error
	linkedAt   time.Time
	localIDs   []string // the datapacks Meko keeps on this computer as last asked, and when
	localCan   bool
	localAt    time.Time
	pending    map[string]*pendingCluster // clusters admitted and not yet made, by fleet
	making     map[string]*sync.Mutex     // one lock per cluster being found or made
	deleting   map[string]bool            // fleets whose target cluster is being deleted
	egress     string                     // this computer's public address as a CIDR, once found
	packs      map[string]Pack
	arts       map[string][]byte
	opsLogs    map[string]string // project -> conversation id of its operations log, once resolved
	// fleetProject caches which project each fleet belongs to.
	fleetProject map[string]string
	ctxCache     map[string]cachedCtx // resolved policy, shared briefly (context.go)
}

func NewEnv(cfg config.Config, st *store.Store, mc meko.API, lc *llm.Client) *Env {
	e := &Env{Cfg: cfg, Store: st, Meko: mc, LLM: lc, packs: map[string]Pack{}, arts: map[string][]byte{}, opsLogs: map[string]string{}}
	e.Monitor = &Monitor{env: e, Quality: runctx.Default().ContextQuality}
	e.Target = &amp.Client{Meko: mc, CIDRs: e.AllowedCIDRs}
	return e
}

// Pack returns a resolved datapack; EnsurePacks must have run.
func (e *Env) Pack(ctx context.Context, name string) (Pack, error) {
	e.mu.Lock()
	p, ok := e.packs[name]
	e.mu.Unlock()
	if ok {
		return p, nil
	}
	if err := e.Store.DB.QueryRow(ctx, "select id, conversation_id from packs where name=$1", name).Scan(&p.ID, &p.Conv); err != nil {
		return Pack{}, fmt.Errorf("datapack %s is not set up", name)
	}
	p.Name = name
	e.mu.Lock()
	e.packs[name] = p
	e.mu.Unlock()
	return p, nil
}

// OpsLogTitle names the operations-log conversation.
const OpsLogTitle = "DB Migrate operations log"

// LogOp appends a turn to a project's operations log: who ran which command and what it wrote
// to which datapack. The log lives in the project's context-gaps datapack because Meko turns
// conversation messages into memories, and the factory never searches context-gaps during a
// migration; a log turn in the rules or policy datapacks would add noise to their searches. The
// project is the datapack's own, else the one the request is about; a write to the shared
// translations datapack outside any project isn't logged. LogOp is best effort: a failure is
// reported through Warn and never fails the command.
func (e *Env) LogOp(ctx context.Context, pack, summary string, meta map[string]any) {
	err := e.logOp(ctx, pack, summary, meta)
	if err != nil && e.Warn != nil {
		e.Warn("operations log entry for %s not written: %v", pack, err)
	}
}

func (e *Env) logOp(ctx context.Context, pack, summary string, meta map[string]any) error {
	if _, err := e.Pack(ctx, pack); err != nil {
		return err
	}
	project := e.packProject(ctx, pack)
	if project == "" {
		project = ProjectFrom(ctx)
	}
	if project == "" {
		return nil
	}
	gaps, err := e.Pack(ctx, e.GapsPack(project))
	if err != nil {
		return err
	}
	e.mu.Lock()
	conv := e.opsLogs[project]
	e.mu.Unlock()
	if conv == "" {
		// The session id makes Meko return the same conversation every time.
		conv, err = e.Meko.ConversationCreate(ctx, gaps.ID, OpsLogTitle, "db-migrate-ops-log-"+gaps.ID, map[string]any{"purpose": "ops_log"})
		if err != nil {
			return err
		}
		e.mu.Lock()
		e.opsLogs[project] = conv
		e.mu.Unlock()
	}
	by := Name(Actor(ctx))
	cmd := e.Command
	if cmd == "" {
		cmd = "db-migrate"
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["kind"], meta["datapack"], meta["command"], meta["by"], meta["run_label"] = "ops", pack, cmd, by, e.RunLabel
	t := meko.Turn{Input: fmt.Sprintf("[%s] %s · by %s", pack, cmd, by), Output: summary, Metadata: meta}
	if err := CheckPolicy(t.Input + "\n" + t.Output); err != nil {
		return err
	}
	_, err = e.Meko.AddMessage(ctx, gaps.ID, conv, t)
	return err
}

var policyRE = regexp.MustCompile(`(?i)(postgres(ql)?://|sqlserver://|mssql://|password\s*=|pwd\s*=|user id\s*=|ANTHROPIC_API_KEY\s*=|sk-ant-[a-z0-9]|mko_tkn_)`)

// CheckPolicy enforces data_policy.never_store before any Meko write: no
// connection strings or credentials. Row data never reaches the factory at all
// (inputs are schema exports), and schema names are stripped before global
// promotion by Anonymize.
func CheckPolicy(text string) error {
	if m := policyRE.FindString(text); m != "" {
		return fmt.Errorf("data_policy: refusing to store text containing %q", m)
	}
	return nil
}

// WritePointer stores payload as an artifact and a pointer memory that
// context_search can find. It verifies the memory was stored verbatim.
func (e *Env) WritePointer(ctx context.Context, p Pack, conv string, mk meko.Marker, filename string, payload any) (memID, art string, err error) {
	if conv == "" {
		conv = p.Conv
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", "", err
	}
	if err := CheckPolicy(string(b)); err != nil {
		return "", "", err
	}
	art, err = e.Meko.ArtifactPut(ctx, p.ID, conv, filename, "application/json", b)
	if err != nil {
		return "", "", err
	}
	e.cacheArt(art, b)
	if mk.Attrs == nil {
		mk.Attrs = map[string]string{}
	}
	mk.Attrs["art"] = "sha256:" + strings.TrimPrefix(art, "sha256:")
	text := mk.String()
	if err := CheckPolicy(text); err != nil {
		return "", "", err
	}
	id, event, stored, err := e.Meko.MemoryAdd(ctx, p.ID, conv, text, map[string]any{"kind": mk.Kind})
	if err != nil {
		return "", "", err
	}
	if event != "ADD" || stored != text {
		return id, art, fmt.Errorf("memory_add did not store the pointer verbatim (event %s): %q", event, stored)
	}
	return id, art, nil
}

// UpdatePointer rewrites an existing pointer memory with a new payload.
func (e *Env) UpdatePointer(ctx context.Context, p Pack, memID string, mk meko.Marker, filename string, payload any) (string, error) {
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	if err := CheckPolicy(string(b)); err != nil {
		return "", err
	}
	art, err := e.Meko.ArtifactPut(ctx, p.ID, p.Conv, filename, "application/json", b)
	if err != nil {
		return "", err
	}
	e.cacheArt(art, b)
	mk.Attrs["art"] = "sha256:" + strings.TrimPrefix(art, "sha256:")
	return art, e.Meko.MemoryUpdate(ctx, p.ID, p.Conv, memID, mk.String())
}

// artHash is an artifact's hash as Meko gives it: 64 hex digits. A hash read from a memory is
// checked against it before it names a file, so a crafted one can't point outside the artifacts
// folder.
var artHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (e *Env) cacheArt(hash string, b []byte) {
	hash = strings.TrimPrefix(hash, "sha256:")
	if !artHash.MatchString(hash) {
		return
	}
	e.mu.Lock()
	e.arts[hash] = b
	e.mu.Unlock()
	dir := e.Cfg.Path("artifacts")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(dir+"/"+hash, b, 0o600)
}

// Artifact loads an artifact payload by hash (memory cache, disk, then Meko).
func (e *Env) Artifact(ctx context.Context, p Pack, hash string) ([]byte, error) {
	hash = strings.TrimPrefix(hash, "sha256:")
	if !artHash.MatchString(hash) {
		return nil, fmt.Errorf("artifact hash %q is not 64 hex digits", hash)
	}
	e.mu.Lock()
	b, ok := e.arts[hash]
	e.mu.Unlock()
	if ok {
		return b, nil
	}
	if b, err := os.ReadFile(e.Cfg.Path("artifacts", hash)); err == nil {
		e.mu.Lock()
		e.arts[hash] = b
		e.mu.Unlock()
		return b, nil
	}
	b, err := e.Meko.ArtifactGet(ctx, p.ID, p.Conv, hash)
	if err != nil {
		return nil, err
	}
	e.cacheArt(hash, b)
	return b, nil
}

// PutFile stores a deliverable (report, DDL) as an artifact in a pack.
func (e *Env) PutFile(ctx context.Context, p Pack, conv, filename, contentType string, data []byte) (string, error) {
	if err := CheckPolicy(string(data)); err != nil {
		return "", err
	}
	if conv == "" {
		conv = p.Conv
	}
	return e.Meko.ArtifactPut(ctx, p.ID, conv, filename, contentType, data)
}

type actorKey struct{}

// WithActor records who is acting (person:<name> or agent:<name>) for the writes a request makes.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// Actor names who is acting: the request's actor, else the person running the factory.
func Actor(ctx context.Context) string {
	if a, ok := ctx.Value(actorKey{}).(string); ok && a != "" {
		return a
	}
	return "person:" + Approver()
}

// IsPerson says whether an actor is a person (not an agent).
func IsPerson(actor string) bool { return !strings.HasPrefix(actor, "agent:") }

// Name strips the person:/agent: prefix for display.
func Name(actor string) string {
	_, n, ok := strings.Cut(actor, ":")
	if !ok {
		return actor
	}
	return n
}

// Approver names the person running the factory (DB_MIGRATE_APPROVER, else the OS user).
func Approver() string {
	if v := os.Getenv("DB_MIGRATE_APPROVER"); v != "" {
		return v
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "migration_lead"
}
