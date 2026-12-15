package mf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
)

// A project is one migration effort. It owns three kinds of datapack, filed in the folders of a
// Meko project of the same name:
//
//	policy        <prefix>db-migrate/<project>/policy          the run context and its versions
//	fleets        <prefix>db-migrate/<project>/fleet/<fleet>   one per fleet: its rules and trails
//	targets       <prefix>db-migrate/<project>/targets/<fleet> one per fleet: its target clusters
//	context-gaps  <prefix>db-migrate/<project>/context-gaps    context requests and the operations log
//
// A fleet's target clusters get a datapack of their own because Meko Cloud makes a cluster only in
// a datapack it holds. A project and its fleets can be made before Meko is linked to Meko Cloud,
// and a datapack made before the link stays on this computer. The targets datapack is made when
// the fleet's first database reaches the test stage, which needs the link, so it is always in
// Meko Cloud. Every fleet has one, linked first or not.
//
// The global translation rules are not a project's: they live in one datapack per source dialect
// (<prefix>db-migrate/translations/sqlserver), filed in the Meko project "DB Migrate translations", because a
// datapack sits in one Meko project at most and every project reads them.
type Project struct {
	Name          string            `json:"name"`
	Dialect       string            `json:"dialect"`
	MekoProjectID string            `json:"meko_project_id,omitempty"`
	Folders       map[string]string `json:"folders,omitempty"` // folder name -> Meko folder id
	CreatedAt     time.Time         `json:"created_at"`
	CreatedBy     string            `json:"created_by"`
}

// The folders of a project in Meko.
const (
	FolderPolicy  = "policy"
	FolderFleets  = "fleets"
	FolderGaps    = "context-gaps"
	FolderTargets = "targets"
)

// SharedProject is the Meko project that holds the global translation rules.
const SharedProject = "DB Migrate translations"

