package knowledge

import (
	"bytes"
	"context"
	"fmt"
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

// checkPrefix fails unless every chunk starts with prefix and fits in ChunkSize.
func checkPrefix(t *testing.T, name string, chunks []string, prefix string) {
	t.Helper()
	if len(chunks) == 0 {
		t.Fatalf("%s: no chunks", name)
	}
	for i, c := range chunks {
		if !strings.HasPrefix(c, prefix) {
			t.Errorf("%s chunk %d lacks %q: %.120q", name, i, prefix, c)
		}
		if runes(c) > ChunkSize {
			t.Errorf("%s chunk %d has %d characters", name, i, runes(c))
		}
	}
}

func TestTextTitle(t *testing.T) {
	body := words(600, "market")
	got := chunksOf(t, "a1b2.txt", "\n\n  Fed holds rates steady  \n"+body)
	checkPrefix(t, "headline", got, "Document: Fed holds rates steady\n\n")
	if len(got) < 3 || !strings.HasPrefix(got[0], "Document: Fed holds rates steady\n\nFed holds rates steady") {
		t.Errorf("the text isn't kept whole: %d chunks, %.120q", len(got), got[0])
	}

	long := strings.Repeat("A sentence that runs on. ", 10) // 250 characters on its first line
	checkPrefix(t, "long first line", chunksOf(t, "notes.txt", long+"\n"+body), "Document: notes\n\n")
	checkPrefix(t, ".text", chunksOf(t, "log.text", "Build log\nok"), "Document: Build log\n\n")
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

// A text file's opening block (a headline over a byline) is its header: the first line the title,
// the others its meta line, without URLs. Prose, a long block or a lone block gets a title only.
func TestTextHeader(t *testing.T) {
	body := words(400, "story")
	article := "Apple unveils new chips\nTechCrunch · Alice · 2023-10-31T17:21:47+00:00 · technology\n" +
		"https://example.com/2023/10/31/apple-chips\n\n" + body
	got := chunksOf(t, "a.txt", article)
	checkPrefix(t, "article", got,
		"Document: Apple unveils new chips\nTechCrunch · Alice · 2023-10-31T17:21:47+00:00 · technology\n\n")
	if len(got) < 2 || !strings.Contains(got[0], "https://example.com") {
		t.Errorf("the text isn't kept whole: %d chunks, %.200q", len(got), got[0])
	}

	for name, c := range map[string]struct{ text, want string }{
		"two facts":           {"Title\nThe Daily\n2023-10-02\n\n" + body, "Document: Title\nThe Daily; 2023-10-02\n\n"},
		"title only":          {"Title\n\n" + body, "Document: Title\n\n"},
		"no blank line after": {"Title\nThe Daily", "Document: Title\n\n"},
		"block too long":      {"Title\na\nb\nc\nd\n\n" + body, "Document: Title\n\n"},
		"a long line in it":   {"Title\n" + strings.Repeat("prose ", 50) + "\n\n" + body, "Document: Title\n\n"},
		"only urls":           {"Title\nhttps://example.com/x\n\n" + body, "Document: Title\n\n"},
		"meta cap": {"Title\n" + strings.Repeat("m", 150) + "\n" + strings.Repeat("n", 150) + "\n\n" + body,
			"Document: Title\n" + strings.Repeat("m", 150) + "\n\n"},
	} {
		checkPrefix(t, name, chunksOf(t, "t.txt", c.text), c.want)
	}
}

func TestXMLAndCSVTitles(t *testing.T) {
	checkPrefix(t, "xml", chunksOf(t, "feed.xml", "<feed>"+words(500, "<item>x</item>")+"</feed>"),
		"Document: feed\n\n")

	csv := "name,city\n" + strings.Repeat("Ada Lovelace,London\n", 300)
	got := chunksOf(t, "people.csv", csv)
	checkPrefix(t, "csv", got, "Document: people\n\n")
	for _, c := range got {
		body := strings.TrimPrefix(c, "Document: people\n\n")
		for _, line := range strings.Split(body, "\n") {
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
	got := chunksOf(t, "x.json", article)
	prefix := "Document: Rates steady\nsource: The Daily; published_at: 2023-10-02; rank: 3; live: false\n\n"
	checkPrefix(t, "article", got, prefix)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, `\n`) || strings.Contains(joined, "url") {
		t.Errorf("escapes or nulls left in the text: %.200q", joined)
	}
	for _, c := range got { // cut at paragraphs: each chunk's text starts a paragraph
		body := strings.TrimPrefix(c, prefix)
		if !strings.HasPrefix(body, "alpha") && !strings.HasPrefix(body, "beta") && !strings.HasPrefix(body, "gamma") {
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
		"Document: stories\nSection: One\nsource: A\n\n" + story,
		"Document: stories\nSection: Two\n\n" + story,
		"Document: stories\n\n" + story + "\n\ntags: x, y",
		"Document: stories\nSection: Three\n\ntitle: Three\nsource: B", // short fields only
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("records:\n%q\nwant\n%q", got, want)
	}

	wrapped := fmt.Sprintf(`{"name": "Feed", "source": "Wire", "meta": {"page": 2}, "articles": [
{"headline": "Up", "body": %q}, {"headline": "Down", "body": %q}]}`, story, story)
	got = chunksOf(t, "feed.json", wrapped)
	want = []string{
		"Document: Feed\n\nsource: Wire\nmeta.page: 2",
		"Document: Feed\nSection: Up\nsource: Wire\n\n" + story,
		"Document: Feed\nSection: Down\nsource: Wire\n\n" + story,
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("wrapped records:\n%q\nwant\n%q", got, want)
	}

	// Nested values are written by path, a nested long string under its path; field order is kept.
	long := words(30, "detail")
	// An article whose list of objects holds little of its text is one record, not a list of them.
	nested := fmt.Sprintf(`{"title": "T", "z": {"b": 1, "a": {"note": %q}}, "authors": [{"name": "Ada"}]}`, long)
	got = chunksOf(t, "n.json", nested)
	if len(got) != 1 || got[0] != "Document: T\n\nz.b: 1\n\nz.a.note:\n"+long+"\n\nauthors.name: Ada" {
		t.Errorf("nested: %q", got)
	}
}

// Small records share chunks: written out whole, a blank line apart, under one prefix with the
// wrapper's facts, so the file's chunks hold about its own size, not a chunk per record.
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
	got := chunksOf(t, "results.json", data)
	if got[0] != "Document: results\n\nsource: Example Wire\nstatus: ok" {
		t.Errorf("the wrapper's fields: %q", got[0])
	}
	checkPrefix(t, "packed", got[1:], "Document: results\nsource: Example Wire; status: ok\n\n")
	if !strings.Contains(got[1], "id: 0\ntag: "+tag+"\n\nid: 1\ntag: "+tag) {
		t.Errorf("records aren't packed: %.120q", got[1])
	}
	if n := len(strings.Join(got, "")); n > 2*len(data) || len(got) > len(data)/ChunkSize*2 {
		t.Errorf("%d chunks, %d bytes, from a %d-byte file", len(got), n, len(data))
	}
	if last := got[len(got)-1]; !strings.Contains(last, "id: 4999") {
		t.Errorf("the last record is missing: %.120q", last)
	}

	// Records so small they'd pass the value budget are chunked as the file's text, titled.
	tiny := "[" + strings.Repeat(`{"id": 1, "tag": "a"},`, 5000) + `{"id": 1, "tag": "a"}]`
	got = chunksOf(t, "tiny.json", tiny)
	checkPrefix(t, "tiny records", got, "Document: tiny\n\n")
	if !strings.HasPrefix(got[0], "Document: tiny\n\n[{\"id\": 1") {
		t.Errorf("tiny records aren't the file's text: %.80q", got[0])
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
			body := c[strings.Index(c, "\n\n")+2:]
			if !strings.HasPrefix(body, "alpha") && !strings.HasPrefix(body, "note") {
				t.Errorf("%s: a chunk starts mid-paragraph: %.80q", name, body)
			}
		}
	}
}

// The title by shape: a file of one record, whether a top-level object, an array of one or a
// wrapper of one, takes its title with no Section line; a wrapper's own title comes first.
func TestJSONOneRecord(t *testing.T) {
	body := words(90, "story")
	for name, data := range map[string]string{
		"object":     fmt.Sprintf(`{"title": "Solo", "body": %q}`, body),
		"array":      fmt.Sprintf(`[{"title": "Solo", "body": %q}]`, body),
		"wrapper":    fmt.Sprintf(`{"items": [{"title": "Solo", "body": %q}]}`, body),
		"wrapper of": fmt.Sprintf(`{"name": "Feed", "items": [{"title": "Solo", "body": %q}]}`, body),
	} {
		want := "Document: Solo\n\n" + body
		if name == "wrapper of" {
			want = "Document: Feed\n\n" + body
		}
		if got := chunksOf(t, "f.json", data); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q", name, got)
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
		if len(got) != 1 || got[0] != "Document: e\n\n"+data {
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
	got := chunksOf(t, "page.json", page)
	prefix := "Document: Q3 launch plan\nspace: ENG; author: Alice; created_at: 2026-01-02\n\n"
	checkPrefix(t, "page", got, prefix)
	joined := strings.Join(got, "\n")
	for _, w := range []string{"labels: launch, q3", "reviewers.name: Bob\nreviewers.role: lead\nreviewers.name: Cara",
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
	meta := strings.TrimPrefix(head, "Document: Many\n")
	if runes(meta) > maxMeta || !strings.HasPrefix(meta, "field00: value number 00; ") {
		t.Errorf("meta line (%d characters): %q", runes(meta), meta)
	}
	if !strings.Contains(body, "field19: value number 19") || strings.Contains(body, "field00") {
		t.Errorf("the fields past the meta line aren't the text: %q", body)
	}

	// A record of short fields only keeps them as its text, so it still makes a chunk.
	got = chunksOf(t, "p.json", `{"name": "Ada", "city": "London"}`)
	if len(got) != 1 || got[0] != "Document: Ada\n\nname: Ada\ncity: London" {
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
		got := chunksOf(t, "memo.pdf", string(sizedPDF(c.info, c.lines...)))
		checkPrefix(t, c.name, got, "Document: "+c.want+"\n\n")
	}
}
