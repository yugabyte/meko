package knowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTypeAndSniff(t *testing.T) {
	for _, name := range []string{"a.pdf", "A.TXT", "b.text", "c.md", "d.csv", "e.json", "f.xml", "g.html", "h.htm"} {
		if _, err := TypeOf(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "a.docx", "noext", "a.pdf.exe"} {
		if _, err := TypeOf(name); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: want ErrInvalid, got %v", name, err)
		}
	}
	ok := map[string]string{
		"a.pdf": "%PDF-1.7\n", "a.txt": "hello", "a.json": "\ufeff  [1]", "a.xml": "<?xml?><a/>",
		"a.html": "\n<!doctype html>", "a.md": "# x", "a.csv": "a,b\n1,2", "blank.json": "   ",
		// A head cut inside a UTF-8 sequence: the rest of it is past SniffBytes.
		"cut.txt": "caf\xc3",
	}
	for name, head := range ok {
		if err := Sniff(name, []byte(head)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string]string{
		"a.pdf": "hello", "a.txt": "bin\x00ary", "b.txt": "\xff\xfe bad", "a.json": "hello",
		"a.xml": "not xml", "a.html": "plain", "empty.txt": "",
	}
	for name, head := range bad {
		if err := Sniff(name, []byte(head)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
	if err := CheckSize(0); !errors.Is(err, ErrInvalid) {
		t.Error("an empty file was taken")
	}
	if err := CheckSize(MaxFileBytes + 1); !errors.Is(err, ErrInvalid) {
		t.Error("a file over 50 MiB was taken")
	}
	if err := CheckSize(MaxFileBytes); err != nil {
		t.Error(err)
	}
	if got := SanitizeFilename("../My Report (v2).pdf"); got != "My_Report__v2_.pdf" {
		t.Errorf("sanitized %q", got)
	}
}

func words(n int, word string) string {
	return strings.TrimSpace(strings.Repeat(word+" ", n))
}

func TestSplitText(t *testing.T) {
	text := words(300, "alpha") + "\n\n" + words(300, "beta") + "\n\n" + "short paragraph"
	chunks := splitText(text, ChunkSize, ChunkOverlap)
	if len(chunks) < 4 {
		t.Fatalf("want at least 4 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if runes(c) > ChunkSize {
			t.Errorf("chunk %d is %d characters", i, runes(c))
		}
		if c != strings.TrimSpace(c) || c == "" {
			t.Errorf("chunk %d isn't trimmed: %q", i, c)
		}
	}
	// Consecutive windows of one paragraph overlap: a chunk starts with the last words of the one before.
	tail := chunks[0][len(chunks[0])-50:]
	if !strings.Contains(chunks[1], strings.TrimSpace(tail)) {
		t.Errorf("chunks 0 and 1 don't overlap:\n%q\n%q", chunks[0], chunks[1][:80])
	}
	// Short paragraphs are packed together.
	small := splitText("one\n\ntwo\n\nthree", ChunkSize, ChunkOverlap)
	if len(small) != 1 || small[0] != "one\n\ntwo\n\nthree" {
		t.Errorf("small paragraphs: %q", small)
	}
	// No separator at all: cut between characters.
	long := strings.Repeat("x", 2500)
	for i, c := range splitText(long, ChunkSize, ChunkOverlap) {
		if runes(c) > ChunkSize {
			t.Errorf("unbroken chunk %d is %d characters", i, runes(c))
		}
	}
	// Multibyte text is measured in characters.
	for _, c := range splitText(strings.Repeat("é ", 1500), ChunkSize, ChunkOverlap) {
		if runes(c) > ChunkSize {
			t.Errorf("a chunk is %d characters", runes(c))
		}
	}
	// A word longer than a chunk is cut between characters, with no overlap across the words
	// around it.
	got := splitText("hi there abcdefghijklmnopqrstuvwxyz ok bye", 10, 3)
	want := []string{"hi there", "abcdefghij", "hijklmnopq", "opqrstuvwx", "vwxyz", "ok bye"}
	if !slices.Equal(got, want) {
		t.Errorf("long word:\n got %q\nwant %q", got, want)
	}
}

// mergeChars is how unbroken text was cut before cutRunes: a string per character, packed by merge.
func mergeChars(text string, size, overlap int) []string {
	return refMerge(strings.Split(text, ""), "", size, overlap)
}

// TestCutRunes checks cutRunes gives exactly the chunks merge gave, on the lengths where a window
// could be a character off and on random text.
func TestCutRunes(t *testing.T) {
	check := func(text string, size, overlap int) {
		t.Helper()
		if got, want := cutRunes(text, size, overlap), mergeChars(text, size, overlap); !slices.Equal(got, want) {
			t.Errorf("cutRunes(%q, %d, %d):\n got %q\nwant %q", text, size, overlap, got, want)
		}
	}
	abc := "abcdefghijklmnopqrstuvwxyz"
	for n := 0; n <= len(abc); n++ { // size 10, step 7: windows end at 10, 17 and 24
		check(abc[:n], 10, 3)
	}
	for _, overlap := range []int{-1, 0, 1, 9, 10, 11, 50} { // overlap of size or more keeps size-1
		check(abc, 10, overlap)
	}
	for _, size := range []int{1, 2, 3} {
		check(abc, size, 1)
	}
	check(strings.Repeat("é中😀a", 20), 7, 2)             // windows count characters, not bytes
	check("aaaa"+strings.Repeat("\t", 12)+"bbbb", 6, 2) // blank windows are dropped
	check(" \r x \t", 2, 1)
	check(strings.Repeat("[", 5000), ChunkSize, ChunkOverlap)
	check(strings.Repeat("x", 3000), minBody, minBody/4)

	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: seeded so every run checks the same texts
	alphabet := []string{"a", "b", "é", "中", "😀", "\t", "\r", " ", " ", "\xff"}
	for range 3000 {
		var b strings.Builder
		for range rng.IntN(120) {
			b.WriteString(alphabet[rng.IntN(len(alphabet))])
		}
		check(b.String(), 1+rng.IntN(30), rng.IntN(35)-2)
	}
}

func FuzzCutRunes(f *testing.F) {
	f.Add("abcdefghijklmnopqrstuvwxyz", 10, 3)
	f.Add("é中😀\t x", 3, 1)
	f.Fuzz(func(t *testing.T, text string, size, overlap int) {
		size = 1 + abs(size)%64
		overlap = abs(overlap) % 80
		if got, want := cutRunes(text, size, overlap), mergeChars(text, size, overlap); !slices.Equal(got, want) {
			t.Errorf("cutRunes(%q, %d, %d):\n got %q\nwant %q", text, size, overlap, got, want)
		}
	})
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// randomText builds text from words, spaces, newlines, blank lines, tabs, \r, multibyte
// characters and words longer than small chunks, so every level of the splitter, empty pieces
// and over-long pieces get exercised.
func randomText(rng *rand.Rand, tokens int) string {
	parts := []string{
		"a", "bb", "ccc", "é", "中", "😀", "\xff",
		" ", " ", "  ", "\n", "\n", "\n\n", "\n\n\n", "\t", "\r", "\r\n", " ",
	}
	var b strings.Builder
	for range tokens {
		if rng.IntN(12) == 0 {
			b.WriteString(strings.Repeat("x", rng.IntN(60)))
			continue
		}
		b.WriteString(parts[rng.IntN(len(parts))])
	}
	return b.String()
}

// TestSplitTextMatchesReference checks the splitter that packs by position gives exactly the
// chunks the one that split into strings gave (chunk_reference_test.go), at every level.
func TestSplitTextMatchesReference(t *testing.T) {
	check := func(text string, size, overlap int) {
		t.Helper()
		if got, want := splitText(text, size, overlap), refSplitText(text, size, overlap); !slices.Equal(got, want) {
			t.Errorf("splitText(%q, %d, %d):\n got %q\nwant %q", text, size, overlap, got, want)
		}
	}
	for _, text := range []string{"", " ", "\n", "a  b", "a\n\n\nb", " a ", "a b\nc d\n\ne f",
		words(300, "alpha") + "\n\n" + words(300, "beta"), "hi there abcdefghijklmnopqrstuvwxyz ok bye"} {
		for _, so := range [][2]int{{1, 0}, {2, 1}, {5, 2}, {10, 3}, {10, 10}, {10, 50}, {ChunkSize, ChunkOverlap}} {
			check(text, so[0], so[1])
		}
	}
	rng := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // G404: seeded so every run checks the same texts
	for range 3000 {
		check(randomText(rng, rng.IntN(80)), 1+rng.IntN(40), rng.IntN(45)-2)
	}
	for range 50 { // the sizes files are chunked at, on longer text
		size := minBody + rng.IntN(ChunkSize-minBody+1)
		check(randomText(rng, 2000+rng.IntN(3000)), size, min(ChunkOverlap, size/4))
	}
}

// TestPackLinesMatchesReference does the same for CSV lines, with lines longer than a chunk and
// lines ending in a stray \r, which packLines trims.
func TestPackLinesMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6)) //nolint:gosec // G404: seeded so every run checks the same texts
	for range 300 {
		var b strings.Builder
		for i := range rng.IntN(40) {
			if i > 0 {
				b.WriteString("\n")
			}
			n := rng.IntN(120)
			if rng.IntN(10) == 0 {
				n = 900 + rng.IntN(400) // around a chunk's size, some longer
			}
			b.WriteString(randomText(rng, n/4))
			b.WriteString(strings.Repeat("\r", rng.IntN(3)/2+rng.IntN(5)/4))
		}
		text := b.String()
		got, want := packLines(text, ChunkSize, ChunkOverlap), refPackLines(text, ChunkSize, ChunkOverlap)
		if !slices.Equal(got, want) {
			t.Errorf("packLines(%q):\n got %q\nwant %q", text, got, want)
		}
	}
}

func FuzzSplitText(f *testing.F) {
	f.Add("a b\nc d\n\ne f", 5, 2)
	f.Add("hi there abcdefghijklmnopqrstuvwxyz ok bye", 10, 3)
	f.Fuzz(func(t *testing.T, text string, size, overlap int) {
		size = 1 + abs(size)%64
		overlap = abs(overlap) % 80
		if got, want := splitText(text, size, overlap), refSplitText(text, size, overlap); !slices.Equal(got, want) {
			t.Errorf("splitText(%q, %d, %d):\n got %q\nwant %q", text, size, overlap, got, want)
		}
	})
}

func FuzzPackLines(f *testing.F) {
	f.Add("name,city\nAda,London\r\nBob,Paris\r")
	f.Fuzz(func(t *testing.T, text string) {
		got, want := packLines(text, ChunkSize, ChunkOverlap), refPackLines(text, ChunkSize, ChunkOverlap)
		if !slices.Equal(got, want) {
			t.Errorf("packLines(%q):\n got %q\nwant %q", text, got, want)
		}
	})
}

// TestSplitTextAllocs guards against packing a string per piece. With no separator that made a
// string per character: about 4.5 GB on a 50 MiB file, and on 1 MiB about 4,100 allocations and
// 148 MB. Single characters between spaces or newlines did the same one level up: on 1 MiB about
// 3,600 allocations and 71 MB. Packing by position takes a few dozen, whatever the pieces. The
// chunks are checked against the reference on 64 KiB, since the reference is the slow splitter. A
// CRLF CSV goes through extract, which turns \r\n into \n, so its chunks are sliced, not joined;
// extract then prefixes each with the file's title, one string per chunk, not per piece.
func TestSplitTextAllocs(t *testing.T) {
	split := func(text string) []string { return splitText(text, ChunkSize, ChunkOverlap) }
	refSplit := func(text string) []string { return refSplitText(text, ChunkSize, ChunkOverlap) }
	pack := func(text string) []string { return packLines(text, ChunkSize, ChunkOverlap) }
	refPack := func(text string) []string { return refPackLines(text, ChunkSize, ChunkOverlap) }
	const csvPrefix = "Document: a\n\n"
	csv := func(text string) []string {
		d, err := extract(context.Background(), "a.csv", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		chunks := texts(d.Chunks)
		for i, c := range chunks {
			chunks[i] = strings.TrimPrefix(c, csvPrefix)
		}
		return chunks
	}
	refCSV := func(text string) []string {
		size, overlap := room(csvPrefix)
		return refPackLines(strings.ReplaceAll(text, "\r\n", "\n"), size, overlap)
	}
	for _, c := range []struct {
		name      string
		unit      string // repeated to make the text
		got, want func(string) []string
	}{
		{"unbroken", "[", split, refSplit},
		{"a character, then a space", "[ ", split, refSplit},
		{"a character, then a newline", "[\n", split, refSplit},
		{"short words", "abcd ", split, refSplit},
		{"CSV of one-character lines", "[\n", pack, refPack},
		{"CRLF CSV of one-character lines", "[\r\n", csv, refCSV},
	} {
		text := func(size int) string { return strings.Repeat(c.unit, size/len(c.unit)) }
		small := text(1 << 16)
		if got, want := c.got(small), c.want(small); !slices.Equal(got, want) {
			t.Errorf("%s: %d chunks differ from the reference's %d", c.name, len(got), len(want))
		}
		big := text(1 << 20)
		limit := 100.0
		if c.name == "CRLF CSV of one-character lines" {
			limit += float64(len(c.got(big))) // the title prefix, once per chunk
		}
		if allocs := testing.AllocsPerRun(5, func() { c.got(big) }); allocs > limit {
			t.Errorf("%s: 1 MiB took %.0f allocations, want at most %.0f", c.name, allocs, limit)
		}
	}
}

func TestChunksByType(t *testing.T) {
	ctx := context.Background()

	csv := "name,city\n" + strings.Repeat("Ada Lovelace,London\n", 200)
	got, err := Chunks(ctx, "people.csv", []byte(csv))
	if err != nil || len(got) < 3 {
		t.Fatalf("csv: %d chunks, %v", len(got), err)
	}
	for _, c := range got {
		if runes(c) > ChunkSize || strings.HasPrefix(c, "Lovelace") {
			t.Errorf("a csv chunk cuts a line or is too long: %q", c[:min(40, len(c))])
		}
	}

	md := "---\ntitle: \"Runbook\"\n---\nIntro before any heading.\n\n# Setup\nInstall it.\n\n## Linux\n" +
		"```\n# not a heading\n```\nUse apt.\n\nTroubleshooting\n---------------\n" + words(400, "retry")
	got, err = Chunks(ctx, "notes.md", []byte(md))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Document: Runbook\n\nIntro before any heading.",
		"Document: Runbook\nSection: Setup\n\nInstall it.",
		"Document: Runbook\nSection: Setup > Linux\n\n```\n# not a heading\n```\nUse apt.",
	}
	for i, w := range want {
		if i >= len(got) || got[i] != w {
			t.Fatalf("md chunk %d:\n%q\nwant\n%q", i, got[min(i, len(got)-1)], w)
		}
	}
	rest := got[len(want):]
	if len(rest) < 2 {
		t.Fatalf("the long setext section wasn't cut: %d chunks", len(rest))
	}
	for _, c := range rest {
		if !strings.HasPrefix(c, "Document: Runbook\nSection: Setup > Troubleshooting\n\nretry") || runes(c) > ChunkSize {
			t.Errorf("a cut section's chunk: %q (%d)", c[:min(60, len(c))], runes(c))
		}
	}
	got, err = Chunks(ctx, "plain.md", []byte("no headings here"))
	if err != nil || len(got) != 1 || got[0] != "Document: plain\n\nno headings here" {
		t.Errorf("a heading-less markdown file: %q %v", got, err)
	}

	page := `<!doctype html><html><head><title>Ops  Guide</title><style>p{color:red}</style>
<script>var secret = "nope";</script></head><body><nav>Home</nav><h1>Deploy</h1><p>Run the
<b>deploy</b> script.</p><ul><li>one</li><li>two</li></ul><h2>Rollback</h2><pre>keep
  spacing</pre><table><tr><td>a</td><td>b</td></tr></table></body></html>`
	got, err = Chunks(ctx, "guide.html", []byte(page))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, "\n---\n")
	for _, w := range []string{"Document: Ops Guide\n\nHome", "Section: Deploy\n\nRun the deploy script.",
		"one\ntwo", "Section: Deploy > Rollback", "keep\n  spacing", "a b"} {
		if !strings.Contains(joined, w) {
			t.Errorf("html chunks lack %q:\n%s", w, joined)
		}
	}
	if strings.Contains(joined, "secret") || strings.Contains(joined, "color") {
		t.Errorf("scripts or styles leaked into the text:\n%s", joined)
	}

	// Text, XML and JSON get a title on every chunk; text loses its BOM and CRs, and JSON that isn't
	// objects is chunked as text is.
	for name, c := range map[string]struct{ data, want string }{
		"a.json": {`{"k": "v"}`, "Document: a\n\nk: v"},
		"b.json": {`[1, 2]`, "Document: b\n\n[1, 2]"},
		"a.xml":  {"<a>b</a>", "Document: a\n\n<a>b</a>"},
		"a.txt":  {"\ufeffhi\r\nthere", "Document: hi\n\nhi\nthere"},
	} {
		got, err = Chunks(ctx, name, []byte(c.data))
		if err != nil || len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}

	if _, err = Chunks(ctx, "a.txt", []byte("  \n\n ")); !errors.Is(err, ErrNoText) {
		t.Errorf("blank text: %v", err)
	}
	if _, err = Chunks(ctx, "a.txt", []byte("bad \xff utf8")); !errors.Is(err, ErrInvalid) {
		t.Errorf("invalid UTF-8: %v", err)
	}
}

