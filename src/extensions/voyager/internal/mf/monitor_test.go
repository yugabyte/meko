package mf

import (
	"context"
	"testing"
)

func TestRecordTableLogsLookupAndResolvesRequest(t *testing.T) {
	ctx := context.Background()
	e, _ := testEnv(t)
	if _, err := e.EnsurePacks(ctx, true); err != nil {
		t.Fatal(err)
	}
	p, _ := e.Pack(ctx, e.Cfg.TranslationsPack())
	key := "sqlserver:type:int"
	if _, err := e.Store.DB.Exec(ctx, `insert into gaps(key, pack, purpose, lookup_key, status)
		values($1,$2,'rule_lookup',$3,'open')`, "rule_lookup|"+key, p.Name, key); err != nil {
		t.Fatal(err)
	}
	out, err := e.Monitor.RecordTable(ctx, SearchReq{Pack: p, Purpose: "rule_lookup", Key: key, Kind: "rule"}, "mem-1")
	if err != nil || out.Class != Good || out.Via != "table" || out.LogID == 0 {
		t.Fatalf("RecordTable: %+v err %v", out, err)
	}
	var via, match, status, by string
	_ = e.Store.DB.QueryRow(ctx, "select via, match from search_log where id=$1", out.LogID).Scan(&via, &match)
	_ = e.Store.DB.QueryRow(ctx, "select status, resolved_by from gaps where key=$1", "rule_lookup|"+key).Scan(&status, &by)
	if via != "table" || match != Good || status != "resolved" || by != "mem-1" {
		t.Fatalf("search_log via %q match %q; gap %q by %q", via, match, status, by)
	}
}
