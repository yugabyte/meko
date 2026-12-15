package knowledge

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

const prose = "The committee met again in spring to hear what the survey had found."

// look is a line of a made-up PDF: its text, size and font, and the page it's on (1 when 0). Lines go
// down a page, a blank line's height apart unless tight, when a line is right under the one before.
type look struct {
	text  string
	size  float64
	font  string
	page  int
	tight bool
}

// drawn is the text and lines of a PDF with these lines, as readPages keeps them.
func drawn(looks ...look) (string, []textLine) {
	var out strings.Builder
	lines := make([]textLine, 0, len(looks))
	y, page, from := 750.0, 1, 0
	cells := make([]cell, 0, len(looks))
	for _, l := range looks {
		if p := max(l.page, 1); p != page {
			markTables(lines[from:], cells, nil)
			y, page, from, cells = 750, p, len(lines), nil
			out.WriteString("\n\n")
		}
		if y -= 2 * l.size; l.tight {
			y += 0.8 * l.size
		}
		var pieces []pdf.Text
		x := 72.0
		for _, r := range l.text {
			pieces = append(pieces, pdf.Text{Font: l.font, FontSize: l.size, X: x, Y: y, W: l.size / 2, S: string(r)})
			x += l.size / 2
			if r == '\t' { // a gap between columns
				x += 6 * l.size
			}
		}
		start := out.Len()
		out.WriteString(l.text)
		lines = append(lines, lineOf(pieces, start, out.Len(), page))
		cells = append(cells, cellsOf(pieces)...)
		out.WriteString("\n")
	}
	markTables(lines[from:], cells, nil)
	return out.String(), lines
}

// body is n lines of prose in the usual style.
func body(n int) []look {
	return slices.Repeat([]look{{text: prose, size: 10, font: "Times-Roman"}}, n)
}

// tree is the paths of a PDF's sections, and fails the test when they lose any of its text.
func tree(t *testing.T, titles []string, looks ...look) []string {
	t.Helper()
	text, lines := drawn(looks...)
	sections := pdfSections(text, lines, titles...)
	paths := make([]string, 0, len(sections))
	var all strings.Builder
	for _, s := range sections {
		paths = append(paths, strings.Join(s.path, " > "))
		all.WriteString(s.text)
	}
	if got := strings.Fields(all.String()); !slices.Equal(got, strings.Fields(cleanText(text))) {
		t.Errorf("the sections don't hold the PDF's text:\n%q\nwant\n%q", all.String(), text)
	}
	return paths
}

func join(parts ...[]look) []look { return slices.Concat(parts...) }

func one(text string, size float64, font string) []look {
	return []look{{text: text, size: size, font: font}}
}

func TestPDFSections(t *testing.T) {
	bold := "NimbusRomNo9L-Medi"
	for name, c := range map[string]struct {
		looks []look
		want  []string
	}{
		"numbered, bold at the body's size": {join(body(2), one("2 Methods", 12, bold), one("2.1 Data", 10, bold), body(2),
			one("2.2 Model", 10, bold), body(2), one("3 Results", 12, bold), body(2)),
			[]string{"", "2 Methods > 2.1 Data", "2 Methods > 2.2 Model", "3 Results"}},
		"no numbers: by size, then capitals": {join(one("Our Year", 16, "Arial"), body(1),
			one("OUTLOOK", 12, "Arial"), body(1),
			one("Costs", 12, "Arial"), body(1), one("People", 16, "Arial"), body(4)),
			[]string{"Our Year", "Our Year > OUTLOOK", "Our Year > OUTLOOK > Costs", "People"}},
		"same number depth, another style": {join(one("1 Scope", 12, bold), body(2),
			one("2 Terms", 12, "Times-Roman"), body(2)),
			[]string{"1 Scope", "2 Terms"}},
		"roman numerals over letters in italics": {join(one("II. METHODS", 10, "Times-Roman"), body(1),
			one("A. Update rules", 10, "Times-Italic"), body(1), one("III. RESULTS", 10, "Times-Roman"), body(2)),
			[]string{"II. METHODS", "II. METHODS > A. Update rules", "III. RESULTS"}},
		"over two lines": {join(body(1), []look{{text: "How the committee", size: 14, font: bold},
			{text: "reached its view", size: 14, font: bold, tight: true}}, body(2)),
			[]string{"", "How the committee reached its view"}},
		"a cover's date heads everything": {join(one("August 2020", 30, "Arial"), one("1 Scope", 12, bold), body(3),
			one("2 Terms", 12, bold), body(3)), []string{"", "1 Scope", "2 Terms"}},
	} {
		if got := tree(t, nil, c.looks...); !slices.Equal(got, c.want) {
			t.Errorf("%s: sections %q, want %q", name, got, c.want)
		}
	}

	// The document's title heads no section, whether it's the Info title or the first page's.
	looks := join(one("Spring Survey", 20, bold), body(1), one("Findings", 12, bold), body(2))
	if got := tree(t, []string{"", "Spring Survey"}, looks...); !slices.Equal(got, []string{"", "Findings"}) {
		t.Errorf("with a title: sections %q", got)
	}
}

