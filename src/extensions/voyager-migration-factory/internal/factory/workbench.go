package factory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/signature"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/stages"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tsql"
)

// ObjectInfo is one parsed source object with its translation state (object_get).
type ObjectInfo struct {
	MigrationID string          `json:"migration_id"`
	Object      string          `json:"object"`
	Kind        string          `json:"kind"`
	TSQL        string          `json:"tsql"`
	Signatures  []string        `json:"signatures"`
	Pattern     string          `json:"pattern,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Status      string          `json:"status,omitempty"`
	PGSQL       string          `json:"pg_sql,omitempty"`
	TestResult  string          `json:"test_result,omitempty"`
	ReviewID    int64           `json:"review_id,omitempty"`
	Rules       json.RawMessage `json:"rule_refs,omitempty"`
	TargetDDL   string          `json:"target_tables"` // the translated tables, for writing tests
}

func (f *Factory) ObjectGet(ctx context.Context, migrationID, object string) (*ObjectInfo, error) {
	m, err := stages.LoadMigration(ctx, f.Env, migrationID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(m.Path + "/schema.sql")
	if err != nil {
		return nil, fmt.Errorf("%s has not been assessed yet", migrationID)
	}
	s := tsql.Parse(string(b))
	for _, o := range s.Code {
		if !strings.EqualFold(o.Name.String(), object) && !strings.EqualFold(o.Name.Object, object) {
			continue
		}
		info := &ObjectInfo{MigrationID: m.ID, Object: o.Name.String(), Kind: string(o.Kind), TSQL: o.Source,
			Signatures: signature.ForObject(o), Pattern: signature.PatternKey(o), Tags: o.Tags}
		var refs string
		_ = f.Env.Store.DB.QueryRow(ctx, `select status, coalesce(pg_sql,''), coalesce(test_result,''), coalesce(review_id,0), coalesce(rule_refs,'[]')
			from objects where migration_id=$1 and object=$2`, m.ID, info.Object).Scan(&info.Status, &info.PGSQL, &info.TestResult, &info.ReviewID, &refs)
		if refs != "" {
			info.Rules = json.RawMessage(refs)
		}
		if wb, err := f.workbenchSchema(m); err == nil {
			info.TargetDDL = strings.Join(wb.Tables, ";\n")
		}
		return info, nil
	}
	return nil, fmt.Errorf("%s has no object %s", migrationID, object)
}

type workbench struct {
	Tables []string `json:"tables"`
	Code   []string `json:"code"`
}

func (f *Factory) workbenchSchema(m *stages.Migration) (*workbench, error) {
	b, err := os.ReadFile(f.Env.Cfg.Path("out", m.Fleet, m.Name, "workbench.json"))
	if err != nil {
		return nil, fmt.Errorf("%s has not been translated yet (no schema to test against)", m.ID)
	}
	var w workbench
	return &w, json.Unmarshal(b, &w)
}
