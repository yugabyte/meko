package knowledge

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

const (
	// maxPDFLines is how many lines of a PDF are kept to find its headings in, about 25 MB of them.
	// A PDF with more keeps its title only.
	maxPDFLines = 1 << 18
	// headingScale is how much larger than the body a line must be to stand out by size alone.
	headingScale = 1.08
	// maxHeadingLines is the most lines one heading runs over; more is a paragraph that's all bold.
	maxHeadingLines = 3
)

// textLine is one line of a PDF's text: where it is in the text (bytes) and on its page (points),
// and what it looks like.
type textLine struct {
	start, end int
	page       int
	x0, x1, y  float64
	size       float64
	letters    int
	bold       bool // nearly all its letters are in a bold font
	italic     bool // nearly all its letters are in an italic font
	caps       bool // all its letters are capitals
	gaps       bool // it has a gap like a table row's, past a number at its start
	table      bool // it's in a table with drawn lines (markTables)
	row        bool // it's in a table without, or labels one
}

// boldFonts are what fonts' names call their bold weights. Medi is Nimbus's (LaTeX's Times), CMBX and
// SFBX Computer Modern's.
var boldFonts = regexp.MustCompile(`(?i)bold|black|heavy|medi|demi|cmbx|cmssbx|sfbx|[-,]bd|-b$`)

var italicFonts = regexp.MustCompile(`(?i)ital|obli|cmti|sfti|[-,]it$`)

// lineOf describes a line's pieces, whose text is from start to end. usual pieces are letters and
// digits: a space or a dot in another font says nothing about the line.
func lineOf(pieces []pdf.Text, start, end, page int) textLine {
	l := textLine{start: start, end: end, page: page, x0: math.Inf(1), x1: math.Inf(-1), caps: true}
	bold, italic, marks, upper := 0, 0, 0, 0
	largest := 0.0
	sizes := map[float64]int{}
	prevEnd, seen := math.NaN(), false
	run, runX := 0, math.NaN() // letters with no width drawn at runX, taken as half their size each
	font, isBold, isItalic := "", false, false
	for _, p := range pieces {
		if strings.TrimSpace(p.S) == "" {
			continue
		}
		if p.Font != font { // matched once a run, not once a letter
			font, isBold, isItalic = p.Font, boldFonts.MatchString(p.Font), italicFonts.MatchString(p.Font)
		}
		size := math.Abs(p.FontSize)
		if !math.IsNaN(prevEnd) && seen && p.X-prevEnd > 2*math.Max(size, 1) {
			l.gaps = true
		}
		if prevEnd = p.X + p.W; p.W <= 0 {
			if math.Abs(p.X-runX) > 0.01 {
				run, runX = 0, p.X
			}
			run++
			prevEnd = p.X + 0.5*size*float64(run)
		}
		l.x0, l.x1 = math.Min(l.x0, p.X), math.Max(l.x1, prevEnd)
		for _, r := range p.S {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				continue
			}
			if unicode.IsLetter(r) {
				l.letters++
				seen = true
				if unicode.IsUpper(r) {
					upper++
				} else if unicode.IsLower(r) {
					l.caps = false
				}
			}
			marks++
			largest = math.Max(largest, size)
			sizes[math.Round(size*10)/10]++
			l.y += p.Y
			if isBold {
				bold++
			}
			if isItalic {
				italic++
			}
		}
	}
	if marks > 0 {
		l.y /= float64(marks)
	}
	l.bold = marks > 0 && bold*10 >= marks*9
	l.italic = marks > 0 && italic*10 >= marks*8
	l.caps = l.caps && upper >= 4
	most := 0
	for s, n := range sizes {
		if n > most || n == most && s > l.size {
			l.size, most = s, n
		}
	}
	if l.caps { // small capitals are drawn smaller after each word's first letter
		l.size = largest
	}
	return l
}

// pdfHeading is a heading in a PDF's text: the lines from first to last, and what ranks it.
type pdfHeading struct {
	first, last int
	text        string
	number      string // "3.1", or "" without one
	depth       int    // how deep its number is ("3.1" is 2), or 0 without one
	series      byte   // what its number counts in: '1', 'I' or 'A'
	size        float64
	bold, caps  bool
	italic      bool
}