// minimalPDF is a valid PDF with one page per entry, each line of it drawn word by word, the way
// many PDF writers draw text.
func minimalPDF(pages ...string) []byte {
	objs := make([]string, 0, 2*len(pages))
	pageIDs := make([]string, 0, len(pages))
	n := 3 // 1 catalog, 2 pages, 3 font, then a page and its contents per page
	for _, text := range pages {
		var stream strings.Builder
		stream.WriteString("BT /F1 12 Tf\n")
		y := 750
		for _, line := range strings.Split(text, "\n") {
			x := 72
			for _, w := range strings.Fields(line) {
				fmt.Fprintf(&stream, "1 0 0 1 %d %d Tm (%s) Tj\n", x, y, w)
				x += 7*len(w) + 6 // Helvetica's average width at 12 pt, plus a space
			}
			y -= 16
		}
		stream.WriteString("ET")
		page, contents := n+1, n+2
		n += 2
		pageIDs = append(pageIDs, fmt.Sprintf("%d 0 R", page))
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R "+
				"/Resources << /Font << /F1 3 0 R >> >> >>", contents),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", stream.Len(), stream.String()))
	}
	all := append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(pageIDs, " "), len(pages)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}, objs...)
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(all))
	for i, o := range all {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(all)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(all)+1, xref)
	return b.Bytes()
}

