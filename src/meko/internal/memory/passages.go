package memory

import (
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/yugabyte/meko/src/meko/internal/store"
)

// How much of a file a result shows, in characters.
const (
	passageChars = 8000 // the most of one file
	passageHead  = 350  // how much of a longer file's start is kept above the passages from it
	passageLeast = 1000 // with no more than this left of the search's room, no more files are added
	denseWidth   = 1000 // the passage chosen by its words, when no chunk of the file was ranked
	denseStep    = 200
	gap          = "\n...\n"
	gapChars     = 5

	minOverlap = 8   // the shortest repeated text two chunks are joined on
	maxOverlap = 350 // the longest looked for, in bytes: knowledge.ChunkOverlap characters
)

// span is part of a text, in characters.
type span struct{ from, to int }

// rebuilt is a file's text put back together from its chunks, and where each chunk is in it.
type rebuilt struct {
	text []rune
	at   []span // as pieces
}

// rebuild puts a file's chunks, in order, back together: text two neighbors repeat is kept once,
// and the lines naming the document and its section where they change. Where chunks were left out, a
// gap says so.
func rebuild(filename string, pieces []store.KBPiece) rebuilt {
	var b strings.Builder
	n := 0 // characters written
	write := func(s string) {
		b.WriteString(s)
		n += utf8.RuneCountInString(s)
	}
	out := rebuilt{at: make([]span, len(pieces))}
	var lastPrefix, last string
	for i, p := range pieces {
		prefix, body := cutPrefix(p)
		repeats := max(p.Overlap, 0)
		switch {
		case p.Gap:
			write(gap)
			repeats = 0
			if head := newLines(prefix, lastPrefix); head != "" {
				write(head + "\n\n")
			}
		case i == 0 || prefix != lastPrefix:
			if i > 0 {
				write("\n\n")
			}
			if head := newLines(prefix, lastPrefix); head != "" {
				write(head + "\n\n")
			}
		default:
			if p.Overlap < 0 {
				if repeats = overlap(last, body); isTable(filename) && !repeatsRows(last, repeats) {
					repeats = 0
				}
			}
			if repeats == 0 {
				write("\n")
			}
		}
		from := n - utf8.RuneCountInString(body[:repeats])
		write(body[repeats:])
		out.at[i] = span{max(from, 0), n}
		lastPrefix, last = prefix, body
	}
	out.text = []rune(b.String())
	return out
}

// cutPrefix splits a chunk into the lines naming its document that knowledge puts before its text,
// and the text. One indexed before their length was kept has them told by their looks.
func cutPrefix(p store.KBPiece) (prefix, body string) {
	if p.Prefix >= 0 {
		return strings.TrimSpace(p.Text[:p.Prefix]), p.Text[p.Prefix:]
	}
	head, rest, ok := strings.Cut(p.Text, "\n\n")
	if !ok {
		return "", p.Text
	}
	for i, line := range strings.Split(head, "\n") {
		if !strings.HasPrefix(line, "Section: ") && (i > 0 || !strings.HasPrefix(line, "Document: ")) {
			return "", p.Text
		}
	}
	return head, rest
}

