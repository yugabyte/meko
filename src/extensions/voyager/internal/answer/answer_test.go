package answer

import "testing"

// A shared policy may point the provider key only at an ANTHROPIC_* variable.
func TestProviderKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	t.Setenv("MEKO_TOKEN", "test-token")
	for ref, want := range map[string]string{
		"env:ANTHROPIC_API_KEY": "test-key", "env:MEKO_TOKEN": "", "env:HOME": "", "test-key": "", "": "",
	} {
		if got := ProviderKey(ref); got != want {
			t.Errorf("ProviderKey(%q) = %q, want %q", ref, got, want)
		}
	}
}