// A file whose chunks would hold far more text than the file (a huge heading over many tiny
// sections) gives no more than the cap, and its headings are cut.
func TestChunkTextIsCapped(t *testing.T) {
	var b strings.Builder
	b.WriteString("# " + strings.Repeat("h", 100_000) + "\n\n")
	for i := 0; i < 10_000; i++ { // ~230 bytes of chunk for each 7 bytes of file
		b.WriteString("## a\nx\n")
	}
	data := []byte(b.String())
	got, err := Chunks(context.Background(), "huge.md", data)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, c := range got {
		total += len(c)
		if runes(c) > ChunkSize+maxHeading {
			t.Fatalf("a chunk of %d characters", runes(c))
		}
	}
	if total > textCap(len(data)) || len(got) == 0 || len(got) == 10_000 {
		t.Errorf("%d chunks with %d bytes of text from a %d-byte file", len(got), total, len(data))
	}
	if !strings.Contains(got[0], "…") {
		t.Errorf("the heading wasn't cut: %.80q", got[0])
	}
	if c := capChunks([]Chunk{{Text: "aa"}, {Text: "bb"}, {Text: "cc"}}, 5); len(c) != 2 {
		t.Errorf("capChunks kept %d", len(c))
	}
}

func TestPDF(t *testing.T) {
	ctx := context.Background()
	data := minimalPDF("Quarterly report\nRevenue grew in every region", "Second page about hiring plans")
	got, err := Chunks(ctx, "report.pdf", data)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(got, "\n")
	for _, w := range []string{"Quarterly report", "Revenue grew in every region", "Second page about hiring plans"} {
		if !strings.Contains(text, w) {
			t.Errorf("the PDF's text lacks %q: %q", w, text)
		}
	}
	if _, err = Chunks(ctx, "bad.pdf", []byte("%PDF-1.4\ngarbage")); !errors.Is(err, ErrInvalid) {
		t.Errorf("a broken PDF: %v", err)
	}
	if _, err = Chunks(ctx, "blank.pdf", minimalPDF("")); !errors.Is(err, ErrNoText) {
		t.Errorf("a PDF with no text: %v", err)
	}
	// The cap on a PDF's extracted text: a page's text past it is cut.
	if s, perr := pdfText(ctx, data, 10); perr != nil || len(s) != 10 {
		t.Errorf("capped text: %q %v", s, perr)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = Chunks(done, "report.pdf", data); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled extraction: %v", err)
	}
}

func TestFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "knowledgebase-files")
	f := NewFiles(root)
	if n, err := f.Sweep(nil); n != 0 || err != nil {
		t.Fatalf("sweeping a folder not made yet: %d %v", n, err)
	}
	dp := "3f2b8e0e-0000-4000-8000-000000000001"
	rec, err := f.Receive(dp, strings.NewReader("hello world"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Size != 11 || string(rec.Head) != "hello world" ||
		rec.Hash != "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9" {
		t.Fatalf("received %+v", rec)
	}
	if err = f.Keep(dp, rec); err != nil {
		t.Fatal(err)
	}
	b, err := f.Read(dp, rec.Hash)
	if err != nil || string(b) != "hello world" {
		t.Fatalf("read back %q %v", b, err)
	}
	p, _ := f.Path(dp, rec.Hash)
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
	for _, d := range []string{filepath.Dir(p), root} {
		if fi, _ := os.Stat(d); fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: folder mode %v", d, fi.Mode().Perm())
		}
	}
	if _, err = f.Receive(dp, strings.NewReader("too long"), 3); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a file over its limit: %v", err)
	}
	if _, err = f.Path("../x", rec.Hash); err == nil {
		t.Error("a datapack id with a separator was taken")
	}
	if _, err = f.Path(dp, "../../etc"); err == nil {
		t.Error("a hash that isn't one was taken")
	}

	// Sweep: an unknown datapack's folder, a stray file, an old temp file and an unwanted hash go;
	// a fresh temp file and a wanted hash stay.
	other := "3f2b8e0e-0000-4000-8000-000000000002"
	orec, _ := f.Receive(other, strings.NewReader("other"), 100)
	_ = f.Keep(other, orec)
	unwanted, _ := f.Receive(dp, strings.NewReader("unwanted"), 100)
	_ = f.Keep(dp, unwanted)
	fresh, _ := f.Receive(dp, strings.NewReader("still uploading"), 100)
	stale, _ := f.Receive(dp, strings.NewReader("crashed"), 100)
	old := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(stale.temp, old, old)
	_ = os.WriteFile(filepath.Join(root, "stray"), []byte("x"), 0o600)
	n, err := f.Sweep(func(datapack, hash string) (bool, error) {
		return datapack == dp && (hash == "" || hash == rec.Hash), nil
	})
	if err != nil || n != 4 {
		t.Fatalf("swept %d, %v", n, err)
	}
	for path, want := range map[string]bool{p: true, fresh.temp: true, stale.temp: false,
		filepath.Join(root, other): false, filepath.Join(root, "stray"): false} {
		if _, serr := os.Stat(path); (serr == nil) != want {
			t.Errorf("%s: kept %v, want %v", path, serr == nil, want)
		}
	}
	if err = f.Remove(dp, rec.Hash); err != nil {
		t.Fatal(err)
	}
	if err = f.Remove(dp, rec.Hash); err != nil {
		t.Errorf("removing a file already gone: %v", err)
	}
	if err = f.RemoveDatapack(dp); err != nil {
		t.Fatal(err)
	}
}

func TestDeadline(t *testing.T) {
	if Deadline(1) != 2*time.Minute || Deadline(50<<20) != 7*time.Minute {
		t.Errorf("deadlines %v %v", Deadline(1), Deadline(50<<20))
	}
}
