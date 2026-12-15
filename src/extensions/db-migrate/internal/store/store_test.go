package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The database and its -wal and -shm are owner-only, a new one and one made before alike.
func TestOpenOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "factory.db")
	for _, f := range []string{path, path + "-wal"} {
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(context.Background(), "insert into runs(label) values('r')"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := fi.Mode().Perm(); m != 0o600 {
			t.Errorf("%s is %o, want 600", filepath.Base(f), m)
		}
	}
}

// Reset empties the queue in one transaction.
func TestReset(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{"insert into runs(label) values('r')", "insert into projects(name) values('p')",
		"insert into events(kind) values('k')"} {
		if _, err := st.DB.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Reset(ctx, true); err != nil {
		t.Fatal(err)
	}
	var runs, projects int
	_ = st.DB.QueryRow(ctx, "select (select count(*) from runs), (select count(*) from projects)").Scan(&runs, &projects)
	if runs != 0 || projects != 1 {
		t.Errorf("after Reset(keepPacks): %d runs, %d projects; want 0, 1", runs, projects)
	}
	if err := st.Reset(ctx, false); err != nil {
		t.Fatal(err)
	}
	_ = st.DB.QueryRow(ctx, "select count(*) from projects").Scan(&projects)
	if projects != 0 {
		t.Errorf("after Reset: %d projects", projects)
	}
}
