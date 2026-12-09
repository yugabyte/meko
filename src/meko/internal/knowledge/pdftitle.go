package knowledge

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// A PDF's title is the largest text on its first page when that text is at least titleScale times
// the page's usual size: a paper's title, a report's name.
const titleScale = 1.2

// junkTitlePrefixes start the Info titles that tools write for a file rather than a document.
var junkTitlePrefixes = []string{"microsoft word -", "microsoft powerpoint -", "microsoft excel -"}

// junkTitles are Info titles that writers put in by default ("(anonymous)" is ReportLab's).
var junkTitles = map[string]bool{"untitled": true, "anonymous": true, "(anonymous)": true, "title": true,
	"document": true, "unknown": true, "none": true}

// junkTitleSuffixes end Info titles that are a file's name.
var junkTitleSuffixes = []string{".doc", ".docx", ".dvi", ".indd", ".odt", ".pdf", ".ppt", ".pptx", ".ps",
	".rtf", ".tex", ".txt"}

// pdfInfoTitle is the /Title in a PDF's Info dictionary, or "" when it has none or the one it has
// names a file or nothing ("untitled", "(anonymous)", "Microsoft Word - draft.docx").
func pdfInfoTitle(r *pdf.Reader) (title string) {
	defer func() {
		if recover() != nil { // a malformed Info dictionary costs only the title
			title = ""
		}
	}()
	t := strings.Join(strings.Fields(cleanText(r.Trailer().Key("Info").Key("Title").Text())), " ")
	lower := strings.ToLower(t)
	if !hasLetters(t, 2) || runes(t) > maxHeading || junkTitles[lower] || strings.HasPrefix(lower, "untitled ") {
		return ""
	}
	for _, p := range junkTitlePrefixes {
		if strings.HasPrefix(lower, p) {
			return ""
		}
	}
	for _, s := range junkTitleSuffixes {
		if strings.HasSuffix(lower, s) {
			return ""
		}
	}
	return t
}

// hasText says whether a page's pieces hold any text.
func hasText(texts []pdf.Text) bool {
	for _, t := range texts {
		if strings.TrimSpace(t.S) != "" {
			return true
		}
	}
	return false
}

// hasLetters says whether s holds at least n letters.
func hasLetters(s string, n int) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			if n--; n <= 0 {
				return true
			}
		}
	}
	return false
}

// pageTitle is the largest text on a page, when it's at least titleScale times the size most of the
// page's letters are: its first line in that size, and the lines in that size right after it (a
// title over two lines). It's "" when nothing stands out, or what does isn't 2 to maxHeading
// characters with letters.
func pageTitle(texts []pdf.Text) string {
	type line struct {
		size float64
		text string
	}
	var lines []line
	var sizes []float64
	var cur []pdf.Text
	end := func() {
		if len(cur) == 0 {
			return
		}
		size := 0.0
		for _, t := range cur {
			if strings.TrimSpace(t.S) != "" {
				size = math.Max(size, math.Abs(t.FontSize))
			}
		}
		var b strings.Builder
		writeLine(&b, cur)
		lines = append(lines, line{size, strings.TrimSpace(b.String())})
		cur = cur[:0]
	}
	for _, t := range texts { // lines as writePage finds them
		if t.S == "" || strings.TrimSpace(t.S) == "" && strings.ContainsAny(t.S, "\r\n") {
			continue
		}
		if strings.TrimSpace(t.S) != "" {
			sizes = append(sizes, math.Abs(t.FontSize))
		}
		if n := len(cur); n > 0 {
			prev := cur[n-1]
			if size := math.Max(math.Max(math.Abs(prev.FontSize), math.Abs(t.FontSize)), 1); math.Abs(t.Y-prev.Y) > size/2 {
				end()
			}
		}
		cur = append(cur, t)
	}
	end()
	if len(sizes) == 0 {
		return ""
	}
	sort.Float64s(sizes)
	usual, largest := sizes[len(sizes)/2], sizes[len(sizes)-1]
	if usual <= 0 || largest < titleScale*usual {
		return ""
	}
	same := func(s float64) bool { return math.Abs(s-largest) <= largest*0.05 }
	var parts []string
	for _, l := range lines {
		if same(l.size) && l.text != "" {
			parts = append(parts, l.text)
		} else if len(parts) > 0 {
			break
		}
	}
	t := strings.Join(strings.Fields(cleanText(strings.Join(parts, "\n"))), " ")
	if runes(t) < 2 || runes(t) > maxHeading || !hasLetters(t, 2) {
		return ""
	}
	return t
}