// newLines is prefix without the lines the last one had.
func newLines(prefix, last string) string {
	had := map[string]bool{}
	for _, l := range strings.Split(last, "\n") {
		had[l] = true
	}
	var out []string
	for _, l := range strings.Split(prefix, "\n") {
		if !had[l] {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// overlap is the length in bytes of the longest end of a that b starts with, 0 when it's shorter
// than minOverlap.
func overlap(a, b string) int {
	for n := min(len(a), len(b), maxOverlap); n >= minOverlap; n-- {
		if a[len(a)-n:] == b[:n] && (n == len(b) || utf8.RuneStart(b[n])) {
			return n
		}
	}
	return 0
}

// isTable says whether a file is a table, whose rows stand alone.
func isTable(filename string) bool { return strings.EqualFold(filepath.Ext(filename), ".csv") }

// repeatsRows says whether the last n bytes of a table's chunk are ones the next repeats: whole rows, or
// much of a row too long for a chunk. Any less, such as a date that ends one row and starts the next, is
// chance.
func repeatsRows(chunk string, n int) bool {
	const much = 40
	return n >= much || n == len(chunk) || n > 0 && chunk[len(chunk)-n-1] == '\n'
}

// aroundAll is text whole when it fits in size characters; otherwise its start and the passages
// around hits (best first; as many as fit), each widened as far as fits.
func aroundAll(text []rune, hits []span, size int) string {
	return around(text, hits, size, passageHead, nil)
}

// around is aroundAll with a start of head characters. trim, if set, narrows a passage to whole rows,
// given the part of it that must stay. The best hit is always in it, cut when it's too long.
func around(text []rune, hits []span, size, head int, trim func(passage, keep span) span) string {
	if len(text) <= size {
		return string(text)
	}
	room := size - head - 2*gapChars
	if room <= 0 || len(hits) == 0 {
		return string(text[:size])
	}
	var chosen []span
	used := 0
	for _, h := range hits {
		n := h.to - h.from
		if n <= 0 {
			continue
		}
		if fits := used+n+2*gapChars*(len(chosen)+1) <= room; fits {
			chosen = append(chosen, h)
			used += n
		} else if len(chosen) == 0 {
			chosen = []span{{h.from, min(h.from+room, h.to)}}
			break
		}
	}
	if len(chosen) == 0 {
		chosen = []span{{hits[0].from, min(hits[0].from+room, len(text))}}
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].from < chosen[j].from })
	widened := func(by int) []span {
		out := []span{{0, head}}
		for _, c := range chosen {
			from, to := max(0, c.from-by), min(len(text), c.to+by)
			if last := &out[len(out)-1]; from <= last.to+2*gapChars {
				last.to = max(last.to, to)
			} else {
				out = append(out, span{from, to})
			}
		}
		return out
	}
	length := func(ss []span) int {
		n := gapChars * (len(ss) - 1)
		for _, s := range ss {
			n += s.to - s.from
		}
		return n
	}
	// The first widening too large, less one.
	by := sort.Search(size, func(n int) bool { return length(widened(n+1)) > size })
	parts := widened(by)
	texts := make([]string, len(parts))
	for i, p := range parts {
		if trim != nil {
			keep := span{p.to, p.from}
			if i == 0 {
				keep = span{0, head}
			}
			for _, c := range chosen {
				if c.from < p.to && c.to > p.from {
					keep = span{min(keep.from, max(c.from, p.from)), max(keep.to, min(c.to, p.to))}
				}
			}
			p = trim(p, keep)
		}
		texts[i] = string(text[p.from:p.to])
	}
	return cutChars(strings.Join(texts, gap), size)
}

// How a table is cut, in characters.
const (
	tableHead = 2000         // the longest first row kept whole: its column names
	rowMost   = 1000         // how far a passage's edge moves to reach a whole row
	cellMost  = passageChars // the longest quoted cell whose line breaks aren't taken for a row's end
)

// aroundRows is aroundAll for a CSV: passages start and end on whole rows, since half a value reads as
// another one, and the first row is kept whole, since it holds the column names. A row that reaches over
// rowMost past a passage's edge is cut at a line break in one of its cells, or as prose is.
func aroundRows(text []rune, hits []span, size int) string {
	if len(text) <= size {
		return string(text)
	}
	rows, lines := rowEdges(text)
	// next is the first edge from i on, and last the last one up to i, or -1 when it's past to: a row's,
	// or with none near a line's.
	nextOf := func(rows []int, i, to int) int {
		if n := sort.SearchInts(rows, i); n < len(rows) && rows[n] <= to {
			return rows[n]
		}
		return -1
	}
	lastOf := func(rows []int, i, to int) int {
		if n := sort.SearchInts(rows, i+1) - 1; n >= 0 && rows[n] >= to {
			return rows[n]
		}
		return -1
	}
	next := func(i, to int) int {
		if at := nextOf(rows, i, to); at >= 0 {
			return at
		}
		return nextOf(lines, i, to)
	}
	last := func(i, to int) int {
		if at := lastOf(rows, i, to); at >= 0 {
			return at
		}
		return lastOf(lines, i, to)
	}
	head := passageHead
	if at := nextOf(rows, 1, min(tableHead, size/2)); at >= passageHead {
		head = at
	} else if at = last(passageHead, 1); at > 0 {
		head = at
	}
	room := size - head - 2*gapChars
	whole := make([]span, len(hits))
	for i, h := range hits {
		w := h
		if at := last(h.from, h.from-rowMost); at >= 0 {
			w.from = at
		}
		if at := next(h.to, h.to+rowMost); at >= 0 {
			w.to = at
		}
		if w.to-w.from > room { // the rest of its rows would take what the search found's place
			w = h
		}
		whole[i] = w
	}
	return around(text, whole, size, head, func(p, keep span) span {
		if at := next(p.from, keep.from); at >= 0 {
			p.from = at
		}
		if at := last(p.to, keep.to); at >= 0 {
			p.to = at
		}
		return p
	})
}

// rowEdges is where a CSV's rows start, and its end. A line break in a quoted cell starts no row, only a
// line.
func rowEdges(text []rune) (rows, lines []int) {
	rows, lines = []int{0}, []int{0}
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '\n':
			rows, lines = append(rows, i+1), append(lines, i+1)
		case text[i] == '"' && (i == 0 || strings.ContainsRune(",;\t\n", text[i-1])):
			end := cellEnd(text, i)
			for ; i < end; i++ {
				if text[i] == '\n' {
					lines = append(lines, i+1)
				}
			}
		}
	}
	if rows[len(rows)-1] != len(text) {
		rows = append(rows, len(text))
	}
	return rows, lines
}

