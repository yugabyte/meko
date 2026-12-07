package factory

import (
	"encoding/json"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/model"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/samples"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/stages"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

// SampleView is a sample database as the Submit dialog shows it: where its folder is on the
// factory server, and what it holds.
type SampleView struct {
	Name    string            `json:"name"`
	Dir     string            `json:"dir"`
	Default bool              `json:"default"`
	Objects string            `json:"objects"` // "4 tables, 1 index, 1 view, …"
	Holds   stages.Submission `json:"holds"`
}

// Samples lists the sample databases that ship with the factory, writing their folders first if
// they are missing or out of date.
func (f *Factory) Samples() ([]SampleView, error) {
	root := f.Env.Cfg.Path("samples")
	if err := samples.Install(root); err != nil {
		return nil, err
	}
	out := []SampleView{}
	for _, name := range samples.Names() {
		b, err := samples.File(name, "schema.sql")
		if err != nil {
			return nil, err
		}
		var st *model.Stats
		if sb, err := samples.File(name, "stats.json"); err == nil {
			st = &model.Stats{}
			if err := json.Unmarshal(sb, st); err != nil {
				return nil, err
			}
		}
		d := stages.Describe(tsql.Parse(string(b)), st, name)
		out = append(out, SampleView{Name: name, Dir: samples.Dir(root, name), Default: name == samples.Default, Objects: d.Objects(), Holds: d})
	}
	return out, nil
}
