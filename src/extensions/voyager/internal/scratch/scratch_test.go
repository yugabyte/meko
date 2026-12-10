package scratch

import "testing"

func TestWithDB(t *testing.T) {
	got, err := WithDB("postgres://u:p%23ss@h:5432/postgres?sslmode=disable", "voyager_demo_x")
	if err != nil || got != "postgres://u:p%23ss@h:5432/voyager_demo_x?sslmode=disable" {
		t.Fatalf("encoded password: %q %v", got, err)
	}
	// An unescaped '#' starts a URL fragment: refuse instead of staying on the original database.
	if got, err := WithDB("postgres://u:p#ss@h:5432/postgres?sslmode=disable", "voyager_demo_x"); err == nil {
		t.Fatalf("an unescaped # must be an error, got %q", got)
	}
}
