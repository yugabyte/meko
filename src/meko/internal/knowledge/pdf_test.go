package knowledge

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ledongthuc/pdf"
)

// glyphs lays s out one piece per character on a line at y, each 6 wide, with width w (0 for a PDF
// that gives none); a | after a letter widens the next step by gap, as a word break does.
func glyphs(s string, y, w, gap float64) []pdf.Text {
	const step = 6.0
	out := make([]pdf.Text, 0, len(s))
	x := 10.0
	for _, r := range s {
		out = append(out, pdf.Text{S: string(r), X: x, Y: y, W: w, FontSize: 10})
		x += step
		if r == '|' {
			x += gap
		}
	}
	return out
}

func page(pieces ...[]pdf.Text) string {
	var all []pdf.Text
	for _, p := range pieces {
		all = append(all, p...)
	}
	var b strings.Builder
	writePage(&b, all)
	return strings.ReplaceAll(b.String(), "|", "")
}

func TestPDFSpacing(t *testing.T) {
	cases := map[string]struct {
		pieces []pdf.Text
		want   string
	}{
		// Widths: a piece's end to the next one's start, over 0.15 of the font size, is a space.
		"widths, letters touching": {glyphs("Shivam|Dubey", 100, 6, 4), "Shivam Dubey"},
		// Design tools leave widths 0 but draw their spaces: use those, add none.
		"no widths, drawn spaces": {glyphs("Shivam Dubey", 100, 0, 0), "Shivam Dubey"},
		// Neither: a word break can't be told from a wide letter's step, so only a column gap is one.
		"no widths, no spaces, small gaps":   {glyphs("Shivam|Dubey", 100, 0, 6), "ShivamDubey"},
		"no widths, no spaces, column gap":   {glyphs("Shivam|Dubey", 100, 0, 30), "Shivam Dubey"},
		"no widths, no spaces, wide letters": {proportional("Community"), "Community"},
		// One piece with a width (a space glyph) doesn't make a width-less line use the gap rule.
		"no widths but one space with a width": {oneWideSpace(), "Shivam Dubey"},
		// One letter drawn twice at its spot doesn't make a spread-out line stacked.
		"spread out with one doubled letter": {doubled(), "SShivam Dubey"},
		// Stacked words, one holding a drawn space: the steps forward still break words.
		"stacked words with a drawn space": {stacked("Dr. Smith", "joined"), "Dr. Smith joined"},
		// Drawn spaces, and a layout gap with none in it: a company on the left, its city on the right.
		"no widths, drawn spaces and a column gap": {columns(), "Shivam Dubey Quantiphi Bengaluru"},
		// Neither, a word's letters stacked at its start: each step forward is the next word.
		"no widths, letters stacked": {stacked("Shivam", "Dubey"), "Shivam Dubey"},
	}
	for name, tc := range cases {
		if got := page(tc.pieces); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	// Lines break where the next piece is more than half the font size above or below, each line
	// decided alone.
	two := page(glyphs("Shivam Dubey", 100, 0, 0), glyphs("Go|Rust", 80, 6, 4))
	if two != "Shivam Dubey\nGo Rust" {
		t.Errorf("two lines: %q", two)
	}
}

// stacked draws each word's letters all at the word's start, as minimalPDF's PDF comes out.
func stacked(words ...string) []pdf.Text {
	var out []pdf.Text
	x := 10.0
	for _, w := range words {
		for _, r := range w {
			out = append(out, pdf.Text{S: string(r), X: x, Y: 100, FontSize: 12})
		}
		x += 40
	}
	return out
}

// columns is "Shivam Dubey" with its space drawn, then "Quantiphi" and, far to its right with no
// space drawn between, "Bengaluru", all on one line with no widths.
func columns() []pdf.Text {
	out := glyphs("Shivam Dubey ", 100, 0, 0)
	q := glyphs("Quantiphi", 100, 0, 0)
	for i := range q {
		q[i].X += 80
	}
	b := glyphs("Bengaluru", 100, 0, 0)
	for i := range b {
		b[i].X += 400
	}
	return append(append(out, q...), b...)
}

// proportional draws a word one letter at a time with no widths, each letter's step its own advance
// in a proportional font, so a wide "m" steps far further than the narrow letters around it.
func proportional(word string) []pdf.Text {
	advance := map[rune]float64{'m': 8.3, 'C': 7.2, 'o': 5.6, 'u': 5.6, 'n': 5.6, 'i': 2.2, 't': 2.8, 'y': 5}
	out := make([]pdf.Text, 0, len(word))
	x := 10.0
	for _, r := range word {
		out = append(out, pdf.Text{S: string(r), X: x, Y: 100, FontSize: 10})
		a, ok := advance[r]
		if !ok {
			a = 5
		}
		x += a
	}
	return out
}

// oneWideSpace is "Shivam Dubey" with no widths, but a space glyph that has one.
func oneWideSpace() []pdf.Text {
	out := glyphs("Shivam Dubey", 100, 0, 0)
	for i := range out {
		if out[i].S == " " {
			out[i].W = 2.5
		}
	}
	return out
}

// doubled is "Shivam Dubey" spread out with no widths, its first letter drawn twice at one spot (as
// faux bold does), so it comes out twice; the point is that the rest isn't split into letters.
func doubled() []pdf.Text {
	out := glyphs("Shivam Dubey", 100, 0, 0)
	return append([]pdf.Text{out[0]}, out...)
}

// pdfFile builds a PDF from objects, for the structures minimalPDF can't draw: several content
// streams on a page, Form XObjects and 2-byte fonts. Object 1 is the catalog and 2 the page tree;
// the rest are numbered from 3 in the order they're added.
type pdfFile struct{ objs []string }

// add adds an object and returns its number.
func (f *pdfFile) add(obj string) int {
	f.objs = append(f.objs, obj)
	return len(f.objs) + 2
}

// reserve returns the number the next added object gets, for an object that refers to itself.
func (f *pdfFile) reserve() int { return len(f.objs) + 3 }

// stream adds a stream with dict's entries and returns its number.
func (f *pdfFile) stream(dict, data string) int {
	return f.add(fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data))
}

