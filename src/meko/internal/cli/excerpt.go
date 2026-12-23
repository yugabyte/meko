package cli

import (
	"strings"
	"unicode"
)

// excerptStop are common words that say nothing about where in a text a question is answered.
var excerptStop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for are was were how what when where which who why does did can could
should would will has have had not this that these those with from into about our your their its you`) {
		excerptStop[w] = true
	}
}

// excerpt is text on one line, cut to 120 characters around where it holds the most of query's words:
// a search result is a file's text, and what was found can be far from its start.
func excerpt(text, query string) string {
	const width = 120
	line := []rune(strings.Join(strings.Fields(text), " "))
	if len(line) <= width {
		return string(line)
	}
	asked := map[string]bool{}
	eachWord([]rune(query), func(_, _ int, w string) {
		if len(w) > 2 && !excerptStop[w] {
			asked[w] = true
		}
	})
	type word struct {
		from, to int
		text     string
	}
	var found []word
	count := map[string]float64{}
	eachWord(line, func(from, to int, w string) {
		if asked[w] {
			found = append(found, word{from, to, w})
			count[w]++
		}
	})
	best, from, to := 0.0, 0, 0
	for i, a := range found {
		seen, score, end := map[string]bool{}, 0.0, a.to
		for _, b := range found[i:] {
			if b.to-a.from > width-2 { // room for the "…" on either side
				break
			}
			if !seen[b.text] {
				seen[b.text], end = true, b.to
				score += 1 / count[b.text] // the fewer places a word is in, the more it says
			}
		}
		if score > best+1e-9 {
			best, from, to = score, a.from, end
		}
	}
	start := max(0, (from+to-width)/2)
	if best == 0 || start == 0 {
		return string(line[:width-1]) + "…"
	}
	for start < from && line[start-1] != ' ' { // at a word
		start++
	}
	if end := start + width - 2; end < len(line) {
		return "…" + string(line[start:end]) + "…"
	}
	return "…" + string(line[max(start, len(line)-width+1):])
}

// eachWord calls f with each run of letters and digits in text, lowercased, and where it is.
func eachWord(text []rune, f func(from, to int, word string)) {
	for i := 0; i < len(text); i++ {
		from := i
		for i < len(text) && (unicode.IsLetter(text[i]) || unicode.IsDigit(text[i])) {
			i++
		}
		if i > from {
			f(from, i, strings.ToLower(string(text[from:i])))
		}
	}
}
