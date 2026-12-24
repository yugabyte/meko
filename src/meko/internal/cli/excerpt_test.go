package cli

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcerpt(t *testing.T) {
	pad := strings.Repeat("The team wrote notes on many things. ", 60)
	const answer = "Rollback takes ten minutes in staging."
	for name, c := range map[string]struct{ text, query, want, start string }{
		"short":       {"a\n b", "zzz", "a b", "a b"},
		"in the deep": {pad + answer + " " + pad, "How long does a rollback in staging take?", answer, "…"},
		"at the end":  {pad + answer, "rollback staging", answer, "…"},
		"at the top":  {answer + " " + pad, "rollback staging", answer, "Rollback"},
		"no word":     {pad, "zebra", "The team wrote", "The team"},
		"no spaces":   {strings.Repeat("é", 500), "zebra", "éé", "é"},
	} {
		got := excerpt(c.text, c.query)
		if !strings.Contains(got, c.want) || !strings.HasPrefix(got, c.start) || utf8.RuneCountInString(got) > 120 {
			t.Errorf("%s: %q", name, got)
		}
	}
}
