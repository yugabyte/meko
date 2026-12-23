package knowledge

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrNoText is a file with no text to index: empty after extraction, or a PDF of images only.
var ErrNoText = errors.New("the file has no text to index")

// The text a file's chunks may hold in all: maxTextFactor times its size, or minTextCap for a small
// file (whose section prefixes can outweigh its text). Past it the rest is dropped, so a file that
// expands enormously (a hostile PDF, or Markdown with a huge heading over many tiny sections) can't
// fill the indexer's memory or the database.
const (
	maxTextFactor = 4
	minTextCap    = 1 << 20
)

// textCap is how much chunk text a file of size bytes may give.
func textCap(size int) int { return max(maxTextFactor*size, minTextCap) }

// Deadline is how long extracting and chunking a file may take: 2 minutes, plus 1 minute per
// 10 MB.
func Deadline(size int64) time.Duration {
	return 2*time.Minute + time.Duration(size/(10<<20))*time.Minute
}

// Read extracts a file's text and cuts it into chunks for embedding, by its type (its name's
// extension), with its title and facts. It returns ErrInvalid (wrapped, saying why) for
// bytes it can't read as their type, ErrNoText when there's no text, and ctx's error when ctx ends
// first. A parser that panics on a malformed file is an ErrInvalid too.
func Read(ctx context.Context, filename string, data []byte) (doc Document, err error) {
	if _, err = TypeOf(filename); err != nil {
		return Document{}, err
	}
	type result struct {
		doc Document
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r = result{err: invalid("%s couldn't be read: its contents are malformed", filepath.Base(filename))}
			}
			done <- r
		}()
		r.doc, r.err = extract(ctx, filename, data)
	}()
	select {
	case r := <-done:
		doc, err = r.doc, r.err
	case <-ctx.Done():
		// PDF extraction checks ctx every 1024 operators and Markdown's heading finder between
		// windows, so they mostly stop soon after; what runs meanwhile can't be stopped, and its
		// result is dropped.
		return Document{}, ctx.Err()
	}
	if err != nil {
		return Document{}, err
	}
	doc.Title = shorten(doc.Title, maxHeading) // it's embedded on the card
	doc.Chunks = capChunks(doc.Chunks, textCap(len(data)))
	if len(doc.Chunks) == 0 {
		return Document{}, ErrNoText
	}
	return doc, nil
}

// total is how many bytes of text chunks hold.
func total(chunks []Chunk) int {
	n := 0
	for _, c := range chunks {
		n += len(c.Text)
	}
	return n
}

// capChunks keeps the chunks while their text adds up to at most limit bytes.
func capChunks(chunks []Chunk, limit int) []Chunk {
	total := 0
	for i, c := range chunks {
		if total += len(c.Text); total > limit {
			return chunks[:i]
		}
	}
	return chunks
}

