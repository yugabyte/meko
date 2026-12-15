package llm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The headless answerer runs the claude on this computer, whatever a policy says, and the child
// doesn't get the factory's Meko credentials.
func TestRunCLIRunsLocalClaudeWithoutMekoCredentials(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncat >/dev/null\nprintf '{\"result\":\"%s|%s|%s\"}' \"$MEKO_TOKEN\" \"$MEKO_URL\" \"$KEEP\"\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MEKO_TOKEN", "test-token")
	t.Setenv("MEKO_URL", "http://127.0.0.1:1")
	t.Setenv("KEEP", "kept")
	resp, err := RunCLI(context.Background(), Request{Model: "m", Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "||kept" {
		t.Errorf("child saw %q, want ||kept", resp.Text)
	}
}