// under says whether h belongs under heading p before it: its number is deeper, or, when numbers
// don't settle it, it's smaller, or as large and less marked (not in capitals, not bold, in italics).
func (h pdfHeading) under(p pdfHeading) bool {
	if h.depth > 1 && p.depth > 0 && h.series == p.series { // not "4.2" under "3", when "4" wasn't found
		return strings.HasPrefix(h.number, p.number+".")
	}
	if h.depth > 0 && p.depth > 0 && (h.depth != p.depth || h.series == p.series) {
		return h.depth > p.depth
	}
	if math.Abs(h.size-p.size) > 0.05*p.size {
		return h.size < p.size
	}
	if h.caps != p.caps {
		return p.caps
	}
	if h.bold != p.bold {
		return p.bold
	}
	return h.italic && !p.italic
}

var (
	// headingNumber starts a numbered heading: "3", "3.1.", "IV.", "A.2", "§ 12.3", "Article 5".
	headingNumber = regexp.MustCompile(`^(?:§+\s*|(?i:section|article|chapter|part|appendix|annex|schedule|item)\s+)?` +
		`((?:\d{1,3}|[A-Z]|[IVX]{1,5})(?:\.\d{1,3})*)[.):]?(?:\s+|$)`)
	// caption starts a figure's or a table's caption.
	caption = regexp.MustCompile(`(?i)^(?:fig(?:ure|\.)?|table|tab\.|chart|exhibit|algorithm|listing|scheme)\s*` +
		`[\dIVXA-Z]+(?:[.\-]\d+)*\s*(?:[.:|)–—-]|$)`)
	// nextSentence is a sentence's first word after another's end, which "v." and "Dept." aren't.
	nextSentence = regexp.MustCompile(`\p{Ll}{4}(\. \p{Lu}\p{Ll}*)$`)
	// firstWord is a sentence's first word at the end of a bold opening's line: "Extractive models In".
	firstWord = regexp.MustCompile(` (?:In|The|We|A|An|This|These|It|To|For|Our|As|If|On|When|There)$`)
	// tableNumber starts a numbered heading that can't be a row of a table with no drawn lines.
	tableNumber = regexp.MustCompile(`^\d{1,2}(?:\.\d{1,2})*\.?\s+\p{Lu}`)
	// abstract starts a paper's abstract, which its authors' names come before.
	abstract = regexp.MustCompile(`(?i)^(?:abstract|summary|zusammenfassung|r[ée]sum[ée]n?)\b`)
	hasWord  = regexp.MustCompile(`\p{L}{2}`) // unlike "B C D", a spreadsheet's columns
	digits   = regexp.MustCompile(`\d+`)
)