// cellEnd is where the quoted cell that starts at i ends, or i when it doesn't within cellMost or
// text was left out of it: then the quote is only a character.
func cellEnd(text []rune, i int) int {
	for j := i + 1; j < min(len(text), i+cellMost); j++ {
		if text[j] == '\n' && strings.HasPrefix(string(text[j:min(len(text), j+gapChars)]), gap) {
			return i
		}
		if text[j] != '"' {
			continue
		}
		if j+1 == len(text) || text[j+1] != '"' {
			return j
		}
		j++ // two quotes in a cell stand for one
	}
	return i
}

// aroundOne is text whole when it fits in size characters; otherwise its start and one passage
// centered on hits: on the first, and as many others as fit with it.
func aroundOne(text []rune, hits []span, size int) string {
	if len(text) <= size {
		return string(text)
	}
	if len(hits) == 0 {
		return string(text[:size])
	}
	all := hits[0]
	for _, h := range hits[1:] {
		if w := (span{min(all.from, h.from), max(all.to, h.to)}); w.to-w.from <= size-passageHead-20 {
			all = w
		}
	}
	room := size
	if all.from > passageHead {
		room -= passageHead + gapChars + 1
	}
	from := max(0, (all.from+all.to)/2-room/2)
	to := min(len(text), from+room)
	from = max(0, to-room)
	for i := from; from > 0 && i < min(from+120, all.from); i++ { // start on a whole line when one's near
		if text[i] == '\n' {
			from = i + 1
			break
		}
	}
	if from <= passageHead {
		return string(text[:size])
	}
	return cutChars(strings.TrimRight(string(text[:passageHead]), " \n\t")+gap+string(text[from:to]), size)
}

// densest is the denseWidth characters of text holding the most weight of terms, each counted at most
// three times.
func densest(text []rune, terms map[string]float64) span {
	folded := make(map[string]float64, len(terms))
	for t, w := range terms {
		folded[withoutAccents(t)] = w
	}
	terms = folded
	type word struct {
		at   int
		term string
	}
	var words []word
	for i := 0; i < len(text); {
		if !unicode.IsLetter(text[i]) && !unicode.IsDigit(text[i]) {
			i++
			continue
		}
		from := i
		for i < len(text) && (unicode.IsLetter(text[i]) || unicode.IsDigit(text[i]) || unicode.Is(unicode.Mn, text[i])) {
			i++
		}
		if w := withoutAccents(strings.ToLower(string(text[from:i]))); terms[w] > 0 {
			words = append(words, word{from, w})
		}
	}
	best, most := 0, 0.0
	lo, hi := 0, 0
	count := map[string]int{}
	for from := 0; from == 0 || from+denseWidth < len(text)+denseStep; from += denseStep {
		for ; hi < len(words) && words[hi].at < from+denseWidth; hi++ {
			count[words[hi].term]++
		}
		for ; lo < hi && words[lo].at < from; lo++ {
			count[words[lo].term]--
		}
		score := 0.0
		for t, w := range terms {
			score += w * float64(min(count[t], 3))
		}
		if score > most+1e-9 { // the sum's order varies with the map's
			best, most = from, score
		}
	}
	return span{best, min(len(text), best+denseWidth)}
}

// withoutAccents is a word as the word index reads it: "müller" is "muller" there.
func withoutAccents(w string) string {
	for i := range len(w) {
		if w[i] >= utf8.RuneSelf {
			return strings.Map(func(r rune) rune {
				if unicode.Is(unicode.Mn, r) {
					return -1
				}
				return r
			}, norm.NFD.String(w))
		}
	}
	return w
}

// cutChars is s's first n characters.
func cutChars(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
