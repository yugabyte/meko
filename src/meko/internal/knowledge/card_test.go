package knowledge

import (
	"context"
	"strings"
	"testing"
)

func read(t *testing.T, name, data string) Document {
	t.Helper()
	d, err := Read(context.Background(), name, []byte(data))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

func TestCards(t *testing.T) {
	long := strings.Repeat("Ünïcode words here. ", 100)
	for _, c := range []struct{ name, file, data, title, meta, text, card string }{
		{"a text file with a byline", "a.txt", "Rates rise\nExample Wire · Alice · 2026-01-02\n\nThe bank moved.\n\nMore.",
			"Rates rise", "Example Wire · Alice · 2026-01-02", "The bank moved.\n\nMore.",
			"Rates rise\nExample Wire · Alice · 2026-01-02\nThe bank moved.\n\nMore."},
		{"a text file with a title", "a.txt", "\n Notes \n\nThe body.", "Notes", "", "The body.", "Notes\nThe body."},
		{"a text file of one line", "a.txt", "Only this", "Only this", "", "", "Only this"},
		{"a text file without a title", "log.txt", strings.Repeat("x", 300), "log", "", strings.Repeat("x", 300),
			"log\n" + strings.Repeat("x", 300)},
		{"a JSON record", "a.json", `{"title": "Rates", "source": "Example Wire", "body": "The bank\nmoved."}`,
			"Rates", "source: Example Wire", "The bank\nmoved.", "Rates\nsource: Example Wire\nThe bank\nmoved."},
		{"Markdown", "a.md", "# Ops\n\nIntro.\n\n## Backups\n\nNightly.", "a", "", "Ops\nIntro.\n\nBackups\nNightly.",
			"a\nOps\nIntro.\n\nBackups\nNightly."},
		{"a CSV", "people.csv", "name,team\nada,core", "people", "", "name,team\nada,core", "people\nname,team\nada,core"},
	} {
		d := read(t, c.file, c.data)
		if d.Title != c.title || d.Meta != c.meta || d.Text != c.text || d.Card() != c.card {
			t.Errorf("%s: title %q, meta %q, text %q, card %q", c.name, d.Title, d.Meta, d.Text, d.Card())
		}
	}
	card := read(t, "a.txt", "T\n\n"+long).Card()
	if want := "T\n" + strings.TrimSpace(string([]rune(long)[:cardText])); card != want {
		t.Errorf("a long file's card: %q", card)
	}
}

// Every chunk's prefix and overlap put a file's text back together, but for blank space.
func TestChunkLayout(t *testing.T) {
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	var varied strings.Builder
	for i := range 900 {
		varied.WriteString([]string{"ünï ", "a ", "words\n", "日本語", "paragraph.\n\n", "the the the "}[i*i%6])
	}
	for name, text := range map[string]string{
		"varied": varied.String(), "one character": strings.Repeat("[", 5000), "short lines": strings.Repeat("ab\n", 3000),
		"no spaces": strings.Repeat("日本", 2000), "periodic": strings.Repeat("one two ", 900),
	} {
		for _, file := range []string{"f.xml", "f.csv"} {
			d := read(t, file, text)
			var b strings.Builder
			for i, c := range d.Chunks {
				if c.Text[:c.Prefix] != "Document: f\n\n" || i == 0 && c.Overlap != 0 {
					t.Fatalf("%s %s chunk %d: %+v", file, name, i, c)
				}
				b.WriteString(c.Text[c.Prefix+c.Overlap:])
			}
			if got, want := squash(b.String()), squash(text); got != want {
				t.Errorf("%s %s: %d characters back, want %d", file, name, len(got), len(want))
			}
		}
	}
}
