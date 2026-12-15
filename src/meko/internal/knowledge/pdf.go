package knowledge

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// pdfText is a PDF's text, page by page, at most limit bytes. Pieces of text are taken in the order
// the page draws them, with a line break where the next one starts on another line, and spaces
// between words as writeLine finds them, since PDFs often draw words, or letters, one at a time. A
// page the library can't parse is skipped, so one bad page doesn't cost the rest; a PDF none of whose
// pages could be read is invalid. The text is cleaned (cleanText) before it's returned. Reading
// stops early, keeping what it has, once the work a budget allows is spent (see budget).
func pdfText(ctx context.Context, data []byte, limit int) (string, error) {
	_, pages, err := openPDF(ctx, data, limit)
	if err != nil {
		return "", err
	}
	return cutText(cleanText(pages.text), limit), nil
}

// pdfDocument is a PDF's title and its sections (pdfSections), of at most limit bytes of text. The
// title is its Info dictionary's /Title when that looks like one (pdfInfoTitle), else the largest
// text on its first page with text (pageTitle), else "". A PDF with no headings, or with too many
// lines to find them in, is one section.
func pdfDocument(ctx context.Context, data []byte, limit int) (title string, sections []section, err error) {
	r, pages, err := openPDF(ctx, data, limit)
	if err != nil {
		return "", nil, err
	}
	info, drawn := pdfInfoTitle(r), pageTitle(pages.first)
	title = info
	if title == "" {
		title = drawn
	}
	if pages.lines == nil || len(pages.text) > limit {
		return title, []section{{text: cutText(cleanText(pages.text), limit)}}, nil
	}
	return title, pdfSections(pages.text, pages.lines, info, drawn), nil
}

// pdfPages is what a PDF's pages hold: their text as drawn, not cleaned yet, its lines, or none when
// there are more than maxPDFLines, and the pieces of the first page that has text.
type pdfPages struct {
	text  string
	lines []textLine
	first []pdf.Text
}

// openPDF opens a PDF and reads its pages until their text passes limit bytes.
func openPDF(ctx context.Context, data []byte, limit int) (*pdf.Reader, pdfPages, error) {
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if errors.Is(err, pdf.ErrInvalidPassword) {
		return nil, pdfPages{}, invalid("the PDF is encrypted")
	}
	if err != nil {
		return nil, pdfPages{}, invalid("the PDF couldn't be read")
	}
	pages, err := readPages(ctx, r, len(data), limit)
	return r, pages, err
}

