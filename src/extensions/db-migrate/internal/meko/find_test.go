package meko

import (
	"os"
	"path/filepath"
	"testing"
)

// Under a service's PATH, which has none of Meko's, Find still finds the meko Meko's installer linked.
func TestFindOffPath(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("PATH", t.TempDir())
	if got := Find(); got != "" {
		t.Fatalf("Find with no meko: %q", got)
	}
	app := filepath.Join(h, ".local", "share", "meko", "app", "current", "bin", "meko")
	_ = os.MkdirAll(filepath.Dir(app), 0o755)
	_ = os.WriteFile(app, []byte("#!/bin/sh\n"), 0o755)
	if got := Find(); got != app {
		t.Fatalf("Find: %q, want %q", got, app)
	}
	link := filepath.Join(h, ".local", "bin", "meko")
	_ = os.MkdirAll(filepath.Dir(link), 0o755)
	_ = os.WriteFile(link, []byte("#!/bin/sh\n"), 0o755)
	if got := Find(); got != link {
		t.Fatalf("Find: %q, want %q", got, link)
	}
}