// MekoProjectName is the Meko project a DB Migrate project's datapacks are filed in: "DB Migrate <name>",
// as the shared one is, so a Meko project the user named <name> is never taken for it (or deleted
// with it). No DB Migrate project may be called translations (CheckName).
func (e *Env) MekoProjectName(project string) string {
	return e.Cfg.PackPrefix + "DB Migrate " + project
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,29}$`)

// CheckName says what is wrong with a project or fleet name: both go into datapack names
// (60 characters at most in Meko) and a migration's id.
func CheckName(kind, name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%s name %q: use 2 to 30 letters, digits, dots, dashes or underscores, starting with a letter or digit", kind, name)
	}
	if kind == "project" && name == sharedPrefix {
		return fmt.Errorf("project name %q is taken by the global translation rules: pick another", name)
	}
	return nil
}

// sharedPrefix is the folder of db-migrate/ that holds the global datapacks
// (db-migrate/translations/sqlserver), so no project may have that name: deleting it would delete them.
const sharedPrefix = "translations"

// ErrNoProject is returned when something needs a project and none was named.
var ErrNoProject = errors.New("no project: create one with `meko db-migrate project create NAME`, or name it with --project")

type projectKey struct{}

// WithProject records which project a request is about.
func WithProject(ctx context.Context, project string) context.Context {
	if project == "" {
		return ctx
	}
	return context.WithValue(ctx, projectKey{}, project)
}

// ProjectFrom is the project a request is about, or "".
func ProjectFrom(ctx context.Context) string {
	p, _ := ctx.Value(projectKey{}).(string)
	return p
}

// PolicyPack, GapsPack and FleetPackIn name a project's datapacks.
func (e *Env) PolicyPack(project string) string {
	return e.Cfg.PackPrefix + "db-migrate/" + project + "/policy"
}
func (e *Env) GapsPack(project string) string {
	return e.Cfg.PackPrefix + "db-migrate/" + project + "/context-gaps"
}
func (e *Env) FleetPackIn(project, fleet string) string {
	return e.Cfg.PackPrefix + "db-migrate/" + project + "/fleet/" + fleet
}

// TargetsPackIn names the datapack that holds a fleet's target clusters.
func (e *Env) TargetsPackIn(project, fleet string) string {
	return e.Cfg.PackPrefix + "db-migrate/" + project + "/targets/" + fleet
}

// MaxPackName is the longest datapack name Meko takes.
const MaxPackName = 60

// CheckFleetFits refuses a new fleet whose datapacks' names would pass MaxPackName in project. The
// longest is its targets datapack, db-migrate/<project>/targets/<fleet>, so a fleet name can have at
// most 60 - 20 - len(project) characters (10 in a project with a 30-character name). The project's
// own datapacks always fit: CheckName keeps its name to 30 characters.
func (e *Env) CheckFleetFits(project, fleet string) error {
	if len(e.TargetsPackIn(project, fleet)) <= MaxPackName && len(e.FleetPackIn(project, fleet)) <= MaxPackName {
		return nil
	}
	return fmt.Errorf("fleet name %s is too long for project %s: in it a fleet name can have at most %d characters, "+
		"or its datapacks' names would pass Meko's %d", fleet, project, MaxPackName-len(e.TargetsPackIn(project, "")), MaxPackName)
}

// FleetPack names a fleet's datapack. A fleet nobody has submitted to has none: the name it
// returns then resolves to no pack.
func (e *Env) FleetPack(fleet string) string {
	p, _ := e.ProjectOfFleet(context.Background(), fleet)
	return e.FleetPackIn(p, fleet)
}

// ProjectOfFleet is the project a fleet belongs to, or "" with an error when there is no such fleet.
func (e *Env) ProjectOfFleet(ctx context.Context, fleet string) (string, error) {
	if fleet == "" {
		return "", ErrNoProject
	}
	e.mu.Lock()
	p, ok := e.fleetProject[fleet]
	e.mu.Unlock()
	if ok {
		return p, nil
	}
	if err := e.Store.DB.QueryRow(ctx, "select project from fleets where name=$1", fleet).Scan(&p); err != nil {
		return "", fmt.Errorf("no fleet %s", fleet)
	}
	e.mu.Lock()
	if e.fleetProject == nil {
		e.fleetProject = map[string]string{}
	}
	e.fleetProject[fleet] = p
	e.mu.Unlock()
	return p, nil
}

// ProjectFor picks the project a call is about: the fleet's, else the one the request names, else
// the only project there is.
func (e *Env) ProjectFor(ctx context.Context, fleet string) (string, error) {
	if fleet != "" {
		if p, err := e.ProjectOfFleet(ctx, fleet); err == nil {
			return p, nil
		}
	}
	if p := ProjectFrom(ctx); p != "" {
		return p, nil
	}
	ps, err := e.ListProjects(ctx)
	if err != nil {
		return "", err
	}
	switch len(ps) {
	case 0:
		return "", ErrNoProject
	case 1:
		return ps[0].Name, nil
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return "", fmt.Errorf("which project? There are %d: %s (name one with --project)", len(ps), strings.Join(names, ", "))
}

func (e *Env) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := e.Store.DB.Query(ctx, "select name, dialect, meko_project_id, folders, created_at, created_by from projects order by created_at, name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		var p Project
		var folders string
		if err := rows.Scan(&p.Name, &p.Dialect, &p.MekoProjectID, &folders, &p.CreatedAt, &p.CreatedBy); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(folders), &p.Folders)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (e *Env) GetProject(ctx context.Context, name string) (*Project, error) {
	ps, err := e.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ps {
		if ps[i].Name == name {
			return &ps[i], nil
		}
	}
	return nil, fmt.Errorf("no project %s", name)
}

// FleetsOf lists a project's fleets, oldest first.
func (e *Env) FleetsOf(ctx context.Context, project string) ([]string, error) {
	rows, err := e.Store.DB.Query(ctx, "select name from fleets where project=$1 order by created_at, name", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ---- Meko projects ----

// noProjects says whether err is Meko saying it has no project tools (a deployment without the
// Projects feature, or an older Meko). The factory then works with unfiled datapacks.
func noProjects(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unknown tool") || strings.Contains(s, "tool not found") || strings.Contains(s, "method not found") ||
		strings.Contains(s, "not available") || strings.Contains(s, "no such tool")
}

func pick(raw json.RawMessage, keys ...string) string {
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

// mekoProject finds or makes the Meko project name with the folders given and returns its id and
// folder ids. ok is false when this Meko has no projects.
func (e *Env) mekoProject(ctx context.Context, conv, name, description string, folders []string) (id string, ids map[string]string, ok bool, err error) {
	find := func() (string, bool, error) {
		raw, err := e.Meko.Call(ctx, "project_list", map[string]any{"conversation_id": conv})
		if noProjects(err) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		var list struct {
			Owned []struct {
				ID   string `json:"project_id"`
				Name string `json:"project_name"`
			} `json:"owned"`
		}
		_ = json.Unmarshal(raw, &list)
		for _, p := range list.Owned {
			if p.Name == name {
				return p.ID, true, nil
			}
		}
		return "", true, nil
	}
	id, has, err := find()
	if err != nil || !has {
		return "", nil, false, err
	}
	var raw json.RawMessage
	if id == "" {
		raw, err = e.Meko.Call(ctx, "project_create", map[string]any{"project_name": name, "description": description, "folders": folders, "conversation_id": conv})
		switch {
		case err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists"), err != nil && strings.Contains(err.Error(), "CONFLICT"):
			// Somebody made it since the listing (the server's start and a command, both
			// setting up the shared rules): use theirs.
			if id, _, err = find(); err != nil {
				return "", nil, true, err
			}
			if id == "" {
				return "", nil, true, fmt.Errorf("create the Meko project %s: Meko says it exists, but doesn't list it", name)
			}
		case err != nil:
			return "", nil, true, fmt.Errorf("create the Meko project %s: %w", name, err)
		default:
			if id = pick(raw, "project_id", "id"); id == "" {
				return "", nil, true, fmt.Errorf("create the Meko project %s: no id in %s", name, raw)
			}
		}
	}
	raw, err = e.Meko.Call(ctx, "project_describe", map[string]any{"project_id": id, "conversation_id": conv})
	if err != nil {
		return "", nil, true, err
	}
	var d struct {
		Folders []struct {
			ID   string `json:"folder_id"`
			Name string `json:"folder_name"`
		} `json:"folders"`
	}
	_ = json.Unmarshal(raw, &d)
	ids = map[string]string{}
	for _, f := range d.Folders {
		ids[f.Name] = f.ID
	}
	for _, want := range folders {
		if ids[want] != "" {
			continue
		}
		raw, err = e.Meko.Call(ctx, "project_folder_create", map[string]any{"project_id": id, "folder_name": want, "conversation_id": conv})
		if err != nil {
			return "", nil, true, fmt.Errorf("add the folder %s to the Meko project %s: %w", want, name, err)
		}
		ids[want] = pick(raw, "folder_id", "id")
	}
	return id, ids, true, nil
}

// file puts a datapack in a Meko folder. A Meko without projects, or a folder id the factory
// never got, leaves the datapack unfiled, which works the same.
func (e *Env) file(ctx context.Context, conv, packID, folderID string) {
	if folderID == "" {
		return
	}
	if _, err := e.Meko.Call(ctx, "project_add_datapack", map[string]any{"datapack_id": packID, "folder_id": folderID, "conversation_id": conv}); err != nil && !noProjects(err) && e.Warn != nil {
		e.Warn("datapack %s not filed in its Meko folder: %v", packID, err)
	}
}

func (e *Env) bootConv(ctx context.Context) (string, error) {
	return e.Meko.ConversationCreate(ctx, "", "DB Migrate bootstrap", "db-migrate-bootstrap", nil)
}

// ensurePack resolves the datapack name (creating it when create is set), files a new one in
// folderID, and keeps its memory-writes conversation. It reports whether it made the datapack.
func (e *Env) ensurePack(ctx context.Context, boot string, byName map[string]string, name, project, folderID string, create bool) (bool, error) {
	id := byName[name]
	made := false
	if id == "" {
		if !create {
			return false, fmt.Errorf("datapack %s does not exist", name)
		}
		var err error
		if id, err = e.Meko.DatapackCreate(ctx, boot, name); err != nil {
			return false, fmt.Errorf("create datapack %s (if the name is taken by another account, set DB_MIGRATE_PACK_PREFIX): %w", name, err)
		}
		byName[name] = id
		made = true
		e.file(ctx, boot, id, folderID)
	}
	// Reuse the pack's memory-writes conversation so Meko shows one per datapack, not a new empty
	// conversation for every command.
	var storedID, conv string
	_ = e.Store.DB.QueryRow(ctx, "select id, conversation_id from packs where name=$1", name).Scan(&storedID, &conv)
	if storedID != id || conv == "" {
		// Meko Cloud takes a few seconds to finish setting up a datapack it just made, and
		// refuses its first conversation until then ("No Langfuse project found for datapack").
		var err error
		for try := 0; ; try++ {
			conv, err = e.Meko.ConversationCreate(ctx, id, "DB Migrate memory writes · "+name, "db-migrate-ops-"+id,
				map[string]any{"purpose": "memory_writes", "datapack": name})
			if err == nil || !made || try >= 9 || !strings.Contains(err.Error(), "No Langfuse project") {
				break
			}
			select {
			case <-ctx.Done():
				return made, ctx.Err()
			case <-time.After(e.newPackWait()):
			}
		}
		if err != nil {
			return made, err
		}
	}
	if _, err := e.Store.DB.Exec(ctx, `insert into packs(name,id,conversation_id,project) values($1,$2,$3,$4)
		on conflict(name) do update set id=excluded.id, conversation_id=excluded.conversation_id, project=excluded.project`, name, id, conv, project); err != nil {
		return made, err
	}
	e.mu.Lock()
	e.packs[name] = Pack{Name: name, ID: id, Conv: conv}
	e.mu.Unlock()
	return made, nil
}

// ownedPacks lists the datapacks this account owns: one shared with it isn't the factory's to use
// or delete, even with a name the factory would give.
func (e *Env) ownedPacks(ctx context.Context, boot string) ([]meko.Datapack, error) {
	all, err := e.Meko.DatapackList(ctx, boot)
	if err != nil {
		return nil, err
	}
	var out []meko.Datapack
	for _, d := range all {
		if d.Grant == "owner" {
			out = append(out, d)
		}
	}
	return out, nil
}

func (e *Env) packIndex(ctx context.Context, boot string) (map[string]string, error) {
	existing, err := e.ownedPacks(ctx, boot)
	if err != nil {
		return nil, err
	}
	byName := map[string]string{}
	for _, d := range existing {
		byName[d.Name] = d.ID
	}
	return byName, nil
}

// EnsureShared resolves the global translations datapack, creating it (and the Meko project it
// is filed in) when create is set. It returns the names of the datapacks it made.
func (e *Env) EnsureShared(ctx context.Context, create bool) ([]string, error) {
	boot, err := e.bootConv(ctx)
	if err != nil {
		return nil, err
	}
	byName, err := e.packIndex(ctx, boot)
	if err != nil {
		return nil, err
	}
	name := e.Cfg.TranslationsPack()
	folder := ""
	if byName[name] == "" && create {
		_, ids, _, err := e.mekoProject(ctx, boot, e.Cfg.PackPrefix+SharedProject,
			"Translation rules every DB Migrate project reads: one datapack per source database type.", []string{"sqlserver"})
		if err != nil {
			return nil, err
		}
		folder = ids["sqlserver"]
	}
	made, err := e.ensurePack(ctx, boot, byName, name, "", folder, create)
	if err != nil {
		return nil, err
	}
	if made {
		return []string{name}, nil
	}
	return nil, nil
}

// EnsurePacks resolves the shared datapack and every project's and fleet's datapacks, creating
// missing ones when create is set. It returns the names of the datapacks it made.
func (e *Env) EnsurePacks(ctx context.Context, create bool) ([]string, error) {
	created, err := e.EnsureShared(ctx, create)
	if err != nil {
		return created, err
	}
	ps, err := e.ListProjects(ctx)
	if err != nil {
		return created, err
	}
	if len(ps) == 0 {
		return created, nil
	}
	boot, err := e.bootConv(ctx)
	if err != nil {
		return created, err
	}
	byName, err := e.packIndex(ctx, boot)
	if err != nil {
		return created, err
	}
	for _, p := range ps {
		type want struct{ name, folder string }
		wants := []want{{e.PolicyPack(p.Name), FolderPolicy}, {e.GapsPack(p.Name), FolderGaps}}
		fleets, err := e.FleetsOf(ctx, p.Name)
		if err != nil {
			return created, err
		}
		for _, f := range fleets {
			wants = append(wants, want{e.FleetPackIn(p.Name, f), FolderFleets})
		}
		for _, w := range wants {
			made, err := e.ensurePack(ctx, boot, byName, w.name, p.Name, p.Folders[w.folder], create)
			if err != nil {
				return created, err
			}
			if made {
				created = append(created, w.name)
			}
		}
	}
	return created, nil
}

// CreateProject makes a project: the Meko project with its folders, and the policy and
// context-gaps datapacks filed in them. A fleet's datapack is made with the fleet's first
// database (EnsureFleet), and the datapack for its target clusters when one first reaches the test
// stage (EnsureTargets). It needs no link to Meko Cloud: unlinked, the project and its datapacks
// are on this computer. It returns the datapacks it made.
func (e *Env) CreateProject(ctx context.Context, name, dialect string) (*Project, []string, error) {
	if err := CheckName("project", name); err != nil {
		return nil, nil, err
	}
	if dialect == "" {
		dialect = "sqlserver"
	}
	if dialect != "sqlserver" {
		return nil, nil, fmt.Errorf("the factory migrates from SQL Server only for now, not %s", dialect)
	}
	if _, err := e.GetProject(ctx, name); err == nil {
		return nil, nil, fmt.Errorf("a project named %s already exists", name)
	}
	boot, err := e.bootConv(ctx)
	if err != nil {
		return nil, nil, err
	}
	byName, err := e.packIndex(ctx, boot)
	if err != nil {
		return nil, nil, err
	}
	p := &Project{Name: name, Dialect: dialect, Folders: map[string]string{}, CreatedBy: Name(Actor(ctx)), CreatedAt: time.Now().UTC()}
	id, ids, ok, err := e.mekoProject(ctx, boot, e.MekoProjectName(name),
		"DB Migrate project "+name+": its migration policy, its fleets' rules and trails, and its context requests.",
		[]string{FolderPolicy, FolderFleets, FolderGaps})
	if err != nil {
		return nil, nil, err
	}
	if ok {
		p.MekoProjectID, p.Folders = id, ids
	}
	var created []string
	for _, w := range [][2]string{{e.PolicyPack(name), FolderPolicy}, {e.GapsPack(name), FolderGaps}} {
		made, err := e.ensurePack(ctx, boot, byName, w[0], name, p.Folders[w[1]], true)
		if err != nil {
			return nil, created, err
		}
		if made {
			created = append(created, w[0])
		}
	}
	folders, _ := json.Marshal(p.Folders)
	if _, err := e.Store.DB.Exec(ctx, "insert into projects(name, dialect, meko_project_id, folders, created_by) values($1,$2,$3,$4,$5)",
		name, dialect, p.MekoProjectID, string(folders), p.CreatedBy); err != nil {
		return nil, created, err
	}
	return p, created, nil
}

// EnsureFleet resolves a fleet's datapack, creating the fleet in project (and its datapack) on
// first use. A fleet belongs to one project: naming another project for a fleet that exists is
// refused.
func (e *Env) EnsureFleet(ctx context.Context, project, fleet string) (Pack, bool, error) {
	if owner, err := e.ProjectOfFleet(ctx, fleet); err == nil {
		if project != "" && project != owner {
			return Pack{}, false, fmt.Errorf("fleet %s belongs to project %s, not %s: fleet names are unique in the factory", fleet, owner, project)
		}
		p, err := e.Pack(ctx, e.FleetPackIn(owner, fleet))
		return p, false, err
	}
	if err := CheckName("fleet", fleet); err != nil {
		return Pack{}, false, err
	}
	if project == "" {
		var err error
		if project, err = e.ProjectFor(ctx, ""); err != nil {
			return Pack{}, false, err
		}
	}
	pr, err := e.GetProject(ctx, project)
	if err != nil {
		return Pack{}, false, err
	}
	if err := e.CheckFleetFits(project, fleet); err != nil {
		return Pack{}, false, err
	}
	name := e.FleetPackIn(project, fleet)
	boot, err := e.bootConv(ctx)
	if err != nil {
		return Pack{}, false, err
	}
	byName, err := e.packIndex(ctx, boot)
	if err != nil {
		return Pack{}, false, err
	}
	folder := ""
	if byName[name] == "" {
		folder = e.projectFolder(ctx, boot, pr, FolderFleets)
	}
	made, err := e.ensurePack(ctx, boot, byName, name, project, folder, true)
	if err != nil {
		return Pack{}, false, err
	}
	if _, err := e.Store.DB.Exec(ctx, "insert into fleets(name, project) values($1,$2) on conflict(name) do nothing", fleet, project); err != nil {
		return Pack{}, false, err
	}
	e.mu.Lock()
	if e.fleetProject == nil {
		e.fleetProject = map[string]string{}
	}
	e.fleetProject[fleet] = project
	e.mu.Unlock()
	p, err := e.Pack(ctx, name)
	return p, made, err
}

// projectFolder is the id of a folder of the project's Meko project where a new datapack is filed.
// A new datapack is made on the side Meko makes them now: in Meko Cloud once Meko is linked, on
// this computer before. A project made before the link has its Meko project on this computer, so
// after the link the folder is found (and made, with a Meko project of the same name) in Meko
// Cloud. "" leaves the datapack unfiled, which works the same.
func (e *Env) projectFolder(ctx context.Context, boot string, p *Project, folder string) string {
	_, ids, ok, err := e.mekoProject(ctx, boot, e.MekoProjectName(p.Name),
		"DB Migrate project "+p.Name+": its migration policy, its fleets' rules and trails, and its context requests.", []string{folder})
	if err != nil || !ok {
		if err != nil && e.Warn != nil {
			e.Warn("the Meko folder %s of project %s: %v", folder, p.Name, err)
		}
		return p.Folders[folder]
	}
	return ids[folder]
}

// EnsureTargets resolves the datapack a fleet's target clusters live in, creating it on first use.
// Meko Cloud makes a cluster only in a datapack it holds, so the datapack is made only while Meko
// is linked to Meko Cloud, which is when Meko makes new datapacks there. A fleet's databases reach
// test together and all ask: one at a time, so the datapack is made once.
func (e *Env) EnsureTargets(ctx context.Context, fleet string) (Pack, bool, error) {
	e.targetsMu.Lock()
	defer e.targetsMu.Unlock()
	project, err := e.ProjectOfFleet(ctx, fleet)
	if err != nil {
		return Pack{}, false, err
	}
	name := e.TargetsPackIn(project, fleet)
	if p, err := e.Pack(ctx, name); err == nil {
		return p, false, nil
	}
	if why := e.LinkWait(ctx); why != "" {
		return Pack{}, false, errors.New(why)
	}
	pr, err := e.GetProject(ctx, project)
	if err != nil {
		return Pack{}, false, err
	}
	boot, err := e.bootConv(ctx)
	if err != nil {
		return Pack{}, false, err
	}
	byName, err := e.packIndex(ctx, boot)
	if err != nil {
		return Pack{}, false, err
	}
	folder := ""
	if byName[name] == "" {
		folder = e.projectFolder(ctx, boot, pr, FolderTargets)
	}
	made, err := e.ensurePack(ctx, boot, byName, name, project, folder, true)
	if err != nil {
		return Pack{}, false, err
	}
	p, err := e.Pack(ctx, name)
	return p, made, err
}

// deletePacks deletes the datapacks keep answers true for, with everything in them (memories,
// conversations, artifacts, knowledge), and forgets them here. It returns the names deleted.
func (e *Env) deletePacks(ctx context.Context, del func(name string) bool) ([]string, error) {
	boot, err := e.bootConv(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := e.ownedPacks(ctx, boot)
	if err != nil {
		return nil, err
	}
	sort.Slice(existing, func(i, j int) bool { return existing[i].Name < existing[j].Name })
	var deleted []string
	for _, d := range existing {
		if !del(d.Name) {
			continue
		}
		if err := e.Meko.DatapackDelete(ctx, boot, d.ID); err != nil {
			return deleted, fmt.Errorf("delete datapack %s: %w", d.Name, err)
		}
		deleted = append(deleted, d.Name)
		_, _ = e.Store.DB.Exec(ctx, "delete from packs where name=$1", d.Name)
		e.mu.Lock()
		delete(e.packs, d.Name)
		e.mu.Unlock()
	}
	return deleted, nil
}

func (e *Env) deleteMekoProject(ctx context.Context, id string) {
	if id == "" {
		return
	}
	boot, err := e.bootConv(ctx)
	if err != nil {
		return
	}
	if _, err := e.Meko.Call(ctx, "project_delete", map[string]any{"project_id": id, "conversation_id": boot}); err != nil && !noProjects(err) && e.Warn != nil {
		e.Warn("Meko project %s not deleted: %v", id, err)
	}
}

// deleteMekoProjectNamed deletes the Meko project of DB Migrate project project (MekoProjectName) on
// the side Meko's project tools act on now, if there is one: a project made before Meko was linked
// gets a second Meko project, in Meko Cloud, for the datapacks made after the link. skip is an id
// already deleted. Only a project with DB Migrate's name is deleted, never one the user named.
func (e *Env) deleteMekoProjectNamed(ctx context.Context, project, skip string) {
	name := e.MekoProjectName(project)
	boot, err := e.bootConv(ctx)
	if err != nil {
		return
	}
	raw, err := e.Meko.Call(ctx, "project_list", map[string]any{"conversation_id": boot})
	if err != nil {
		return
	}
	var list struct {
		Owned []struct {
			ID   string `json:"project_id"`
			Name string `json:"project_name"`
		} `json:"owned"`
	}
	_ = json.Unmarshal(raw, &list)
	for _, p := range list.Owned {
		if p.Name == name && p.ID != skip {
			e.deleteMekoProject(ctx, p.ID)
		}
	}
}

// DeleteProjectPacks deletes a project's datapacks and its Meko project, and forgets the project
// and its fleets here. The caller deletes its target clusters first and its queue rows after.
func (e *Env) DeleteProjectPacks(ctx context.Context, project string) ([]string, error) {
	p, err := e.GetProject(ctx, project)
	if err != nil {
		return nil, err
	}
	prefix := e.Cfg.PackPrefix + "db-migrate/" + project + "/"
	deleted, err := e.deletePacks(ctx, func(n string) bool { return strings.HasPrefix(n, prefix) })
	if err != nil {
		return deleted, err
	}
	e.deleteMekoProject(ctx, p.MekoProjectID)
	e.deleteMekoProjectNamed(ctx, project, p.MekoProjectID)
	if _, err := e.Store.DB.Exec(ctx, "delete from fleets where project=$1", project); err != nil {
		return deleted, err
	}
	if _, err := e.Store.DB.Exec(ctx, "delete from projects where name=$1", project); err != nil {
		return deleted, err
	}
	_, _ = e.Store.DB.Exec(ctx, "delete from connections where project=$1", project)
	e.mu.Lock()
	e.fleetProject = nil
	delete(e.opsLogs, project)
	e.mu.Unlock()
	e.dropContext(project)
	_ = os.RemoveAll(e.Cfg.Path("context", project))
	return deleted, nil
}

// DeletePacks deletes every datapack the factory manages (every project's and the global
// translations, all named db-migrate/…), the Meko projects they were filed in, and
// forgets them here. Other datapacks are not touched. It returns the names deleted.
func (e *Env) DeletePacks(ctx context.Context) ([]string, error) {
	ps, _ := e.ListProjects(ctx)
	prefix := e.Cfg.PackPrefix + "db-migrate/"
	deleted, err := e.deletePacks(ctx, func(n string) bool { return strings.HasPrefix(n, prefix) })
	if err != nil {
		return deleted, err
	}
	for _, p := range ps {
		e.deleteMekoProject(ctx, p.MekoProjectID)
		e.deleteMekoProjectNamed(ctx, p.Name, p.MekoProjectID)
	}
	e.mu.Lock()
	e.packs = map[string]Pack{}
	e.arts = map[string][]byte{}
	e.opsLogs = map[string]string{}
	e.fleetProject = nil
	e.mu.Unlock()
	_ = os.RemoveAll(e.Cfg.Path("artifacts"))
	return deleted, nil
}

// ManagedPacks lists every datapack the factory has set up: the shared translations one and each
// project's.
func (e *Env) ManagedPacks(ctx context.Context) ([]string, error) {
	rows, err := e.Store.DB.Query(ctx, "select name from packs order by name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// InProject is the SQL condition that a migration id column belongs to the project bound to
// placeholder: a migration's id starts with its fleet's name.
func InProject(col, placeholder string) string {
	return "(" + placeholder + "='' or substr(" + col + ", 1, instr(" + col + ", '/')-1) in (select name from fleets where project=" + placeholder + "))"
}

// packProject is the project a datapack belongs to ("" for the shared one).
func (e *Env) packProject(ctx context.Context, pack string) string {
	var p string
	_ = e.Store.DB.QueryRow(ctx, "select project from packs where name=$1", pack).Scan(&p)
	return p
}

var _ = meko.Marker{}

// newPackWait is how long to wait before asking a datapack Meko Cloud just made again.
func (e *Env) newPackWait() time.Duration {
	if e.Poll > 0 {
		return e.Poll
	}
	return 3 * time.Second
}
