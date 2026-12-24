package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// Chunks is Read's chunks' texts.
func Chunks(ctx context.Context, name string, data []byte) ([]string, error) {
	d, err := Read(ctx, name, data)
	return texts(d.Chunks), err
}

func texts(chunks []Chunk) []string {
	out := make([]string, len(chunks))
	for i, c := range chunks {
		out[i] = c.Text
	}
	return out
}

// chunksOf is a file's chunks, failing the test on an error.
func chunksOf(t *testing.T, name, data string) []string {
	t.Helper()
	got, err := Chunks(context.Background(), name, []byte(data))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return got
}

// checkPlain fails unless the chunks fit in ChunkSize and none has a prefix.
func checkPlain(t *testing.T, name string, chunks []Chunk) {
	t.Helper()
	if len(chunks) == 0 {
		t.Fatalf("%s: no chunks", name)
	}
	for i, c := range chunks {
		if c.Prefix != 0 || strings.Contains(c.Text, "Document: ") {
			t.Errorf("%s chunk %d has a prefix: %.120q", name, i, c.Text)
		}
		if runes(c.Text) > ChunkSize {
			t.Errorf("%s chunk %d has %d characters", name, i, runes(c.Text))
		}
	}
}

func TestTextTitle(t *testing.T) {
	body := words(600, "market")
	long := strings.Repeat("A sentence that runs on. ", 10) // 250 characters on its first line
	for _, c := range []struct{ file, text, title, start string }{
		{"a1b2.txt", "\n\n  Fed holds rates steady  \n" + body, "Fed holds rates steady", "Fed holds rates steady"},
		{"notes.txt", long + "\n" + body, "notes", "A sentence"},
		{"log.text", "Build log\nok", "Build log", "Build log\nok"},
	} {
		d := read(t, c.file, c.text)
		checkPlain(t, c.file, d.Chunks)
		if d.Title != c.title || !strings.HasPrefix(d.Chunks[0].Text, c.start) { // the text is kept whole
			t.Errorf("%s: title %q, first chunk %.80q", c.file, d.Title, d.Chunks[0].Text)
		}
	}
}

// A blank title found in a file falls back to the file's name; a padded one is kept as it is.
func TestBlankTitleFallsBack(t *testing.T) {
	got := chunksOf(t, "runbook.md", "---\ntitle: \"  \"\n---\nText.")
	if len(got) != 1 || got[0] != "Document: runbook\n\nText." {
		t.Errorf("a blank front matter title: %q", got)
	}
	got = chunksOf(t, "runbook.md", "---\ntitle: \" Ops \"\n---\nText.")
	if len(got) != 1 || got[0] != "Document:  Ops \n\nText." {
		t.Errorf("a padded front matter title: %q", got)
	}
}

// A file named only by its extension has no title: its chunks get no "Document:" line.
func TestNoTitle(t *testing.T) {
	for _, f := range []struct{ name, data string }{
		{".csv", "name,city\nAda,London"},
		{".txt", strings.Repeat("x", 300)}, // a first line too long to be a title
		{".xml", "<a>b</a>"},
		{".json", `{"k": "v"}`},
		{" .csv", "name,city\nAda,London"}, // a name of spaces only
	} {
		for _, c := range chunksOf(t, f.name, f.data) {
			if strings.Contains(c, "Document:") {
				t.Errorf("%q: a chunk with an empty title: %.80q", f.name, c)
			}
		}
	}
}