// readPages reads a PDF of size bytes a page at a time, until its text passes limit bytes.
func readPages(ctx context.Context, r *pdf.Reader, size, limit int) (pdfPages, error) {
	var out strings.Builder
	var pages pdfPages
	many := false
	read, broken := 0, 0
	b := &budget{ctx: ctx, ops: opsPerByte*size + minOps, text: limit}
	for i := 1; i <= r.NumPage() && b.stopped == nil && out.Len() <= limit; i++ {
		if err := ctx.Err(); err != nil {
			return pdfPages{}, err
		}
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		texts, rules, ok := pageText(p, b)
		if !ok {
			broken++
			continue
		}
		read++
		if pages.first == nil && hasText(texts) {
			pages.first = texts
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		var cells []cell
		from := len(pages.lines)
		writeLines(&out, texts, func(line []pdf.Text, start int) {
			if many = many || len(pages.lines) >= maxPDFLines; !many {
				pages.lines = append(pages.lines, lineOf(line, start, out.Len(), i))
				cells = append(cells, cellsOf(line)...)
			}
		})
		markTables(pages.lines[from:], cells, rules)
	}
	if err := ctx.Err(); err != nil {
		return pdfPages{}, err
	}
	if read == 0 && broken > 0 {
		return pdfPages{}, invalid("the PDF's pages couldn't be read")
	}
	pages.text = out.String()
	if errors.Is(b.stopped, errTooMuch) && strings.TrimSpace(pages.text) == "" {
		// Not ErrNoText: the PDF may well have text, past what it was stopped at.
		return pdfPages{}, invalid("the PDF draws too much to read")
	}
	if many {
		pages.lines = nil
	}
	return pages, nil
}

// pageText is a page's pieces of text and the lines drawn on it, or false when the library panics on
// the page.
func pageText(p pdf.Page, b *budget) (texts []pdf.Text, rules []box, ok bool) {
	defer func() {
		if recover() != nil {
			texts, rules, ok = nil, nil, false
		}
	}()
	texts, rules = pdfPageText(p, b)
	return texts, rules, true
}

// The operators a PDF may run when it draws a stream again, opsPerByte for each byte of the file
// plus minOps. A stream's first run is free: its operators are bounded by its own bytes, however
// dense (a plot of 4M lines in 63 KB), and the deadline bounds the time. Drawing again is what makes
// the work unbounded by the file's size: a form that draws itself k times runs k^10 times at
// maxFormDepth, and pages can share one content stream. Real PDFs draw again little: a logo or a
// header on each page.
const (
	opsPerByte = 16
	minOps     = 1 << 20
)

// budget is what a PDF's reading may still spend across its pages: operators run in streams drawn
// again, and bytes of text collected (past the text cap they'd be cut anyway). Once either runs out,
// or ctx ends, the reading stops where it is: budget panics with errStop, which pdfPageText recovers,
// keeping the text so far. pdf.Interpret can't be stopped otherwise: it reads the rest of a stream
// whatever its callback does, so a stream that inflates to gigabytes would run on past the deadline.
// What it handles without calling back (operands, pop, def, begin, end) isn't counted, so a stream
// of only those still runs to its end.
type budget struct {
	ctx     context.Context
	ops     int   // operators left for streams drawn again
	n       int   // operators run, for checking ctx every 1024
	text    int   // bytes of text left
	stopped error // why the reading stopped: errTooMuch, errTextCap or ctx's error; nil while it runs
	drawn   map[int64]bool
}

var (
	errStop    = errors.New("stop reading the PDF")
	errTooMuch = errors.New("the PDF draws too much to read")
	errTextCap = errors.New("the PDF's text reached the cap")
)

// stop ends the reading for err.
func (b *budget) stop(err error) {
	b.stopped = err
	panic(errStop)
}

// op counts one operator, again true when its stream is drawn again.
func (b *budget) op(again bool) {
	if b.stopped != nil {
		panic(errStop)
	}
	if b.n++; b.n%1024 == 0 {
		if err := b.ctx.Err(); err != nil {
			b.stop(err)
		}
	}
	if again {
		if b.ops--; b.ops < 0 {
			b.stop(errTooMuch)
		}
	}
}

// add counts n bytes of text.
func (b *budget) add(n int) {
	if b.text -= n; b.text < 0 {
		b.stop(errTextCap)
	}
}

// again marks a stream drawn, and says whether it was drawn before. A stream is known by where its
// bytes start in the file; one whose start can't be found counts as drawn before.
func (b *budget) again(strm pdf.Value) bool {
	off, ok := streamOffset(strm)
	if !ok || b.drawn[off] {
		return true
	}
	if b.drawn == nil {
		b.drawn = map[int64]bool{}
	}
	b.drawn[off] = true
	return false
}

// streamOffset is where a stream's bytes start in the file, which tells one stream from another.
// The library keeps it unexported (in the stream behind a pdf.Value), so it's read by reflection;
// false when the value isn't a stream, or the library no longer keeps it there (TestStreamOffset).
func streamOffset(v pdf.Value) (int64, bool) {
	if v.Kind() != pdf.Stream {
		return 0, false
	}
	data := reflect.ValueOf(v).FieldByName("data")
	if !data.IsValid() || data.Kind() != reflect.Interface || data.IsNil() {
		return 0, false
	}
	s := data.Elem()
	if s.Kind() != reflect.Struct {
		return 0, false
	}
	off := s.FieldByName("offset")
	if !off.IsValid() || off.Kind() != reflect.Int64 {
		return 0, false
	}
	return off.Int(), true
}

// pdfPageText is a page's pieces of text in the order it draws them: a text-only port of the
// library's Page.Content(), built on its exported API, without three of its bugs.
//   - Content() joins a page's content streams with nothing between them, so a stream ending in
//     "/X0 Do" and the next starting "q" read as "Doq", and a later Q empties the state stack and
//     panics. Here each stream is interpreted on its own (pdf.Interpret takes only a pdf.Value, so
//     the streams can't be joined from out here), with the graphics state carried across.
//   - Content() has no Do, so text inside a Form XObject (often a whole page's body) is never read.
//     Here Do enters a form, with its /Matrix and its own /Resources, nested up to maxFormDepth.
//   - Content() shows a "\n" after every TJ through the font's decoder, which a 2-byte font turns
//     into U+FFFD and which splits a line drawn in several TJs. Here line breaks come only from
//     position (writePage).
//
// Placement and widths are the library's own math, so writeLine sees the same numbers it did. An
// operator with the wrong operands, or a Q with nothing saved, is skipped rather than panicking, and
// a form that panics is skipped with the state it changed undone. What it does is bounded by b: once
// b stops the reading, the page's text so far is returned.
func pdfPageText(p pdf.Page, b *budget) (text []pdf.Text, rules []box) {
	in := &contentReader{g: textState{Th: 1, CTM: identity}, b: b}
	defer func() {
		if r := recover(); r != nil {
			if r != errStop {
				panic(r)
			}
			text, rules = in.text, in.path.rules
		}
	}()
	res := p.Resources()
	in.fonts = map[string]*pdf.Font{}
	contents := p.V.Key("Contents")
	if contents.Kind() == pdf.Array {
		for i := 0; i < contents.Len(); i++ {
			in.run(contents.Index(i), res, 0)
		}
	} else if !contents.IsNull() {
		in.run(contents, res, 0)
	}
	return in.text, in.path.rules
}

// maxSaved is how many graphics states q may save at once: far past real PDFs (Acrobat's limit is
// 28), and a stop for a stream of q's, each of which would otherwise keep a state in memory however
// many the stream inflates to.
const maxSaved = 1024

// maxFormDepth is how deep Form XObjects may nest: far past real PDFs, and a stop for a form that
// draws itself.
const maxFormDepth = 10

// matrix is a PDF transformation matrix, as the library's: [a b 0; c d 0; e f 1].
type matrix [3][3]float64

var identity = matrix{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}

func (x matrix) mul(y matrix) matrix {
	var z matrix
	for i := range 3 {
		for j := range 3 {
			for k := range 3 {
				z[i][j] += x[i][k] * y[k][j]
			}
		}
	}
	return z
}

// translate is the matrix that moves by (tx, ty).
func translate(tx, ty float64) matrix { return matrix{{1, 0, 0}, {0, 1, 0}, {tx, ty, 1}} }

// toMatrix is the matrix six numbers give, or false when there aren't six.
func toMatrix(v []pdf.Value) (matrix, bool) {
	if len(v) != 6 {
		return matrix{}, false
	}
	var m matrix
	for i := range 6 {
		m[i/2][i%2] = v[i].Float64()
	}
	m[2][2] = 1
	return m, true
}

// textState is the part of the graphics state text placement needs.
type textState struct {
	Tc, Th, Tl, Tfs, Trise float64
	Tf                     pdf.Font
	enc                    pdf.TextEncoding
	Tm, Tlm, CTM           matrix
}

// contentReader interprets a page's content streams for their text.
type contentReader struct {
	b       *budget
	g       textState
	saved   []textState          // q's saved states, at most maxSaved
	unsaved int                  // q's past maxSaved, whose Qs restore nothing
	base    int                  // the saved states the current form may not pop
	fonts   map[string]*pdf.Font // the current resources' fonts by name, each parsed once
	text    []pdf.Text
	path    path
}

// font is the current resources' font by name, parsed once, so its decoder is built once too.
func (in *contentReader) font(res pdf.Value, name string) *pdf.Font {
	f, ok := in.fonts[name]
	if !ok {
		f = &pdf.Font{V: res.Key("Font").Key(name)}
		in.fonts[name] = f
	}
	return f
}

// show adds a string's characters, as Content() does.
func (in *contentReader) show(s string) {
	g := &in.g
	enc := g.enc
	if enc == nil {
		enc = rawText{}
	}
	f := g.Tf.BaseFont()
	if i := strings.Index(f, "+"); i >= 0 {
		f = f[i+1:]
	}
	n := 0
	for _, ch := range enc.Decode(s) {
		var w0 float64
		if n < len(s) {
			w0 = g.Tf.Width(int(s[n]))
		}
		n++
		trm := matrix{{g.Tfs * g.Th, 0, 0}, {0, g.Tfs, 0}, {0, g.Trise, 1}}.mul(g.Tm).mul(g.CTM)
		in.text = append(in.text, pdf.Text{
			Font: f, FontSize: trm[0][0], X: trm[2][0], Y: trm[2][1], W: w0 / 1000 * trm[0][0], S: string(ch),
		})
		in.b.add(utf8.RuneLen(ch))
		g.Tm = translate((w0/1000*g.Tfs+g.Tc)*g.Th, 0).mul(g.Tm)
	}
}

// rawText decodes a string as its bytes, for a font with no encoding the library knows.
type rawText struct{}

func (rawText) Decode(raw string) string { return raw }

// nextLine moves to the start of the next line, Tl below.
func (g *textState) nextLine() {
	g.Tlm = translate(0, -g.Tl).mul(g.Tlm)
	g.Tm = g.Tlm
}

// run interprets one content stream, a page's or a form's, with resources res.
func (in *contentReader) run(strm, res pdf.Value, depth int) {
	again := in.b.again(strm)
	pdf.Interpret(strm, func(stk *pdf.Stack, op string) {
		in.b.op(again)
		args := make([]pdf.Value, stk.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		one := len(args) == 1
		g := &in.g
		if in.path.draw(op, args, g.CTM) {
			return
		}
		switch op {
		case "cm":
			if m, ok := toMatrix(args); ok {
				g.CTM = m.mul(g.CTM)
			}
		case "q":
			if len(in.saved) < maxSaved {
				in.saved = append(in.saved, *g)
			} else {
				in.unsaved++
			}
		case "Q":
			if in.unsaved > 0 {
				in.unsaved--
			} else if n := len(in.saved); n > in.base {
				*g = in.saved[n-1]
				in.saved = in.saved[:n-1]
			}
		case "BT":
			g.Tm, g.Tlm = identity, identity
		case "T*":
			g.nextLine()
		case "Tc":
			if one {
				g.Tc = args[0].Float64()
			}
		case "TL":
			if one {
				g.Tl = args[0].Float64()
			}
		case "Ts":
			if one {
				g.Trise = args[0].Float64()
			}
		case "Tz":
			if one {
				g.Th = args[0].Float64() / 100
			}
		case "Td", "TD":
			if len(args) != 2 {
				return
			}
			if op == "TD" {
				g.Tl = -args[1].Float64()
			}
			g.Tlm = translate(args[0].Float64(), args[1].Float64()).mul(g.Tlm)
			g.Tm = g.Tlm
		case "Tm":
			if m, ok := toMatrix(args); ok {
				g.Tm, g.Tlm = m, m
			}
		case "Tf":
			if len(args) != 2 {
				return
			}
			f := in.font(res, args[0].Name())
			g.Tf, g.enc, g.Tfs = *f, f.Encoder(), args[1].Float64()
		case "Tj":
			if one {
				in.show(args[0].RawString())
			}
		case "'":
			if one {
				g.nextLine()
				in.show(args[0].RawString())
			}
		case "\"":
			if len(args) == 3 {
				g.Tc = args[1].Float64()
				g.nextLine()
				in.show(args[2].RawString())
			}
		case "TJ":
			if !one {
				return
			}
			for i, v := 0, args[0]; i < v.Len(); i++ {
				if x := v.Index(i); x.Kind() == pdf.String {
					in.show(x.RawString())
				} else {
					g.Tm = translate(-x.Float64()/1000*g.Tfs*g.Th, 0).mul(g.Tm)
				}
			}
		case "Do":
			if one && depth < maxFormDepth {
				if xo := res.Key("XObject").Key(args[0].Name()); xo.Key("Subtype").Name() == "Form" {
					in.form(xo, res, depth+1)
				}
			}
		}
	})
}

// form interprets a Form XObject: its /Matrix on the current transformation, its own resources
// (or the caller's when it has none), and the graphics state as it was before, after it. A form the
// library panics on is skipped, so the rest of the page is still read; a stop from the budget goes on
// up to pdfPageText.
func (in *contentReader) form(xo, res pdf.Value, depth int) {
	g, saved, unsaved, base, fonts := in.g, len(in.saved), in.unsaved, in.base, in.fonts
	defer func() {
		r := recover() // a malformed form is skipped; what it drew before failing is kept
		in.g, in.saved, in.unsaved, in.base, in.fonts = g, in.saved[:saved], unsaved, base, fonts
		if r == errStop {
			panic(r)
		}
	}()
	in.base, in.unsaved = saved, 0
	m := xo.Key("Matrix")
	nums := make([]pdf.Value, m.Len())
	for i := range nums {
		nums[i] = m.Index(i)
	}
	if mm, ok := toMatrix(nums); ok {
		in.g.CTM = mm.mul(in.g.CTM)
	}
	if own := xo.Key("Resources"); !own.IsNull() {
		res = own
		in.fonts = map[string]*pdf.Font{}
	}
	in.run(xo, res, depth)
}

// ligatures are the Latin ligature characters (U+FB00–FB06) and the letters they stand for. A
// question says "significant", never "signiﬁcant", so they're written as their letters.
var ligatures = strings.NewReplacer(
	"ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi",
	"ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st",
)

// inlineHyphen is a hyphenated word inside a line, of two parts or more.
var inlineHyphen = regexp.MustCompile(`\p{L}+(?:-\p{L}+)+`)

// cleanText writes a PDF's ligatures as letters and joins the words its lines break with a hyphen
// ("vari-" and "ety" become "variety"), so the words match the ones a question uses. A break joins
// when a lowercase letter comes before the hyphen and after the line break. The hyphen stays, and
// only the line break goes, when the word is a compound: its two parts are written with a hyphen
// inside a line elsewhere in the text ("pre-training"), or the word already has a hyphen on either
// side of the break ("state-of-" and "the-art"). Each break is decided on its own, so a word broken
// over three lines joins at both breaks.
func cleanText(s string) string { return joinBroken(s, compoundWords(s)) }

// compoundWords is the hyphenated pairs written inside s's lines, when s has a line to join.
func compoundWords(s string) map[string]bool {
	compounds := map[string]bool{}
	if !strings.Contains(s, "-\n") {
		return compounds
	}
	s = ligatures.Replace(s)
	for _, w := range inlineHyphen.FindAllString(s, -1) {
		parts := strings.Split(strings.ToLower(w), "-")
		for i := 1; i < len(parts); i++ {
			compounds[parts[i-1]+"-"+parts[i]] = true
		}
	}
	return compounds
}

// joinBroken is cleanText for a part of a text with these compounds.
func joinBroken(s string, compounds map[string]bool) string {
	s = ligatures.Replace(s)
	if !strings.Contains(s, "-\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for i := 0; ; {
		j := strings.Index(s[i:], "-\n")
		if j < 0 {
			break
		}
		j += i
		i = j + 2
		head, tail := wordBefore(s, j), wordAfter(s, j+2)
		h, _ := utf8.DecodeLastRuneInString(head)
		t, _ := utf8.DecodeRuneInString(tail)
		if !unicode.IsLower(h) || !unicode.IsLower(t) {
			continue
		}
		b.WriteString(s[last:j])
		pair := strings.ToLower(head[strings.LastIndex(head, "-")+1:] + "-" + strings.SplitN(tail, "-", 2)[0])
		if strings.Contains(head, "-") || strings.Contains(tail, "-") || compounds[pair] {
			b.WriteString("-")
		}
		last = j + 2
	}
	b.WriteString(s[last:])
	return b.String()
}

// wordBefore is the word that ends at end: letters, and hyphens with a letter on each side.
func wordBefore(s string, end int) string {
	start := end
	for start > 0 {
		r, n := utf8.DecodeLastRuneInString(s[:start])
		if unicode.IsLetter(r) || r == '-' && start < end && start-n > 0 && isLetterBefore(s, start-n) {
			start -= n
			continue
		}
		break
	}
	return s[start:end]
}

// isLetterBefore reports whether the rune before i is a letter.
func isLetterBefore(s string, i int) bool {
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return unicode.IsLetter(r)
}

// wordAfter is the word that starts at start: letters, and hyphens with a letter after them (a
// hyphen before a line break ends it).
func wordAfter(s string, start int) string {
	end := start
	for end < len(s) {
		r, n := utf8.DecodeRuneInString(s[end:])
		if unicode.IsLetter(r) {
			end += n
			continue
		}
		if r == '-' && end > start {
			if next, _ := utf8.DecodeRuneInString(s[end+n:]); unicode.IsLetter(next) {
				end += n
				continue
			}
		}
		break
	}
	return s[start:end]
}

// writePage writes one page's pieces of text, a line at a time. A piece that's only a line break
// is dropped: line breaks come from where pieces are.
func writePage(out *strings.Builder, texts []pdf.Text) {
	writeLines(out, texts, func([]pdf.Text, int) {})
}

// writeLines is writePage, calling each with every line's pieces, once written, and where the line
// starts in out.
func writeLines(out *strings.Builder, texts []pdf.Text, each func(line []pdf.Text, start int)) {
	var line []pdf.Text
	write := func() {
		start := out.Len()
		writeLine(out, line)
		each(line, start)
	}
	for _, t := range texts {
		if t.S == "" || strings.TrimSpace(t.S) == "" && strings.ContainsAny(t.S, "\r\n") {
			continue
		}
		if n := len(line); n > 0 {
			prev := line[n-1]
			if size := math.Max(math.Max(prev.FontSize, t.FontSize), 1); math.Abs(t.Y-prev.Y) > size/2 {
				write()
				out.WriteString("\n")
				line = line[:0]
			}
		}
		line = append(line, t)
	}
	write()
}

// columnGap is how much longer than a line's usual step from one piece to the next a step must be
// to be read as a layout gap (a company on the left, its city on the right) when the PDF gives no
// widths: far past any letter's advance and a space.
const columnGap = 3.0

// writeLine writes one line's pieces, with a space wherever a word break falls. What the line is
// made of decides where, each by most of its pieces, so one odd piece (a space glyph that has a
// width, a letter drawn twice at one spot) can't flip the whole line:
//   - Most letters have widths: a gap between one piece's end and the next one's start over 0.15
//     of the font size.
//   - No widths, most steps zero (a word's letters all drawn at its start, a word at a time): any
//     step forward is the next word, as well as the spaces the PDF draws.
//   - No widths, letters spread out (design tools often leave widths 0, so every letter's step
//     reads as a gap): the PDF's own space characters, plus any jump past columnGap times the line's
//     usual step. Without widths a word break can't be told from a wide letter's advance (the "m"
//     in "Community"), so a line with neither spaces nor stacking gets only its column gaps: a few
//     words run together rather than every word split into letters.
func writeLine(out *strings.Builder, line []pdf.Text) {
	var letters, wide, steps, zero int
	var forward []float64
	for i, t := range line {
		if strings.TrimSpace(t.S) == "" {
			continue
		}
		letters++
		if t.W > 0 {
			wide++
		}
		if i > 0 {
			switch d := t.X - line[i-1].X; {
			case math.Abs(d) < 0.01:
				zero++
				steps++
			case d > 0:
				forward = append(forward, d)
				steps++
			}
		}
	}
	widths := wide*2 > letters
	stacked := !widths && zero*2 > steps
	var usual float64 // the median step forward
	if len(forward) > 0 {
		sort.Float64s(forward)
		usual = forward[len(forward)/2]
	}
	for i, t := range line {
		if i > 0 {
			prev := line[i-1]
			joined := strings.HasSuffix(prev.S, " ") || strings.HasPrefix(t.S, " ")
			var space bool
			switch step := t.X - prev.X; {
			case widths:
				space = t.X-(prev.X+prev.W) > math.Max(math.Max(prev.FontSize, t.FontSize), 1)*0.15
			case stacked:
				space = step >= 0.01
			default:
				space = usual > 0 && step > usual*columnGap
			}
			if space && !joined {
				out.WriteString(" ")
			}
		}
		out.WriteString(t.S)
	}
}
