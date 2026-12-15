package meko

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// LocalDatapacks reads which datapacks are on this computer from where Meko's list says each one
// opens, and only from a Meko that has Cloud Sync: an older one can't move a datapack.
func TestLocalDatapacks(t *testing.T) {
	sync := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/settings/cloud-sync":
			if !sync {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"data": {"enabled": false}}`))
		case "/api/v1/datapacks":
			_, _ = w.Write([]byte(`{"data": [
				{"datapack_id": "11111111-1111-1111-1111-111111111111", "web_url": "/datapacks/11111111-1111-1111-1111-111111111111"},
				{"datapack_id": "22222222-2222-2222-2222-222222222222", "web_url": "https://cloud.example.com/datapacks/22222222-2222-2222-2222-222222222222"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/mcp", Token: "test-token", HTTP: srv.Client()}
	ids, can, err := c.LocalDatapacks(context.Background())
	if err != nil || !can || len(ids) != 1 || ids[0] != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("LocalDatapacks: %v %v %v", ids, can, err)
	}
	sync = false
	if ids, can, err := c.LocalDatapacks(context.Background()); err != nil || can || len(ids) != 0 {
		t.Fatalf("a Meko without Cloud Sync: %v %v %v", ids, can, err)
	}
}