// A text file's opening block (a headline over a byline) names it: the first line is its title, the
// others its meta line, without URLs. Prose, a long block or a lone block gives a title only.
func TestTextHeader(t *testing.T) {
	body := words(400, "story")
	article := "Apple unveils new chips\nTechCrunch · Alice · 2023-10-31T17:21:47+00:00 · technology\n" +
		"https://example.com/2023/10/31/apple-chips\n\n" + body
	d := read(t, "a.txt", article)
	checkPlain(t, "article", d.Chunks)
	if d.Title != "Apple unveils new chips" || d.Meta != "TechCrunch · Alice · 2023-10-31T17:21:47+00:00 · technology" ||
		!strings.HasPrefix(d.Chunks[0].Text, "Apple unveils new chips\nTechCrunch") ||
		!strings.Contains(d.Chunks[0].Text, "https://example.com") {
		t.Errorf("article: title %q, meta %q, first chunk %.200q", d.Title, d.Meta, d.Chunks[0].Text)
	}

	for name, c := range map[string]struct{ text, meta string }{
		"two facts":           {"Title\nThe Daily\n2023-10-02\n\n" + body, "The Daily; 2023-10-02"},
		"title only":          {"Title\n\n" + body, ""},
		"no blank line after": {"Title\nThe Daily", ""},
		"block too long":      {"Title\na\nb\nc\nd\n\n" + body, ""},
		"a long line in it":   {"Title\n" + strings.Repeat("prose ", 50) + "\n\n" + body, ""},
		"only urls":           {"Title\nhttps://example.com/x\n\n" + body, ""},
		"meta cap": {"Title\n" + strings.Repeat("m", 150) + "\n" + strings.Repeat("n", 150) + "\n\n" + body,
			strings.Repeat("m", 150)},
	} {
		if d := read(t, "t.txt", c.text); d.Title != "Title" || d.Meta != c.meta {
			t.Errorf("%s: title %q, meta %q, want meta %q", name, d.Title, d.Meta, c.meta)
		}
	}
}

func TestXMLAndCSVTitles(t *testing.T) {
	d := read(t, "feed.xml", "<feed>"+words(500, "<item>x</item>")+"</feed>")
	checkPlain(t, "xml", d.Chunks)
	if d.Title != "feed" {
		t.Errorf("xml title %q", d.Title)
	}

	d = read(t, "people.csv", "name,city\n"+strings.Repeat("Ada Lovelace,London\n", 300))
	checkPlain(t, "csv", d.Chunks)
	if d.Title != "people" {
		t.Errorf("csv title %q", d.Title)
	}
	for _, c := range d.Chunks {
		for _, line := range strings.Split(c.Text, "\n") {
			if line != "name,city" && line != "Ada Lovelace,London" {
				t.Fatalf("a csv chunk cuts a line: %q", line)
			}
		}
	}
}

func TestJSONArticle(t *testing.T) {
	para := func(w string) string { return words(120, w) }
	article := fmt.Sprintf(`{"source": "The Daily", "Headline": "Rates  steady", "published_at": "2023-10-02",
"rank": 3, "live": false, "body": %q, "url": null}`, para("alpha")+"\n\n"+para("beta")+"\n\n"+para("gamma"))
	d := read(t, "x.json", article)
	checkPlain(t, "article", d.Chunks)
	got := texts(d.Chunks)
	// The title and facts are in the text once, at its top.
	const head = "Rates steady\nsource: The Daily; published_at: 2023-10-02; rank: 3; live: false"
	joined := strings.Join(got, "\n")
	if !strings.HasPrefix(got[0], head) || strings.Count(joined, "Rates steady") != 1 {
		t.Errorf("the title and facts: %.200q", joined)
	}
	if strings.Contains(joined, `\n`) || strings.Contains(joined, "url") {
		t.Errorf("escapes or nulls left in the text: %.200q", joined)
	}
	for _, c := range got { // cut at paragraphs: each chunk's text starts a paragraph
		body := strings.TrimSpace(strings.TrimPrefix(c, head))
		if body != "" && !strings.HasPrefix(body, "alpha") && !strings.HasPrefix(body, "beta") &&
			!strings.HasPrefix(body, "gamma") {
			t.Errorf("a chunk starts mid-paragraph: %.80q", body)
		}
	}
}