// pdfHeadings finds a PDF's headings by how they look: at most maxHeadingLines lines in one style
// that stand out from the prose after them. Comparing with that prose, not with the whole file's usual
// text, is what lets a report set its letter, its notes and its sidebars in different sizes.
func pdfHeadings(text string, lines []textLine) []pdfHeading {
	body := bodyStyle(lines)
	if body.size <= 0 {
		return nil
	}
	furniture := runningLines(text, lines)
	var out []pdfHeading
	for i := 0; i < len(lines); {
		if furniture[i] || !couldHead(text, lines[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(lines) && !furniture[j] && continues(text, lines[j-1], lines[j]) && couldHead(text, lines[j]) {
			j++
		}
		if h, ok := headingOf(text, lines, i, j); ok && !inBlock(lines, i, j) && !midParagraph(text, lines, i, j) {
			if prose, ok := proseAfter(text, lines, furniture, j, body); ok && standsOut(text, lines[i], prose, body) {
				out = append(out, h)
			}
		}
		i = j
	}
	return dropAuthors(text, lines, dropLists(out))
}

// dropLists drops a list's bold items: "1." in smaller type after the heading "4.", with no heading
// as large as that one between them.
func dropLists(heads []pdfHeading) []pdfHeading {
	var top pdfHeading
	at := 0
	return slices.DeleteFunc(heads, func(h pdfHeading) bool {
		n, err := strconv.Atoi(h.number)
		switch {
		case err == nil && top.number != "" && n <= at && h.size < 0.95*top.size:
			return true
		case err == nil:
			top, at = h, n
		case h.depth == 0 && h.size >= 0.95*top.size:
			top, at = pdfHeading{}, 0
		}
		return false
	})
}

// dropAuthors drops the headings before a paper's abstract, on its page: its authors, not its sections.
func dropAuthors(text string, lines []textLine, heads []pdfHeading) []pdfHeading {
	for i, l := range lines {
		if l.page > lines[0].page+1 {
			break
		}
		if abstract.MatchString(lineText(text, l)) {
			return slices.DeleteFunc(heads, func(h pdfHeading) bool {
				return h.first < i && lines[h.first].page == l.page && h.depth == 0
			})
		}
	}
	return heads
}

func lineText(text string, l textLine) string { return strings.TrimSpace(text[l.start:l.end]) }

// midParagraph says whether the lines from i to j are bold words in a paragraph: right under a line that
// doesn't end a sentence, with the next line right under them or none left on the page.
func midParagraph(text string, lines []textLine, i, j int) bool {
	tight := func(a, b textLine) bool {
		gap := a.y - b.y
		return a.page == b.page && gap > 0 && gap <= 1.35*math.Max(a.size, b.size) && a.x0 <= b.x1 && b.x0 <= a.x1
	}
	last := j >= len(lines) || lines[j].page != lines[j-1].page // a paragraph's, or a caption's, on its page
	if i == 0 || !tight(lines[i-1], lines[i]) || !last && !tight(lines[j-1], lines[j]) {
		return false
	}
	before := lineText(text, lines[i-1])
	return len(strings.Fields(before)) >= 5 && !strings.ContainsAny(before[len(before)-1:], ".:;!?")
}

// balanced says whether every closing bracket in s has its opening one before it.
func balanced(s string) bool {
	open := 0
	for _, r := range s {
		switch r {
		case '(', '[':
			open++
		case ')', ']':
			if open--; open < 0 {
				return false
			}
		}
	}
	return true
}

// bodyStyle is a line in the style most of a PDF's letters are in: its size, and whether it's bold.
func bodyStyle(lines []textLine) textLine {
	type style struct {
		size float64
		bold bool
	}
	letters := map[style]int{}
	for _, l := range lines {
		letters[style{math.Round(l.size*2) / 2, l.bold}] += l.letters
	}
	var body style
	most := 0
	for s, n := range letters {
		if s.size > 0 && (n > most || n == most && s.size < body.size) {
			body, most = s, n
		}
	}
	return textLine{size: body.size, bold: body.bold}
}

// runningLines are the lines that repeat at about the same height on several pages: page headers and
// footers. Their numbers may differ.
func runningLines(text string, lines []textLine) map[int]bool {
	type key struct {
		text string
		y    int
	}
	pages, last, pageCount := map[key]int{}, map[key]int{}, 0
	at := func(l textLine, d int) key {
		return key{digits.ReplaceAllString(strings.ToLower(lineText(text, l)), "#"), int(math.Round(l.y/6)) + d}
	}
	for i, l := range lines {
		if i == 0 || l.page != lines[i-1].page {
			pageCount++
		}
		if k := at(l, 0); last[k] != l.page {
			last[k] = l.page
			pages[k]++
		}
	}
	out := map[int]bool{}
	for i, l := range lines {
		if n := pages[at(l, -1)] + pages[at(l, 0)] + pages[at(l, 1)]; n >= 3 || n == 2 && pageCount <= 4 {
			out[i] = true
		}
	}
	return out
}

// couldHead says whether a line reads like a heading, or part of one, whatever its style.
func couldHead(text string, l textLine) bool {
	if l.letters < 3 || l.gaps || l.table {
		return false
	}
	s := lineText(text, l)
	if l.row && !tableNumber.MatchString(s) {
		return false
	}
	name := s[len(headingNumber.FindString(s)):] // "2.1 Data" is judged by "Data"
	if name == "" {                              // "Appendix A:", its name on the next line
		name = s
	}
	return runes(s) <= maxHeading && wordy(name, 0.6) && !caption.MatchString(s) && !notHeading.MatchString(s)
}

// standsOut says whether a heading's line stands out from the prose after it: larger (an author's
// name in the body's own size over a small abstract isn't), or about as large and bold, in capitals, or
// numbered and in italics, where the prose isn't.
func standsOut(text string, l, prose, body textLine) bool {
	if l.size < 0.85*body.size { // a figure's text, or a footnote's
		return false
	}
	plain := !l.bold && !l.caps && math.Abs(l.size-body.size) <= 0.05*body.size
	if l.size >= prose.size*headingScale && !plain {
		return true
	}
	if l.size < prose.size*0.88 && (!l.caps || l.size < prose.size*0.8) {
		return false
	}
	s := lineText(text, l)
	number := headingNumber.FindString(s)
	return l.bold && !prose.bold || l.caps && l.letters >= 5 && wordy(s[len(number):], 0.75) ||
		l.italic && !prose.italic && len(strings.TrimSpace(number)) > 1 && number != s // not "A" or "I", a word
}

// inBlock says whether the lines from i to j are part of a block of more than maxHeadingLines lines
// in one size and weight: a paragraph set large or bold.
func inBlock(lines []textLine, i, j int) bool {
	same := func(a, b textLine) bool {
		gap := a.y - b.y
		return a.page == b.page && gap > 0 && gap <= 1.5*a.size && math.Abs(a.size-b.size) <= 0.05*a.size && a.bold == b.bold
	}
	n := j - i
	for k := i; k > 0 && same(lines[k-1], lines[k]) && n <= maxHeadingLines; k-- {
		n++
	}
	for k := j; k < len(lines) && same(lines[k-1], lines[k]) && n <= maxHeadingLines; k++ {
		n++
	}
	return n > maxHeadingLines
}

// notHeading is in lines that may stand out but head nothing: a contents page's dot leaders,
// addresses on the web or by mail, list items (their bullet may not decode), words all in brackets,
// letters set apart, names with their affiliations' numbers ("Alice Smith1 Bob Jones2"), and people's
// names with an initial ("Alice B. Smith").
var notHeading = regexp.MustCompile(`\.{4}|(?:\. ){4}|://|www\.|\S@\S|^[^\p{L}\p{M}\p{N}(\[“"'‘«¿¡§#]|^\([^()]*\)$|` +
	`(?:^| )\p{L} \p{Ll} \p{L} |\p{Ll}\d[, ].*\p{Ll}\d(?:[, ]|$)|` +
	`^(?:\p{Lu}[\p{L}’'-]+ )+\p{Lu}\. ?\p{Lu}[\p{L}’'-]+$`)

// wordy says whether at least share of s, less its spaces, is letters.
func wordy(s string, share float64) bool {
	letters, all := 0, 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			all++
			if unicode.IsLetter(r) {
				letters++
			}
		}
	}
	return all > 0 && float64(letters) >= share*float64(all)
}