// helvetica adds a Helvetica font with no widths, as minimalPDF's.
func (f *pdfFile) helvetica() int {
	return f.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
}

// page adds a page with the resources given and its content streams, one or an array.
func (f *pdfFile) page(resources string, contents ...int) int {
	refs := make([]string, len(contents))
	for i, c := range contents {
		refs[i] = fmt.Sprintf("%d 0 R", c)
	}
	c := refs[0]
	if len(refs) > 1 {
		c = "[" + strings.Join(refs, " ") + "]"
	}
	return f.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %s /Resources %s >>",
		c, resources))
}

func (f *pdfFile) bytes(pages ...int) []byte {
	refs := make([]string, len(pages))
	for i, p := range pages {
		refs[i] = fmt.Sprintf("%d 0 R", p)
	}
	all := append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(refs, " "), len(pages)),
	}, f.objs...)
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

// line draws s at (72, y) in /F1 at 12 pt.
func line(y int, s string) string { return fmt.Sprintf("BT /F1 12 Tf 72 %d Td (%s) Tj ET\n", y, s) }

// resources is a resources dictionary with font as /F1 and XObjects as name and number pairs.
func resources(font int, xobjects ...any) string {
	x := ""
	if len(xobjects) > 0 {
		var b strings.Builder
		for i := 0; i+1 < len(xobjects); i += 2 {
			fmt.Fprintf(&b, " /%s %d 0 R", xobjects[i], xobjects[i+1])
		}
		x = " /XObject <<" + b.String() + " >>"
	}
	return fmt.Sprintf("<< /Font << /F1 %d 0 R >>%s >>", font, x)
}

// formDict is a Form XObject's entries: res as its resources, and any others in extra.
func formDict(res, extra string) string {
	return "/Type /XObject /Subtype /Form /BBox [0 0 612 792] " + extra + " /Resources " + res
}