func TestJSONRecords(t *testing.T) {
	story := words(90, "story") // too long for the meta line, and long enough for a section of its own
	arr := fmt.Sprintf(`[{"title": "One", "source": "A", "text": %q},
{"title": "Two", "text": %q}, {"text": %q, "tags": ["x", "y"]}, {"title": "Three", "source": "B"}]`,
		story, story, story)
	got := chunksOf(t, "stories.json", arr)
	want := []string{
		"stories\nOne\nsource: A\n\n" + story,
		"Two\n\n" + story,
		story + "\n\ntags: x, y",
		"Three\n\ntitle: Three\nsource: B", // short fields only
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("records:\n%q\nwant\n%q", got, want)
	}

	wrapped := fmt.Sprintf(`{"name": "Feed", "source": "Wire", "meta": {"page": 2}, "articles": [
{"headline": "Up", "body": %q}, {"headline": "Down", "body": %q}]}`, story, story)
	got = chunksOf(t, "feed.json", wrapped)
	want = []string{
		"Feed\n\nsource: Wire\nmeta.page: 2",
		"Up\nsource: Wire\n\n" + story,
		"Down\nsource: Wire\n\n" + story,
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("wrapped records:\n%q\nwant\n%q", got, want)
	}

	// Nested values are written by path, a nested long string under its path; field order is kept.
	long := words(30, "detail")
	// An article whose list of objects holds little of its text is one record, not a list of them.
	nested := fmt.Sprintf(`{"title": "T", "z": {"b": 1, "a": {"note": %q}}, "authors": [{"name": "Ada"}]}`, long)
	got = chunksOf(t, "n.json", nested)
	if len(got) != 1 || got[0] != "T\n\nz.b: 1\n\nz.a.note:\n"+long+"\n\nauthors.name: Ada" {
		t.Errorf("nested: %q", got)
	}
}

// Small records share chunks: written out whole, a blank line apart, under the wrapper's facts,
// so the file's chunks hold about its own size, not a chunk per record.
func TestJSONSmallRecordsPacked(t *testing.T) {
	const tag = "a short label for the record, of the kind a feed gives every item it lists"
	var b strings.Builder
	b.WriteString(`{"source": "Example Wire", "status": "ok", "results": [`)
	for i := 0; i < 5000; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id": %d, "tag": "%s"}`, i, tag)
	}
	b.WriteString("]}")
	data := b.String()
	d := read(t, "results.json", data)
	checkPlain(t, "packed", d.Chunks)
	got := texts(d.Chunks)
	if got[0] != "results\n\nsource: Example Wire\nstatus: ok" ||
		!strings.HasPrefix(got[1], "source: Example Wire; status: ok\n\nid: 0") {
		t.Errorf("the wrapper's fields: %q", got[0])
	}
	if !strings.Contains(got[1], "id: 0\ntag: "+tag+"\n\nid: 1\ntag: "+tag) {
		t.Errorf("records aren't packed: %.120q", got[1])
	}
	if n := len(strings.Join(got, "")); n > 2*len(data) || len(got) > len(data)/ChunkSize*2 {
		t.Errorf("%d chunks, %d bytes, from a %d-byte file", len(got), n, len(data))
	}
	if last := got[len(got)-1]; !strings.Contains(last, "id: 4999") {
		t.Errorf("the last record is missing: %.120q", last)
	}

	// Records so small they'd pass the value budget are chunked as the file's text.
	tiny := "[" + strings.Repeat(`{"id": 1, "tag": "a"},`, 5000) + `{"id": 1, "tag": "a"}]`
	d = read(t, "tiny.json", tiny)
	checkPlain(t, "tiny records", d.Chunks)
	if d.Title != "tiny" || !strings.HasPrefix(d.Chunks[0].Text, "[{\"id\": 1") {
		t.Errorf("tiny records aren't the file's text: title %q, %.80q", d.Title, d.Chunks[0].Text)
	}
}

// A JSON string's escaped line ends ("\r\n", "\r") are line breaks, so its paragraphs are cut at.
func TestJSONEscapedLineEnds(t *testing.T) {
	para := words(120, "alpha")
	for name, sep := range map[string]string{"crlf": `\r\n\r\n`, "cr": `\r\r`} {
		data := `{"title": "T", "body": "` + para + sep + para + sep + para + `", "note": "a\rb"}`
		got := chunksOf(t, "x.json", data)
		if joined := strings.Join(got, "\n"); strings.Contains(joined, "\r") {
			t.Errorf("%s: a CR is left: %.120q", name, joined)
		}
		for _, c := range got {
			body := strings.TrimSpace(strings.TrimPrefix(c, "T\n"))
			if body != "T" && !strings.HasPrefix(body, "alpha") && !strings.HasPrefix(body, "note") {
				t.Errorf("%s: a chunk starts mid-paragraph: %.80q", name, body)
			}
		}
	}
}