// proseAfter is the first line of prose after a heading that ends before line j, or false when
// there's none soon after it: names by a signature, a table's labels and a picture's have none.
// After a heading that ends its page it's body, as though the next page went on with it.
func proseAfter(text string, lines []textLine, furniture map[int]bool, j int, body textLine) (textLine, bool) {
	for k, others := j, 0; k < len(lines) && others < proseWithin; k++ {
		l := lines[k]
		if l.page != lines[j-1].page {
			return body, true
		}
		if l.letters == 0 || furniture[k] {
			continue
		}
		s := lineText(text, l)
		if h := lines[j-1]; l.y > h.y-0.5*h.size || l.x0 > h.x1 || l.x1 < h.x0 { // beside it, as a label's cell is
			others++
			continue
		}
		if !l.gaps && !l.caps && len(strings.Fields(s)) >= 5 && runes(s) >= 30 && wordy(s, 0.7) && !l.bold {
			return l, true
		}
		others++
	}
	return textLine{}, false
}

// proseWithin is how many lines after a heading its prose starts in, other headings' included.
const proseWithin = 2

// continues says whether line b carries on the heading that line a is in: just below it, in its style.
func continues(text string, a, b textLine) bool {
	gap := a.y - b.y
	return a.page == b.page && gap > 0 && gap <= 1.5*a.size && math.Abs(a.size-b.size) <= 0.05*a.size &&
		a.bold == b.bold && a.caps == b.caps && a.italic == b.italic && !headingNumber.MatchString(lineText(text, b))
}

// goesOn says whether the line before line j runs on into it: right below, as large, in small letters.
func goesOn(text string, lines []textLine, j int) bool {
	if j >= len(lines) {
		return false
	}
	a, b := lines[j-1], lines[j]
	gap := a.y - b.y
	first, _ := utf8.DecodeRuneInString(lineText(text, b))
	return a.page == b.page && gap > 0 && gap <= 1.5*a.size && math.Abs(a.size-b.size) <= 0.05*a.size &&
		unicode.IsLower(first)
}

