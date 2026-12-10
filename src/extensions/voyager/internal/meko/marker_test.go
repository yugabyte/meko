package meko

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMarkerRoundTrip(t *testing.T) {
	m := Marker{Kind: "rule", Attrs: map[string]string{"sig": "sqlserver:proc:pattern=cursor+temp_table", "v": "2", "scope": "private",
		"mig": "demo/billing", "art": "sha256:abc"}, Summary: "Cursor loops become set-based UPDATEs"}
	s := m.String()
	if s != "[mf:rule sig=sqlserver:proc:pattern=cursor+temp_table v=2 scope=private mig=demo/billing art=sha256:abc] Cursor loops become set-based UPDATEs" {
		t.Fatalf("format: %s", s)
	}
	got := ParseMarkers("prefix text " + s)
	if len(got) != 1 || got[0].Attrs["sig"] != m.Attrs["sig"] || got[0].Summary != m.Summary || got[0].Attrs["art"] != "sha256:abc" {
		t.Fatalf("parse: %+v", got)
	}
}

func TestUnwrap(t *testing.T) {
	raw, _, err := unwrap("t", `{"result":"{\"id\":\"x\"}"}`)
	if err != nil || string(raw) != `{"id":"x"}` {
		t.Fatalf("wrapped: %s %v", raw, err)
	}
	if _, _, err := unwrap("t", `{"error":"conversation_id_required","detail":"pass it"}`); err == nil {
		t.Fatal("tool errors must surface")
	}
}

func TestFakeSearchAndPromote(t *testing.T) {
	f, err := NewFake(filepath.Join(t.TempDir(), "m.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, _ := f.DatapackCreate(ctx, "", "x")
	money, _, _, _ := f.MemoryAdd(ctx, p, "", "[mf:rule sig=sqlserver:type:money v=1 scope=global] money", nil)
	_, _, _, _ = f.MemoryAdd(ctx, p, "", "[mf:rule sig=sqlserver:type:smallmoney v=1 scope=global] smallmoney", nil)
	r, _ := f.ContextSearch(ctx, p, "", "[mf:rule sig=sqlserver:type:money]", 10)
	if len(r.Results.Memory) == 0 || r.Results.Memory[0].ID != money {
		t.Fatalf("exact signature should rank first: %+v", r.Results.Memory)
	}
	_ = f.MemoryPromote(ctx, p, "", []string{money})
	r, _ = f.ContextSearch(ctx, p, "", "[mf:rule sig=sqlserver:type:money]", 10)
	for _, h := range r.Results.Memory {
		if h.ID == money {
			t.Fatal("promoted memories leave the memory store, as in live Meko")
		}
	}
}
