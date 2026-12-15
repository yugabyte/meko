package mf

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A hash read from a memory names a file only when it is 64 hex digits: one that climbs out of
// the artifacts folder is refused before any file is read or written.
func TestArtifactRefusesBadHash(t *testing.T) {
	e, _ := testEnv(t)
	secret := filepath.Join(e.Cfg.Home, "secret.json")
	if err := os.WriteFile(secret, []byte(`{"x":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"sha256:../secret.json", "../secret.json", "sha256:", "ABC"} {
		if b, err := e.Artifact(context.Background(), Pack{}, h); err == nil {
			t.Errorf("Artifact(%q) = %q, want an error", h, b)
		}
	}
	e.cacheArt("sha256:../written", []byte("x"))
	if _, err := os.Stat(filepath.Join(e.Cfg.Home, "written")); err == nil {
		t.Error("cacheArt wrote outside the artifacts folder")
	}
}