// Lines that stand out but head nothing make no section.
func TestPDFNotHeadings(t *testing.T) {
	bold := "Arial-BoldMT"
	paragraph := slices.Repeat([]look{{text: "Please read every page here", size: 10, font: bold, tight: true}}, 6)
	header := func(p int) []look {
		page := join(one(fmt.Sprintf("Annual Report %d", p), 14, bold), body(3))
		for i := range page {
			page[i].page = p
		}
		return page
	}
	for name, looks := range map[string][]look{
		"a caption":           one("Table 2: Costs by year", 10, bold),
		"a table's row":       one("Region\tSales\tCosts", 10, bold),
		"a contents entry":    one("Findings ........ 12", 12, bold),
		"an address":          one("Write to alice@example.com", 12, bold),
		"a person":            one("Alice B. Smith", 12, bold),
		"authors":             one("Alice Smith, Bob Jones, Cara Brown, Dan White", 12, bold),
		"a list item":         one("• Bring the form", 10, bold),
		"a sentence's middle": one("which the survey found", 10, bold),
		"a broken word":       one("Controllable text generation Re-", 10, bold),
		"numbers":             one("12 345 678 (90)", 12, bold),
		"a bold paragraph":    paragraph,
		"labels with no prose": join(one("Assets", 10, bold), one("Cash", 10, "Arial"),
			one("Stock", 10, "Arial"), one("Land", 10, "Arial")),
		"plain text, body size": one("Example University", 10, "Times-Roman"),
		"a running header":      join(header(2), header(3), header(4)),
	} {
		if got := tree(t, nil, join(body(8), looks, body(2))...); len(got) != 1 || got[0] != "" {
			t.Errorf("%s: sections %q, want none", name, got)
		}
	}
	if got := tree(t, nil); len(got) != 0 {
		t.Errorf("no text: sections %q", got)
	}
}

// A PDF's chunks carry their section, its heading is kept in the text, and each fits a chunk.
func TestPDFSectionChunks(t *testing.T) {
	lines := []pdfLine{{18, "Spring Survey"}, {10, prose}, {14, "1 Findings"}, {10, prose},
		{12, "1.1 Costs"}, {10, prose}, {10, prose}}
	got := chunksOf(t, "s.pdf", string(sizedPDF("", lines...)))
	want := []string{
		"Document: Spring Survey\n\nSpring Survey\n" + prose,
		"Document: Spring Survey\nSection: 1 Findings\n\n1 Findings\n" + prose,
		"Document: Spring Survey\nSection: 1 Findings > 1.1 Costs\n\n1.1 Costs\n" + prose + "\n" + prose,
	}
	if !slices.Equal(got, want) {
		t.Errorf("chunks %q, want %q", got, want)
	}

	// Past the lines kept to find headings in, a PDF is one section under its title.
	text, all := drawn(join(one("1 Findings", 14, "Arial"), body(2))...)
	if s := pdfSections(text, nil); len(s) != 1 || s[0].path != nil || !strings.Contains(s[0].text, "1 Findings") {
		t.Errorf("without its lines: %+v (%d lines)", s, len(all))
	}
}