// headingOf is the heading the lines from i to j make, or false when they're more like text.
func headingOf(text string, lines []textLine, i, j int) (pdfHeading, bool) {
	if j-i > maxHeadingLines {
		return pdfHeading{}, false
	}
	var parts []string
	for _, l := range lines[i:j] {
		parts = append(parts, lineText(text, l))
	}
	s := strings.Join(strings.Fields(cleanText(strings.Join(parts, "\n"))), " ")
	// "Costs by year. We": a bold opening, and its text's first word
	opening := false
	if m := nextSentence.FindStringSubmatchIndex(s); m != nil {
		s, opening = s[:m[2]], true
	}
	if !opening && !headingNumber.MatchString(s) && goesOn(text, lines, j) {
		m := firstWord.FindStringIndex(s)
		if m == nil {
			return pdfHeading{}, false
		}
		s = s[:m[0]]
	}
	bare := s[len(headingNumber.FindString(s)):] // "1)" opens no bracket
	if runes(s) > maxHeading || !lines[i].caps && !hasWord.MatchString(s) || !balanced(bare) ||
		notHeading.MatchString(s) {
		return pdfHeading{}, false
	}
	h := pdfHeading{first: i, last: j - 1, text: s, size: lines[i].size, bold: lines[i].bold,
		caps: lines[i].caps, italic: lines[i].italic}
	if m := headingNumber.FindStringSubmatch(s); m != nil {
		h.number, h.depth = m[1], strings.Count(m[1], ".")+1
		switch first := strings.SplitN(m[1], ".", 2)[0]; {
		case first[0] <= '9':
			h.series = '1'
		case strings.Trim(first, "IVX") == "": // "I", "V" and "X" may be letters: then their style tells
			h.series = 'I'
		default:
			h.series = 'A'
		}
	}
	if first, _ := utf8.DecodeRuneInString(s); h.depth == 0 && (unicode.IsLower(first) || strings.Count(s, ",") > 2) {
		return h, false // the middle of a sentence, or a list of authors
	}
	switch s[len(s)-1] {
	case ':':
		if len(strings.Fields(s)) == 1 { // "Notes:"
			return h, false
		}
	case ',', ';', '-': // a hyphen breaks a word that goes on as text: a paragraph's bold opening
		return h, false
	case '.':
		if n := len(strings.Fields(s)); n > 8 || n == 1 {
			return h, false
		}
	}
	return h, true
}

// pdfSections cuts a PDF's text at its headings. A section's path is its heading under the ones it
// belongs to, and its text starts with the heading's own line, so a line wrongly taken for one isn't
// lost. A heading with nothing under it but the next one goes with that one's text. titles are the
// document's, which head all of it and so no section.
func pdfSections(text string, lines []textLine, titles ...string) []section {
	heads := slices.DeleteFunc(pdfHeadings(text, lines), func(h pdfHeading) bool { return isTitle(h.text, titles) })
	heads = dropCovers(heads, lines, len(text))
	var out []section
	var open []pdfHeading
	var path []string
	start, after, compounds := 0, 0, compoundWords(text) // after is the line after the last heading
	add := func(end int) {
		if s := joinBroken(text[start:end], compounds); strings.TrimSpace(s) != "" {
			out = append(out, section{path: path, text: s})
		}
		start = end
	}
	for _, h := range heads {
		if hasLine(lines[after:h.first]) {
			add(lines[h.first].start)
		}
		open = append(above(open, h), h)
		path = nil
		for _, o := range open[max(0, len(open)-maxPDFDepth):] {
			path = append(path, o.text)
		}
		after = h.last + 1
	}
	add(len(text))
	return out
}

// above is the headings of open, each under the one before, that h belongs under.
func above(open []pdfHeading, h pdfHeading) []pdfHeading {
	for len(open) > 0 && !h.under(open[len(open)-1]) {
		open = open[:len(open)-1]
	}
	return open
}

// dropCovers drops the headings with no number that others are under and that head over half of the text: a cover's
// date or publisher, set larger than any heading. It would be in every chunk and say nothing of where
// the chunk is from.
func dropCovers(heads []pdfHeading, lines []textLine, size int) []pdfHeading {
	for {
		type opened struct{ i, children int }
		var open []opened
		cover := -1
		end := func(o opened, at int) {
			if cover < 0 && o.children > 0 && heads[o.i].depth == 0 &&
				2*(at-lines[heads[o.i].first].start) > size {
				cover = o.i
			}
		}
		for i, h := range heads {
			for len(open) > 0 && !h.under(heads[open[len(open)-1].i]) {
				end(open[len(open)-1], lines[h.first].start)
				open = open[:len(open)-1]
			}
			if n := len(open); n > 0 {
				open[n-1].children++
			}
			open = append(open, opened{i: i})
		}
		for _, o := range open {
			end(o, size)
		}
		if cover < 0 {
			return heads
		}
		heads = slices.Delete(heads, cover, cover+1)
	}
}

// maxPDFDepth is how many headings deep a PDF's sections nest.
const maxPDFDepth = 6

// hasLine says whether any of lines has a letter.
func hasLine(lines []textLine) bool {
	return slices.ContainsFunc(lines, func(l textLine) bool { return l.letters > 0 })
}

// isTitle says whether a heading is one of a document's titles, or one of its lines.
func isTitle(s string, titles []string) bool {
	return slices.ContainsFunc(titles, func(t string) bool {
		return strings.Contains(strings.ToLower(t), strings.ToLower(s)) && 2*len(s) >= len(t)
	})
}