// The title by shape: a file of one record, whether a top-level object, an array of one or a
// wrapper of one, takes its title; a wrapper's own title comes before it, and the record's is kept too.
func TestJSONOneRecord(t *testing.T) {
	body := words(90, "story")
	for name, data := range map[string]string{
		"object":     fmt.Sprintf(`{"title": "Solo", "body": %q}`, body),
		"array":      fmt.Sprintf(`[{"title": "Solo", "body": %q}]`, body),
		"wrapper":    fmt.Sprintf(`{"items": [{"title": "Solo", "body": %q}]}`, body),
		"wrapper of": fmt.Sprintf(`{"name": "Feed", "items": [{"title": "Solo", "body": %q}]}`, body),
	} {
		title, head := "Solo", "Solo"
		if name == "wrapper of" {
			title, head = "Feed", "Feed\nSolo"
		}
		d := read(t, "f.json", data)
		if len(d.Chunks) != 1 || d.Title != title || d.Chunks[0].Text != head+"\n\n"+body {
			t.Errorf("%s: title %q, %q", name, d.Title, texts(d.Chunks))
		}
	}
}

// A wrapper's short fields that don't fit on a record's meta line are still in a chunk: the
// wrapper's own section holds all of them.
func TestJSONSharedFactsKept(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, `"fact%d": "a value of thirty characters %d", `, i, i)
	}
	fmt.Fprintf(&b, `"items": [{"title": "A", "body": %q}, {"title": "B", "body": %q}]}`, words(90, "x"), words(90, "y"))
	joined := strings.Join(chunksOf(t, "w.json", b.String()), "\n")
	for i := 0; i < 10; i++ {
		if f := fmt.Sprintf("fact%d: a value of thirty characters %d", i, i); !strings.Contains(joined, f) {
			t.Errorf("%q is in no chunk", f)
		}
	}
}

// Objects with no text at all are chunked as the file's text, not failed for having none.
func TestJSONNoRecordText(t *testing.T) {
	for _, data := range []string{`{"results": [], "next": null}`, `[{}]`, `[{"a": null}, {}]`} {
		got := chunksOf(t, "e.json", data)
		if len(got) != 1 || got[0] != data {
			t.Errorf("%s: %q", data, got)
		}
	}
}

// Records as workplace tools export them: nested lists of values and of objects (labels,
// reviewers, related pages) are "path: value" lines in the record's text, beside its long body,
// and the record isn't mistaken for a list of its reviewers.
func TestJSONNestedRecord(t *testing.T) {
	body := words(120, "launch")
	page := fmt.Sprintf(`{"title": "Q3 launch plan", "space": "ENG", "author": "Alice", "created_at": "2026-01-02",
"labels": ["launch", "q3"], "reviewers": [{"name": "Bob", "role": "lead"}, {"name": "Cara"}],
"related_pages": [{"title": "Spec", "url": "https://example.com/spec"}], "body": %q}`, body)
	d := read(t, "page.json", page)
	checkPlain(t, "page", d.Chunks)
	joined := strings.Join(texts(d.Chunks), "\n")
	for _, w := range []string{"Q3 launch plan\nspace: ENG; author: Alice; created_at: 2026-01-02",
		"labels: launch, q3", "reviewers.name: Bob\nreviewers.role: lead\nreviewers.name: Cara",
		"related_pages.title: Spec\nrelated_pages.url: https://example.com/spec", body[:200]} {
		if !strings.Contains(joined, w) {
			t.Errorf("page chunks lack %q:\n%s", w, joined)
		}
	}

	// A short message whose one list of objects outweighs its text is read as a wrapper of them,
	// but nothing is lost: its own fields are a section, and its records are packed under it.
	msg := `{"channel": "eng", "user": "Alice", "text": "Ship it on Friday?", "reactions": [
{"name": "thumbsup", "users": ["Bob", "Cara", "Dan"], "count": 3}, {"name": "eyes", "users": ["Erin"], "count": 1}]}`
	joined = strings.Join(chunksOf(t, "msg.json", msg), "\n")
	for _, w := range []string{"channel: eng", "user: Alice", "text: Ship it on Friday?", "name: thumbsup",
		"users: Bob, Cara, Dan", "name: eyes"} {
		if !strings.Contains(joined, w) {
			t.Errorf("message chunks lack %q:\n%s", w, joined)
		}
	}
}