// A table's bold labels make no section, and the headings around it still do.
func TestPDFTableLabels(t *testing.T) {
	bold, plain := "Arial-BoldMT", "Arial"
	row := func(s string) []look { return one(s, 10, plain) }
	long := "Preferred shares issued at the start of the year and still held"
	statement := join(row("\t2026\t2025"), one("Assets", 10, bold), row("Cash\t1,250\t1,100"), row("Stock\t300\t280"),
		one("Liabilities", 10, bold), row(long), row("by the founders\t90\t85"), row("Loans\t410\t390"))
	got := tree(t, nil, join(body(2), one("Balance sheet notes", 14, bold), body(1), statement,
		one("Outlook", 14, bold), body(2))...)
	if want := []string{"", "Balance sheet notes", "Outlook"}; !slices.Equal(got, want) {
		t.Errorf("sections %q, want %q", got, want)
	}

	// A label with its text beside it, not under it, heads nothing.
	text, lines := drawn(join(body(1), one("Website", 13, plain), body(1))...)
	lines[2].y, lines[2].x0, lines[2].x1 = lines[1].y, lines[1].x1+20, lines[1].x1+400
	if h := pdfHeadings(text, lines[1:]); len(h) != 0 {
		t.Errorf("a label beside its text: headings %+v", h)
	}
}

// Lines drawn around cells make a table: one frame, or a page's, doesn't.
func TestPDFGrids(t *testing.T) {
	frame := func(x0, y0, x1, y1 float64) []box {
		return []box{{x0, y0, x1, y0}, {x0, y1, x1, y1}, {x0, y0, x0, y1}, {x1, y0, x1, y1}}
	}
	label := textLine{x0: 80, x1: 120, y: 705, size: 10, letters: 6, end: 6}
	for name, c := range map[string]struct {
		rules []box
		want  bool
	}{
		"two cells": {slices.Concat(frame(72, 700, 200, 720), frame(200, 700, 400, 720)), true},
		"lines broken at a column": {[]box{{72, 720, 200, 720}, {200, 720, 400, 720},
			{72, 690, 200, 690}, {200, 690, 400, 690}}, true},
		"lines over and under a heading": {[]box{{72, 720, 400, 720}, {72, 690, 400, 690}}, false},
		"a framed heading":               {frame(72, 700, 400, 720), false},
		"a page in a frame, halved":      {append(frame(40, 40, 560, 760), box{300, 40, 300, 760}), false},
		"a drawing, too many lines":      {slices.Repeat(frame(72, 700, 200, 720), maxRules), false},
		"cells elsewhere on the page":    {slices.Concat(frame(72, 100, 200, 120), frame(200, 100, 400, 120)), false},
	} {
		lines := []textLine{label}
		if markTables(lines, nil, c.rules); lines[0].table != c.want {
			t.Errorf("%s: in a table %v, want %v", name, lines[0].table, c.want)
		}
	}
}