// readPDF is a PDF's text as pdfText gives it, failing the test on an error.
func readPDF(t *testing.T, data []byte) string {
	t.Helper()
	text, err := pdfText(context.Background(), data, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// libraryText is the text the library's own Page.Content() draws on a PDF's first page, and
// whether it panicked: the bug each test is for, shown to be there.
func libraryText(t *testing.T, data []byte) (s string, panicked bool) {
	t.Helper()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	var b strings.Builder
	for _, x := range r.Page(1).Content().Text {
		b.WriteString(x.S)
	}
	return b.String(), false
}

// Two content streams, the first ending "/X0 Do" with no space after: the library reads them as
// one, sees "Doq", and the second stream's Q empties its state stack and panics.
func TestPDFContentStreams(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	form := f.stream("/Type /XObject /Subtype /Form /BBox [0 0 10 10]", "")
	first := f.stream("", line(700, "First stream")+"/X0 Do")
	second := f.stream("", "q\n"+line(680, "Second stream")+"Q")
	data := f.bytes(f.page(resources(font, "X0", form), first, second))
	if _, panicked := libraryText(t, data); !panicked {
		t.Fatal("the library no longer panics on glued streams; this test needs a new PDF")
	}
	if got := readPDF(t, data); got != "First stream\nSecond stream" {
		t.Errorf("%q", got)
	}
}

// Text drawn only inside Form XObjects: one with its own font and /Matrix, one nested inside it,
// and one that draws itself, which stops at maxFormDepth.
func TestPDFForms(t *testing.T) {
	var f pdfFile
	pageFont, formFont := f.helvetica(), f.helvetica()
	nested := f.stream(formDict(resources(formFont), ""), line(600, "Nested two deep"))
	// /Matrix moves the form's text 100 down: drawn at 700, it lands below the page's 650.
	body := f.stream(formDict(resources(formFont, "Fm2", nested), "/Matrix [1 0 0 1 0 -100]"),
		line(700, "Inside the form")+"/Fm2 Do")
	loop := f.reserve()
	f.stream(formDict(resources(formFont, "Fm3", loop), ""), line(300, "Loop")+"/Fm3 Do")
	contents := f.stream("", line(650, "Page header")+"q /Fm1 Do Q /Fm3 Do")
	data := f.bytes(f.page(resources(pageFont, "Fm1", body, "Fm3", loop), contents))
	if s, _ := libraryText(t, data); strings.Contains(s, "Inside") {
		t.Fatal("the library now reads forms; this test needs a new PDF")
	}
	got := readPDF(t, data)
	want := "Page header\nInside the form\nNested two deep\n" + strings.Repeat("Loop", maxFormDepth)
	if got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// A form the library panics on ("end" with no "begin") is skipped, keeping what it drew before, and
// the page's text after it is still read; so is a page with Q's that pop nothing.
func TestPDFMalformedForm(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	bad := f.stream(formDict(resources(font), ""), line(650, "Broken form")+"end")
	contents := f.stream("", "Q Q\n"+line(700, "Before")+"q /Bad Do Q\n"+line(600, "After"))
	data := f.bytes(f.page(resources(font, "Bad", bad), contents))
	if got := readPDF(t, data); got != "Before\nBroken form\nAfter" {
		t.Errorf("%q", got)
	}
}

// A page the library panics on is skipped and the others are read; a PDF none of whose pages can be
// read is invalid, not empty.
func TestPDFBadPage(t *testing.T) {
	var f pdfFile
	res := resources(f.helvetica())
	one := f.page(res, f.stream("", line(700, "Page one")))
	two := f.page(res, f.stream("", line(700, "Page two")+"end"))
	three := f.page(res, f.stream("", line(700, "Page three")))
	if got := readPDF(t, f.bytes(one, two, three)); got != "Page one\n\nPage three" {
		t.Errorf("%q", got)
	}
	if _, err := pdfText(context.Background(), f.bytes(two), 1<<20); !errors.Is(err, ErrInvalid) {
		t.Errorf("only a bad page: %v", err)
	}
}

// A 2-byte (Identity-H) font drawn with TJ: the library's newline after each TJ decodes to U+FFFD.
func TestPDFIdentityH(t *testing.T) {
	const text = "Hi there"
	var cmap, codes strings.Builder
	fmt.Fprintf(&cmap, "/CIDInit /ProcSet findresource begin 12 dict begin begincmap\n"+
		"1 begincodespacerange <0000> <FFFF> endcodespacerange\n%d beginbfchar\n", len(text))
	for i, r := range text {
		fmt.Fprintf(&cmap, "<%04X> <%04X>\n", i+1, r)
		fmt.Fprintf(&codes, "%04X", i+1)
	}
	cmap.WriteString("endbfchar\nendcmap CMapName currentdict /CMap defineresource pop end end")
	var f pdfFile
	toUnicode := f.stream("", cmap.String())
	cid := f.add("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /Demo " +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> >>")
	font := f.add(fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont /Demo /Encoding /Identity-H "+
		"/DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>", cid, toUnicode))
	hex := codes.String()
	contents := f.stream("", fmt.Sprintf("BT /F1 12 Tf 72 700 Td [<%s>] TJ [<%s>] TJ ET", hex[:8], hex[8:]))
	data := f.bytes(f.page(resources(font), contents))
	if s, _ := libraryText(t, data); !strings.Contains(s, "�") {
		t.Fatalf("the library no longer writes U+FFFD after TJ; this test needs a new PDF: %q", s)
	}
	if got := readPDF(t, data); got != text {
		t.Errorf("%q, want %q", got, text)
	}
}

// A citation drawn in several TJs stays on one line: the library's newline after each TJ split it.
func TestPDFCitationInPieces(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	contents := f.stream("", "BT /F1 12 Tf 72 700 Td [(\\(Smith)] TJ [( et al.,)] TJ [( 2019\\))] TJ ET")
	data := f.bytes(f.page(resources(font), contents))
	if s, _ := libraryText(t, data); !strings.Contains(s, "\n") {
		t.Fatal("the library no longer adds a newline after TJ; this test needs a new PDF")
	}
	if got := readPDF(t, data); got != "(Smith et al., 2019)" {
		t.Errorf("%q", got)
	}
}

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"signiﬁcant eﬃcient ﬂow": "significant efficient flow",
		"a vari-\nety of tasks":  "a variety of tasks",
		// A compound the text writes with a hyphen elsewhere keeps it.
		"fine-tuning helps. After fine-\ntuning":  "fine-tuning helps. After fine-tuning",
		"Pre-training first. Then pre-\ntraining": "Pre-training first. Then pre-training",
		// Not a broken word: a capital after the break, a page break, or a hyphen before a number.
		"Smith-\nJones":   "Smith-\nJones",
		"vari-\n\nety":    "vari-\n\nety",
		"pages 10-\n12":   "pages 10-\n12",
		"no hyphens here": "no hyphens here",
		// A compound broken at one of its own hyphens keeps it.
		"the state-of-\nthe-art model": "the state-of-the-art model",
		// Each break is decided on its own: a word over three lines joins at both.
		"a multi-\nline-\nbroken word": "a multilinebroken word",
		"in-\ncon-\nsistent":           "inconsistent",
	}
	for in, want := range cases {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Each PDF in testdata/writers is the same text from a different PDF writer (its README says which
// and how): every sentence must come out whole with its words separated, and each table row on one
// line. The scanned page has no text layer and must give ErrNoText.
func TestPDFWriters(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "writers", "text.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var sentences, rows []string
	for _, l := range strings.Split(string(src), "\n") {
		kind, val, ok := strings.Cut(l, ": ")
		switch {
		case !ok || strings.HasPrefix(l, "#"):
		case kind == "row":
			rows = append(rows, strings.Join(strings.Split(val, " | "), " "))
		default:
			sentences = append(sentences, val)
		}
	}
	files, err := filepath.Glob(filepath.Join("testdata", "writers", "*.pdf"))
	if err != nil || len(files) < 5 {
		t.Fatalf("%d PDFs: %v", len(files), err)
	}
	words := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, f := range files {
		data, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatal(rerr)
		}
		name := filepath.Base(f)
		if name == "scanned.pdf" {
			if _, err := Chunks(context.Background(), name, data); !errors.Is(err, ErrNoText) {
				t.Errorf("%s: %v, want ErrNoText", name, err)
			}
			continue
		}
		text, err := pdfText(context.Background(), data, 1<<20)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		all := words(text)
		for _, s := range sentences {
			if !strings.Contains(all, s) {
				t.Errorf("%s lacks %q:\n%s", name, s, text)
			}
		}
		lines := map[string]bool{}
		for _, l := range strings.Split(text, "\n") {
			lines[words(l)] = true
		}
		for _, r := range rows {
			if !lines[r] {
				t.Errorf("%s has no line %q:\n%s", name, r, text)
			}
		}
	}
}

// A form that draws itself ten times would run 10^10 times at maxFormDepth, each adding text. The
// budget stops it: at the text cap when that's small, by the operators it may run when the cap is
// large, and at once when ctx has ended.
func TestPDFFormBomb(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	bomb := f.reserve()
	f.stream(formDict(resources(font, "Fm", bomb), ""), line(700, "Bomb")+strings.Repeat("/Fm Do ", 10))
	data := f.bytes(f.page(resources(font, "Fm", bomb), f.stream("", "/Fm Do")))
	ctx := context.Background()
	for _, limit := range []int{1000, 1 << 30} {
		start := time.Now()
		text, err := pdfText(ctx, data, limit)
		if err != nil || len(text) > limit || !strings.Contains(text, "Bomb") {
			t.Errorf("limit %d: %d bytes, %v", limit, len(text), err)
		}
		if d := time.Since(start); d > 20*time.Second {
			t.Errorf("limit %d: took %v", limit, d)
		}
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := pdfText(done, data, 1<<30); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

// flateStream adds a stream with dict's entries and data compressed with /FlateDecode, and returns
// its number, for streams too large to write out.
func (f *pdfFile) flateStream(t *testing.T, dict string, data io.Reader) int {
	t.Helper()
	var b bytes.Buffer
	w, err := zlib.NewWriterLevel(&b, zlib.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(w, data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return f.stream(dict+" /Filter /FlateDecode", b.String())
}

// repeated is s n times, as a reader, so a large stream needn't be held in memory.
func repeated(s string, n int) io.Reader {
	return io.LimitReader(&cycle{s: s}, int64(len(s)*n))
}

type cycle struct {
	s string
	i int
}

func (c *cycle) Read(p []byte) (int, error) {
	for n := range p {
		p[n] = c.s[c.i]
		c.i = (c.i + 1) % len(c.s)
	}
	return len(p), nil
}

// plot is a dense figure: 4M path operators, about 64 for each byte of the file it's in.
func plot() io.Reader {
	return io.MultiReader(strings.NewReader("0 0 m\n"), repeated("10 10 l 20 20 l\n", 2_000_000),
		strings.NewReader("S\n"))
}

// A dense figure is read whole, on the page and in a form drawn once: a stream's first run isn't
// counted against the budget, however many operators it has.
func TestPDFDenseFigure(t *testing.T) {
	end := strings.NewReader(line(50, "End marker after the figure"))
	var f pdfFile
	font := f.helvetica()
	onPage := f.bytes(f.page(resources(font), f.flateStream(t, "", io.MultiReader(plot(), end))))
	if text := readPDF(t, onPage); !strings.Contains(text, "End marker after the figure") {
		t.Errorf("on the page: %q", text)
	}

	end = strings.NewReader(line(50, "End marker after the figure"))
	f = pdfFile{}
	font = f.helvetica()
	fig := f.flateStream(t, formDict(resources(font), ""), plot())
	content := f.flateStream(t, "", io.MultiReader(strings.NewReader("/Fig Do\n"), end))
	inForm := f.bytes(f.page(resources(font, "Fig", fig), content))
	if text := readPDF(t, inForm); !strings.Contains(text, "End marker after the figure") {
		t.Errorf("in a form: %q", text)
	}
}

// Streams drawn again are counted: a dense form that draws itself, and pages that share a dense
// content stream, are stopped soon, keeping the text read so far. With no text read, the PDF is
// invalid, not one with no text.
func TestPDFDrawnAgain(t *testing.T) {
	// The budget grows with the file's size, so the PDFs are kept small: the work until it stops is
	// what the test spends, and the race detector makes that 10 to 30 times slower.
	dense := func() io.Reader { return repeated("10 10 l\n", 200_000) }
	const sharing = 100 // pages sharing the dense stream; the budget stops the reading well before
	for _, tc := range []struct {
		name, text string
		data       func() []byte
	}{
		{"dense form drawing itself", "Bomb", func() []byte {
			var f pdfFile
			font := f.helvetica()
			bomb := f.reserve()
			f.flateStream(t, formDict(resources(font, "Fm", bomb), ""),
				io.MultiReader(strings.NewReader(line(700, "Bomb")), dense(), strings.NewReader("/Fm Do /Fm Do")))
			return f.bytes(f.page(resources(font, "Fm", bomb), f.stream("", "/Fm Do")))
		}},
		{"dense form drawing itself, no text", "", func() []byte {
			var f pdfFile
			font := f.helvetica()
			bomb := f.reserve()
			f.flateStream(t, formDict(resources(font, "Fm", bomb), ""),
				io.MultiReader(dense(), strings.NewReader("/Fm Do /Fm Do")))
			return f.bytes(f.page(resources(font, "Fm", bomb), f.stream("", "/Fm Do")))
		}},
		{"pages sharing a dense stream", "Shared", func() []byte {
			var f pdfFile
			font := f.helvetica()
			shared := f.flateStream(t, "", io.MultiReader(strings.NewReader(line(700, "Shared")), dense()))
			pages := make([]int, sharing)
			for i := range pages {
				pages[i] = f.page(resources(font), shared)
			}
			return f.bytes(pages...)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.data()
			start := time.Now()
			text, err := pdfText(context.Background(), data, 1<<30)
			if d := time.Since(start); d > 20*time.Second {
				t.Errorf("took %v", d)
			}
			if tc.text == "" {
				if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "draws too much") {
					t.Errorf("got %q, %v; want ErrInvalid", text, err)
				}
				return
			}
			if err != nil || !strings.Contains(text, tc.text) {
				t.Errorf("got %d bytes, %v", len(text), err)
			}
			if n := strings.Count(text, tc.text); n >= sharing/2 {
				t.Errorf("%q read %d times; the budget should stop it far sooner", tc.text, n)
			}
		})
	}
}

// A stream that inflates far past the file is stopped at the deadline, not read to its end.
func TestPDFInflatingStream(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	data := f.bytes(f.page(resources(font), f.flateStream(t, "", repeated("q Q\n", 50_000_000))))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := pdfText(ctx, data, 1<<30)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v, want the deadline's", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v past a 100ms deadline", d)
	}
}

// streamOffset tells streams apart, and gives the same stream the same offset however it's reached:
// a library upgrade that moves the field fails here, not silently in the budget.
func TestStreamOffset(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	a := f.stream(formDict(resources(font), ""), line(700, "A"))
	b := f.stream(formDict(resources(font), ""), line(700, "B"))
	data := f.bytes(f.page(resources(font, "A", a, "B", b, "A2", a), f.stream("", "/A Do /B Do")))
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	xo := r.Page(1).Resources().Key("XObject")
	offA, okA := streamOffset(xo.Key("A"))
	offB, okB := streamOffset(xo.Key("B"))
	offA2, okA2 := streamOffset(xo.Key("A2"))
	if !okA || !okB || !okA2 || offA == offB || offA != offA2 {
		t.Errorf("A %d %v, B %d %v, A again %d %v", offA, okA, offB, okB, offA2, okA2)
	}
	if _, ok := streamOffset(xo); ok {
		t.Error("a dictionary has an offset")
	}
}

// q saves at most maxSaved states: a stream of q's keeps no more in memory, and a Q past the cap
// restores nothing, so the Qs that match saved states still restore them.
func TestPDFSavedStatesCapped(t *testing.T) {
	run := func(content string) *contentReader {
		var f pdfFile
		font := f.helvetica()
		data := f.bytes(f.page(resources(font), f.stream("", content)))
		r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		b := &budget{ctx: context.Background(), ops: minOps, text: 1 << 20}
		in := &contentReader{g: textState{Th: 1, CTM: identity}, b: b, fonts: map[string]*pdf.Font{}}
		p := r.Page(1)
		in.run(p.V.Key("Contents"), p.Resources(), 0)
		return in
	}
	in := run(strings.Repeat("q ", 100*maxSaved))
	if len(in.saved) != maxSaved {
		t.Errorf("%d states saved, want %d", len(in.saved), maxSaved)
	}
	in = run("1 0 0 1 0 -400 cm q 1 0 0 1 0 400 cm " + strings.Repeat("q ", 3*maxSaved) +
		strings.Repeat("Q ", 3*maxSaved) + "Q " + line(700, "Restored"))
	if len(in.saved) != 0 || in.unsaved != 0 {
		t.Errorf("%d saved, %d unsaved after matching Qs", len(in.saved), in.unsaved)
	}
	if len(in.text) == 0 || in.text[0].Y != 300 {
		t.Errorf("text %v: want it at y 300, under the first cm restored", in.text)
	}
}