// The title is kept when the first record has no text.
func TestJSONTitleAfterEmptyRecord(t *testing.T) {
	body := words(500, "story")
	got := chunksOf(t, "a.json", fmt.Sprintf(
		`{"title": "Q3 report", "items": [{"note": null}, {"body": %q}, {"body": %q}]}`, body, body))
	if !strings.HasPrefix(got[0], "Q3 report") || strings.Count(strings.Join(got, "|"), "Q3 report") != 1 {
		t.Errorf("the title: %.80q", got[0])
	}
}

// One very long key is written before each value under it, so it's bounded: the file is read as text.
func TestJSONLongKey(t *testing.T) {
	fields := strings.Repeat(`"k": 1, `, 3000) + `"k": 1`
	for name, data := range map[string]string{
		"nested":   `{"` + strings.Repeat("k", 300_000) + `": {` + fields + `}}`,
		"no text":  `{"` + strings.Repeat("k", 300_000) + `": {` + strings.ReplaceAll(fields, "1", "null") + `}}`,
		"in a row": `[{"` + strings.Repeat("k", 300_000) + `": [{` + fields + `}]}, {"a": 1}]`,
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, _, ok := jsonSections(data); ok {
			t.Errorf("%s: read as records", name)
		}
		runtime.ReadMemStats(&after)
		if n := after.TotalAlloc - before.TotalAlloc; n > 64<<20 {
			t.Errorf("%s: %d MiB allocated for a %d-byte file", name, n>>20, len(data))
		}
	}
}

// A title without end is cut: it's embedded whole on the card.
// A short line is kept as text of its own, though the paragraph before it ends with the same words.
func TestShortLineAfterItsWords(t *testing.T) {
	d := read(t, "a.txt", "Title\n\n"+words(250, "step")+" then Rollback\n\nRollback\n\n"+words(250, "last")+"\n")
	found := false
	for _, c := range d.Chunks {
		if c.Text == "Rollback" {
			found = true
			if c.Overlap != 0 {
				t.Errorf("the line counts as %d bytes of the chunk before", c.Overlap)
			}
		}
	}
	if !found {
		t.Error("the line isn't a chunk of its own")
	}
}

// A chunk that only repeats the one before stays a repeat, though its words come again far on: the
// chunks between keep their place.
func TestRepeatStaysInPlace(t *testing.T) {
	closing := "that is how the night crew leaves it"
	first, between, last := words(200, "step")+closing, words(150, "other")+"stop", closing+" once more"
	body := first + "\n\n" + between + "\n\n" + between[100:] + "\n\n" + last
	got := layout("", body, []string{first, closing, between, between[100:], last})
	for i, want := range []int{0, len(closing), 0, 0, 0} {
		if got[i].Overlap != want {
			t.Errorf("chunk %d repeats %d bytes, want %d", i, got[i].Overlap, want)
		}
	}
	// Its place decides what the next ones repeat.
	got = layout("", body, []string{first, closing, between, between[len(between)-50:] + "\n\n" + between[100:]})
	if got[3].Overlap != 50 {
		t.Errorf("the chunk after a repeat repeats %d bytes, want 50", got[3].Overlap)
	}
}

func TestLongTitleCut(t *testing.T) {
	long := strings.Repeat("title ", 100_000)
	for name, data := range map[string]string{
		"a.html": "<html><head><title>" + long + "</title></head><body><p>Text.</p></body></html>",
		"a.md":   "---\ntitle: " + long + "\n---\nText.",
	} {
		if d := read(t, name, data); runes(d.Title) > maxHeading || runes(d.Card()) > 2*maxHeading {
			t.Errorf("%s: a title of %d characters, a card of %d", name, runes(d.Title), runes(d.Card()))
		}
	}
}