// A PDF's own drawn lines are read, as rectangles or as strokes, moved by the page's matrix.
func TestPDFRuledForm(t *testing.T) {
	var f pdfFile
	font := f.helvetica()
	text := func(y, size int, s string) string {
		return fmt.Sprintf("BT /F1 %d Tf 1 0 0 1 80 %d Tm (%s) Tj ET\n", size, y, s)
	}
	words := text(720, 10, prose) + text(680, 10, "BASIS FOR ASSESSMENT") + text(660, 10, prose) + text(640, 10, prose)
	for name, c := range map[string]struct {
		draw string
		want string
	}{
		"no lines":    {"", "BASIS FOR ASSESSMENT"},
		"rectangles":  {"q 2 0 0 2 0 0 cm 36 317 220 33 re 256 317 40 33 re S Q\n", ""},
		"strokes":     {"72 635 m 500 635 l 500 700 l 72 700 l h 300 635 m 300 700 l S\n", ""},
		"not painted": {"72 635 428 65 re 500 635 80 65 re n\n", "BASIS FOR ASSESSMENT"},
	} {
		page := f.page(resources(font, "", 0), f.stream("", c.draw+words))
		_, sections, err := pdfDocument(t.Context(), f.bytes(page), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(sections[len(sections)-1].path, " > "); got != c.want {
			t.Errorf("%s: last section %q, want %q", name, got, c.want)
		}
	}
}

// A numbered heading whose parent wasn't found goes under no other number, only under what holds both.
func TestPDFMissingParent(t *testing.T) {
	got := tree(t, nil, join(one("2 Methods", 14, "Arial-BoldMT"), body(2), one("2.1 Data", 12, "Arial-BoldMT"), body(2),
		one("3.2 Robustness", 12, "Arial-BoldMT"), body(2), one("3.2.1 Attacks", 11, "Arial-BoldMT"), body(2))...)
	want := []string{"2 Methods", "2 Methods > 2.1 Data", "3.2 Robustness", "3.2 Robustness > 3.2.1 Attacks"}
	if !slices.Equal(got, want) {
		t.Errorf("sections %q, want %q", got, want)
	}
}

// A paper's authors, above its abstract, are no section.
func TestPDFAuthors(t *testing.T) {
	got := tree(t, nil, join(one("Alice Smith and Bob Jones", 12, "Arial-BoldMT"), body(2),
		one("Abstract", 12, "Arial-BoldMT"), body(2), one("1 Introduction", 12, "Arial-BoldMT"), body(2))...)
	if want := []string{"", "Abstract", "1 Introduction"}; !slices.Equal(got, want) {
		t.Errorf("sections %q, want %q", got, want)
	}
}

// What a heading's text may be, and what is left of it.
func TestPDFHeadingText(t *testing.T) {
	for s, want := range map[string]string{
		"Brown v. Board":           "Brown v. Board",
		"Comparing Q1 and Q2":      "Comparing Q1 and Q2",
		"Costs by year. We":        "Costs by year",
		"\uFFFD Negative examples": "",
		"(SWEM)":                   "",
		"B r u c eI":               "",
		"Alice Smith1 Bob Jones2":  "",
	} {
		got := tree(t, nil, join(body(2), one(s, 13, "Arial-BoldMT"), body(2))...)
		if last := got[len(got)-1]; last != want {
			t.Errorf("%q: section %q, want %q", s, last, want)
		}
	}
}

// Bold lines in a paragraph, a figure's small text and an example list's items head nothing.
func TestPDFNotSections(t *testing.T) {
	const bold = "Arial-BoldMT"
	for name, c := range map[string]struct {
		looks []look
		want  []string
	}{
		"a sentence that goes on": {join(body(2), one("Makes me wonder why everyone", 10, bold),
			[]look{{text: "likes to walk so far on such a cold day up in the hills.", size: 10, font: "Arial", tight: true}},
			body(1)), []string{""}},
		"a figure's small text": {join(body(3), one("Movie Reviews", 6.4, bold),
			one("In this story they plan to take over the whole world and fail.", 5.2, "Arial"), body(3)), []string{""}},
		"an example list": {join(one("4. Difficult Examples", 14, bold), body(2),
			one("1. First example sentence", 10, bold), body(2)),
			[]string{"4. Difficult Examples"}},
		"an appendix numbered anew": {join(one("4. Results", 14, bold), body(6), one("Human Interaction", 14, bold), body(2),
			one("1. Human roles", 11, bold), body(2)),
			[]string{"4. Results", "Human Interaction", "Human Interaction > 1. Human roles"}},
	} {
		if got := tree(t, nil, c.looks...); !slices.Equal(got, c.want) {
			t.Errorf("%s: sections %q, want %q", name, got, c.want)
		}
	}
}
