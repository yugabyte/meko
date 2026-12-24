package knowledge

import (
	"strings"
	"unicode/utf8"
)

// Document is what's read from a file: what it's called, its text, and its chunks.
type Document struct {
	Title string // the file's own title, else its name
	Meta  string // a line of short facts about it (a source, a date), "" with none
	// Text is its text without the title and facts above, its headings each on a line of their own,
	// up to maxIndexedText.
	Text   string
	Chunks []Chunk
}

// Chunk is a piece of a file's text as it's embedded and searched: a prefix naming the document,
// then the text. Prefix and Overlap let the chunks be put back together (memory's rebuild).
type Chunk struct {
	Text    string
	Prefix  int // how many of Text's first bytes are the prefix
	Overlap int // how many bytes after the prefix repeat the end of the chunk before
}

// Untitled is a document named by its file name, with text already extracted.
func Untitled(filename, text string) Document {
	return Document{Title: stem(filename), Text: cutText(text, maxIndexedText)}
}

const (
	// cardText is how much of a file's text its card holds, in characters. With the title and facts
	// it fits what all-MiniLM-L6-v2 reads, 256 tokens.
	cardText = 600
	// maxIndexedText is how much of a file's text, in bytes, whole-file keyword search indexes: more
	// would hold the database's one writer too long. The rest is found by its chunks.
	maxIndexedText = 4 << 20
)

// Card is a short description of the document, embedded as one vector: its title, its facts and
// how its text starts. Search finds what a file is about by it.
func (d Document) Card() string {
	head := d.Text
	if r := []rune(cutText(head, cardText*4)); len(r) > cardText { // a character is at most 4 bytes
		head = string(r[:cardText])
	} else {
		head = string(r)
	}
	return strings.TrimSpace(d.Heading() + "\n" + head)
}

// Heading is the title with the facts under it.
func (d Document) Heading() string { return strings.TrimSpace(d.Title + "\n" + d.Meta) }

// sectionsText is sections as one text, each under its own heading and facts, up to maxIndexedText.
func sectionsText(sections []section) string {
	var b strings.Builder
	for _, s := range sections {
		if b.Len() >= maxIndexedText {
			break
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		if len(s.path) > 0 {
			b.WriteString(s.path[len(s.path)-1] + "\n")
		}
		if s.meta != "" {
			b.WriteString(s.meta + "\n")
		}
		b.WriteString(strings.TrimSpace(cutText(s.text, maxIndexedText)))
	}
	return cutText(strings.TrimSpace(b.String()), maxIndexedText)
}

// afterOpening is a text file's text under what textHeader took from its top: the title's line, or
// the whole opening block when it gave a meta line.
func afterOpening(text, title, meta string) string {
	if title == "" {
		return text
	}
	rest := strings.TrimLeft(text, " \t\n")
	if meta != "" {
		_, rest, _ = strings.Cut(rest, "\n") // the title, then the lines up to the blank one
		for {
			line, after, found := strings.Cut(rest, "\n")
			if strings.TrimSpace(line) == "" || !found {
				return strings.TrimSpace(after)
			}
			rest = after
		}
	}
	_, rest, _ = strings.Cut(rest, "\n")
	return strings.TrimSpace(rest)
}

// layout is texts, cut in order from body, as chunks under prefix. Each is found in body from at
// most ChunkOverlap characters before the end of the one before, to see how much of it repeats that
// one's end. One that doesn't go on past that end repeats it whole, unless the same text comes next: then
// it's that, such as a heading the paragraph before ends with.
func layout(prefix, body string, texts []string) []Chunk {
	out := make([]Chunk, len(texts))
	start, end := -1, 0
	for i, t := range texts {
		c := Chunk{Text: prefix + t, Prefix: len(prefix)}
		from := end
		for n := 0; n < ChunkOverlap && from > start+1; n++ {
			_, w := utf8.DecodeLastRuneInString(body[:from])
			from -= w
		}
		at := strings.Index(body[from:], t)
		if at >= 0 && from+at < end && from+at+len(t) <= end {
			rest := strings.TrimLeft(body[end:], " \t\r\n")
			if strings.HasPrefix(rest, t) {
				from, at = len(body)-len(rest), 0
			}
		}
		if at >= 0 {
			start = from + at
			c.Overlap = min(max(end-start, 0), len(t))
			end = max(end, start+len(t))
		}
		out[i] = c
	}
	return out
}
