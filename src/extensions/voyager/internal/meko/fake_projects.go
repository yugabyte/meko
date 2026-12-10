package meko

import (
	"encoding/json"
	"fmt"
)

// The fake's projects: Meko's project_* tools over a project, its folders and which folder each
// datapack is filed in. SetProjects(false) makes it a Meko without them.
type fakeProjects struct {
	Off      bool                    `json:"off,omitempty"`
	Projects map[string]*fakeProject `json:"projects,omitempty"`
	Placed   map[string]string       `json:"placed,omitempty"` // datapack id -> folder id
}

type fakeProject struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Folders []fakeFolder `json:"folders"`
}

type fakeFolder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SetProjects says whether the fake has Meko's project tools.
func (f *Fake) SetProjects(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.Projects.Off = !on
}

// Placement is where a datapack is filed: its project's and folder's names, or "" when unfiled.
func (f *Fake) Placement(packID string) (project, folder string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fid := f.st.Projects.Placed[packID]
	for _, p := range f.st.Projects.Projects {
		for _, fl := range p.Folders {
			if fl.ID == fid && fid != "" {
				return p.Name, fl.Name
			}
		}
	}
	return "", ""
}

// ProjectNames lists the fake's Meko projects.
func (f *Fake) ProjectNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.st.Projects.Projects {
		out = append(out, p.Name)
	}
	return out
}

// projectCall runs a project_* tool. f.mu is held.
func (f *Fake) projectCall(tool string, args map[string]any) (json.RawMessage, error) {
	ps := &f.st.Projects
	if ps.Off {
		return nil, &ToolError{tool, fmt.Sprintf("unknown tool %q", tool)}
	}
	if ps.Projects == nil {
		ps.Projects = map[string]*fakeProject{}
	}
	if ps.Placed == nil {
		ps.Placed = map[string]string{}
	}
	describe := func(p *fakeProject) map[string]any {
		folders := []any{}
		for _, fl := range p.Folders {
			folders = append(folders, map[string]any{"folder_id": fl.ID, "folder_name": fl.Name, "project_id": p.ID})
		}
		return map[string]any{"project": map[string]any{"project_id": p.ID, "project_name": p.Name}, "folders": folders}
	}
	var out any
	switch tool {
	case "project_list":
		owned := []any{}
		for _, p := range ps.Projects {
			owned = append(owned, map[string]any{"project_id": p.ID, "project_name": p.Name})
		}
		out = map[string]any{"owned": owned, "shared": []any{}}
	case "project_create":
		name := str(args, "project_name")
		for _, p := range ps.Projects {
			if p.Name == name {
				return nil, &ToolError{tool, "CONFLICT: a project with that name exists"}
			}
		}
		p := &fakeProject{ID: f.id("project"), Name: name}
		for _, n := range strs(args["folders"]) {
			p.Folders = append(p.Folders, fakeFolder{ID: f.id("folder"), Name: n})
		}
		ps.Projects[p.ID] = p
		out = map[string]any{"project_id": p.ID, "project_name": p.Name}
	case "project_describe", "project_delete", "project_folder_create":
		p := ps.Projects[str(args, "project_id")]
		if p == nil {
			return nil, &ToolError{tool, "NOT_FOUND: no such project"}
		}
		switch tool {
		case "project_describe":
			out = describe(p)
		case "project_delete":
			for _, fl := range p.Folders {
				for pack, fid := range ps.Placed {
					if fid == fl.ID {
						delete(ps.Placed, pack)
					}
				}
			}
			delete(ps.Projects, p.ID)
			out = map[string]any{"project_id": p.ID}
		default:
			fl := fakeFolder{ID: f.id("folder"), Name: str(args, "folder_name")}
			p.Folders = append(p.Folders, fl)
			out = map[string]any{"folder_id": fl.ID, "folder_name": fl.Name}
		}
	case "project_add_datapack":
		pack, folder := str(args, "datapack_id"), str(args, "folder_id")
		if _, ok := f.st.Packs[pack]; !ok {
			return nil, &ToolError{tool, "NOT_FOUND: no such datapack"}
		}
		found := false
		for _, p := range ps.Projects {
			for _, fl := range p.Folders {
				found = found || fl.ID == folder
			}
		}
		if !found {
			return nil, &ToolError{tool, "NOT_FOUND: no such folder"}
		}
		ps.Placed[pack] = folder
		out = map[string]any{"datapack_id": pack}
	default:
		return nil, &ToolError{tool, fmt.Sprintf("unknown tool %q", tool)}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return raw, f.save()
}