func extract(ctx context.Context, filename string, data []byte) (Document, error) {
	ext := Ext(filename)
	if ext == ".pdf" {
		text, title, err := pdfDocument(ctx, data, textCap(len(data)))
		if err != nil {
			return Document{}, err
		}
		return titledDocument(titleOr(title, filename), text), nil
	}
	if !utf8.Valid(data) {
		return Document{}, invalid("%s isn't UTF-8 text", filepath.Base(filename))
	}
	// Line ends become "\n": "\r\n", and a lone "\r" (classic Mac OS) too, or the file reads as one line.
	text := strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(string(data), bom), "\r\n", "\n"), "\r", "\n")
	switch ext {
	case ".csv":
		d := Document{Title: stem(filename), Text: cutText(text, maxIndexedText)}
		d.Chunks = layout("", text, packLines(text, ChunkSize, ChunkOverlap))
		return d, nil
	case ".md":
		title, sections, err := markdownSections(ctx, text)
		if err != nil {
			return Document{}, err
		}
		title = titleOr(title, filename)
		return sectionedDocument(title, sections, sectionChunks(title, sections)), nil
	case ".html", ".htm":
		title, sections, err := htmlSections(text)
		if err != nil {
			return Document{}, err
		}
		title = titleOr(title, filename)
		return sectionedDocument(title, sections, sectionChunks(title, sections)), nil
	case ".json":
		title, sections, ok := jsonSections(text)
		if !ok { // not JSON objects, or past jsonSections' limits: chunked as plain text is
			return titledDocument(stem(filename), text), nil
		}
		title = titleOr(title, filename)
		d := sectionedDocument(title, sections, recordChunks(title, sections))
		// No record has text ({"results": []}, [{}]): the file's text is all there is. Or the facts
		// its records share outweigh it, past the text cap: keep all its text.
		if len(d.Chunks) == 0 || total(d.Chunks) > textCap(len(data)) {
			return titledDocument(stem(filename), text), nil
		}
		return d, nil
	case ".xml":
		return titledDocument(stem(filename), text), nil
	}
	title, meta := textHeader(text)
	d := Document{Title: titleOr(title, filename), Meta: meta,
		Text: cutText(afterOpening(text, title, meta), maxIndexedText)}
	d.Chunks = textChunks(text)
	return d, nil
}

// titledDocument is a document with a title and no sections of its own (plain text, XML, a PDF).
func titledDocument(title, text string) Document {
	return Document{Title: title, Text: cutText(text, maxIndexedText),
		Chunks: textChunks(text)}
}

// sectionedDocument is a document of sections. The facts of a document's only section are its own.
func sectionedDocument(title string, sections []section, chunks []Chunk) Document {
	d := Document{Title: title, Chunks: chunks}
	if len(sections) == 1 && len(sections[0].path) == 0 {
		d.Meta = sections[0].meta
		sections = []section{{text: sections[0].text}}
	}
	d.Text = sectionsText(sections)
	return d
}

// titleOr is title, or when it's blank, the file's name (stem).
func titleOr(title, filename string) string {
	if strings.TrimSpace(title) == "" {
		return stem(filename)
	}
	return title
}

// stem is a file's name without its folder or extension, the title of a document that names none.
func stem(filename string) string {
	return strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
}

// maxOpening is the most lines a text file's opening block may have for its lines after the first
// to be its meta line: a headline over a byline and a date, not a paragraph or a stanza.
const maxOpening = 4

// textHeader is plain text's title and meta line. The title is its first line that isn't blank,
// trimmed, when it's at most maxHeading characters; else there's none. The meta line is the rest
// of its opening block, the lines up to the first blank line ("TechCrunch · Alice · 2023-10-31"),
// joined by "; " while they fit in maxMeta, but only when that block has 2 to maxOpening lines, a
// blank line after it and every line at most maxHeading characters, so prose isn't taken for one.
// URLs are left out: they'd fill the line without naming anything a question asks for.
func textHeader(text string) (title, meta string) {
	var block []string
	rest := strings.TrimLeft(text, " \t\n")
	for rest != "" {
		line, after, found := strings.Cut(rest, "\n")
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if runes(line) > maxHeading {
			if len(block) == 0 {
				return "", ""
			}
			return block[0], ""
		}
		if block = append(block, line); len(block) > maxOpening {
			return block[0], ""
		}
		if !found { // the whole file is this block: no body under it
			return block[0], ""
		}
		rest = after
	}
	if len(block) == 0 {
		return "", ""
	}
	var parts []string
	used := 0
	for _, l := range block[1:] {
		if isURL(l) {
			continue
		}
		n := runes(l)
		if used > 0 {
			n += 2
		}
		if used+n > maxMeta {
			break
		}
		used += n
		parts = append(parts, l)
	}
	return block[0], strings.Join(parts, "; ")
}

// isURL says whether a line is a lone URL.
func isURL(line string) bool {
	return !strings.ContainsAny(line, " \t") && strings.Contains(line, "://")
}

// cutText is text cut at limit bytes, on a rune boundary.
func cutText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