func TestJSONFallsBack(t *testing.T) {
	deep := strings.Repeat("[", maxJSONDepth+1) + strings.Repeat("]", maxJSONDepth+1)
	deepObj := strings.Repeat(`{"a":`, maxJSONDepth) + "1" + strings.Repeat("}", maxJSONDepth) // 65 levels
	for name, data := range map[string]string{
		"invalid":      `{"title": "x", `,
		"trailing":     `{"title": "x"} {"title": "y"}`,
		"scalar":       `"just a string"`,
		"numbers":      `[1, 2, 3]`,
		"mixed":        `[{"title": "x"}, 2]`,
		"deep":         deep,
		"deep objects": deepObj,
		"empty array":  `[]`,
	} {
		got := chunksOf(t, "f.json", data)
		want := texts(titledDocument("f", data).Chunks)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %q, want the raw chunks %q", name, got, want)
		}
	}
	// maxJSONDepth levels, and no more, are read.
	if _, err := parseJSON(strings.Repeat("[", maxJSONDepth) + strings.Repeat("]", maxJSONDepth)); err != nil {
		t.Errorf("%d levels: %v", maxJSONDepth, err)
	}
	// Too many values for the file's size: chunked as text, without building the tree.
	tiny := "[" + strings.Repeat("{},", 100_000) + "{}]"
	if _, _, ok := jsonSections(tiny); ok {
		t.Error("a file of tiny values was parsed past the value budget")
	}
	if _, _, ok := jsonSections(`{"title": "` + strings.Repeat("a", maxJSONBytes) + `"}`); ok {
		t.Error("a JSON file over the size limit was parsed")
	}
}

func TestJSONMetaCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"title": "Many"`)
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&b, `, "field%02d": "value number %02d"`, i, i)
	}
	b.WriteString("}")
	got := chunksOf(t, "m.json", b.String())
	head, body, _ := strings.Cut(got[0], "\n\n")
	meta := strings.TrimPrefix(head, "Many\n")
	if runes(meta) > maxMeta || !strings.HasPrefix(meta, "field00: value number 00; ") {
		t.Errorf("meta line (%d characters): %q", runes(meta), meta)
	}
	if !strings.Contains(body, "field19: value number 19") || strings.Contains(body, "field00") {
		t.Errorf("the fields past the meta line aren't the text: %q", body)
	}

	// A record of short fields only keeps them as its text, so it still makes a chunk.
	got = chunksOf(t, "p.json", `{"name": "Ada", "city": "London"}`)
	if len(got) != 1 || got[0] != "name: Ada\ncity: London" {
		t.Errorf("short fields only: %q", got)
	}
}

// pdfLine is a line of a test PDF in a font size.
type pdfLine struct {
	size int
	text string
}

// sizedPDF is a one-page PDF of lines in their font sizes, and an Info dictionary with /Title info
// when info isn't "".
func sizedPDF(info string, lines ...pdfLine) []byte {
	var stream strings.Builder
	stream.WriteString("BT\n")
	y := 750
	for _, l := range lines {
		fmt.Fprintf(&stream, "/F1 %d Tf 1 0 0 1 72 %d Tm (%s) Tj\n", l.size, y, l.text)
		y -= 2 * l.size
	}
	stream.WriteString("ET")
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Resources << /Font << /F1 3 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", stream.Len(), stream.String()),
	}
	trailer := ""
	if info != "" {
		objs = append(objs, fmt.Sprintf("<< /Title (%s) >>", info))
		trailer = fmt.Sprintf(" /Info %d 0 R", len(objs))
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R%s >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailer, xref)
	return b.Bytes()
}

func TestPDFTitle(t *testing.T) {
	paper := []pdfLine{{18, "Attention Over"}, {18, "Layer Units"}, {10, "Ada Lovelace"},
		{10, "We study how layers attend."}, {10, "Results follow in section two."}, {12, "1 Introduction"}}
	for _, c := range []struct {
		name, info string
		lines      []pdfLine
		want       string
	}{
		{"info title", "Layer Units Revisited", paper, "Layer Units Revisited"},
		{"generated info title", "Microsoft Word - draft.docx", paper, "Attention Over Layer Units"},
		{"file name info title", "paper.tex", paper, "Attention Over Layer Units"},
		{"untitled", "Untitled", paper, "Attention Over Layer Units"},
		{"a writer's default", "(anonymous)", paper, "Attention Over Layer Units"},
		{"no info", "", paper, "Attention Over Layer Units"},
		{"nothing stands out", "", []pdfLine{{10, "Plain memo text"}, {10, "More of it here"}}, "memo"},
	} {
		d := read(t, "memo.pdf", string(sizedPDF(c.info, c.lines...)))
		checkPlain(t, c.name, d.Chunks)
		if d.Title != c.want {
			t.Errorf("%s: title %q, want %q", c.name, d.Title, c.want)
		}
	}
}
