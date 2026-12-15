package knowledge

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/ledongthuc/pdf"
)

// Where a page's tables are, so their labels, often bold, aren't taken for headings. A table is found
// by the lines drawn around its cells (grids), or by its rows: short pieces of text side by side, row
// under row (columns).

const (
	// maxRules is how many drawn lines of a page are kept: past it the page is a drawing, not a form.
	maxRules = 1000
	// minRule is how long, in points, a drawn line must be to border a cell.
	minRule = 8
	// ruleGap is how far apart, in points, two drawn lines may be and still meet.
	ruleGap = 3
	// cellGap is how wide the gap between two cells is, at least, in font sizes.
	cellGap = 1.3
	// shortCell is the most characters in a table's cell; a column of prose's lines are longer.
	shortCell = 28
)

// box is a rectangle on a page, in points.
type box struct{ x0, y0, x1, y1 float64 }

func (a box) union(b box) box {
	return box{math.Min(a.x0, b.x0), math.Min(a.y0, b.y0), math.Max(a.x1, b.x1), math.Max(a.y1, b.y1)}
}

// touches says whether a and b are within dx and dy of each other.
func (a box) touches(b box, dx, dy float64) bool {
	return a.x0 <= b.x1+dx && b.x0 <= a.x1+dx && a.y0 <= b.y1+dy && b.y0 <= a.y1+dy
}

// path is the lines a content stream has drawn but not painted yet, and the page's painted ones: those
// along the page's axes, as boxes with no width or no height.
type path struct {
	at, start [2]float64
	open      []box
	rules     []box
}

// line draws from the path's point to p.
func (d *path) line(p [2]float64) {
	d.add(d.at, p)
	d.at = p
}

func (d *path) add(a, b [2]float64) {
	if len(d.open) < maxRules {
		d.open = append(d.open, box{math.Min(a[0], b[0]), math.Min(a[1], b[1]), math.Max(a[0], b[0]), math.Max(a[1], b[1])})
	}
}

// paint keeps the path's lines that are long enough and run along an axis, and starts a new path.
func (d *path) paint() {
	for _, l := range d.open {
		w, h := l.x1-l.x0, l.y1-l.y0
		if (w < 1 && h >= minRule || h < 1 && w >= minRule) && len(d.rules) < maxRules {
			d.rules = append(d.rules, l)
		}
	}
	d.open = d.open[:0]
}

// draw runs a path operator, or returns false when op isn't one.
func (d *path) draw(op string, args []pdf.Value, ctm matrix) bool {
	at := func(i int) [2]float64 {
		x, y := args[i].Float64(), args[i+1].Float64()
		return [2]float64{x*ctm[0][0] + y*ctm[1][0] + ctm[2][0], x*ctm[0][1] + y*ctm[1][1] + ctm[2][1]}
	}
	switch op {
	case "m":
		if len(args) == 2 {
			d.at = at(0)
			d.start = d.at
		}
	case "l":
		if len(args) == 2 {
			d.line(at(0))
		}
	case "c", "v", "y": // a curve borders no cell
		if n := len(args); n == 4 || n == 6 {
			d.at = at(n - 2)
		}
	case "h":
		d.line(d.start)
	case "re":
		if len(args) == 4 {
			x, y, w, h := args[0].Float64(), args[1].Float64(), args[2].Float64(), args[3].Float64()
			corner := func(x, y float64) [2]float64 {
				return [2]float64{x*ctm[0][0] + y*ctm[1][0] + ctm[2][0], x*ctm[0][1] + y*ctm[1][1] + ctm[2][1]}
			}
			d.at = corner(x, y)
			d.start = d.at
			d.line(corner(x+w, y))
			d.line(corner(x+w, y+h))
			d.line(corner(x, y+h))
			d.line(d.start)
		}
	case "S", "s", "f", "F", "f*", "B", "B*", "b", "b*":
		d.paint()
	case "n":
		d.open = d.open[:0]
	default:
		return false
	}
	return true
}

// grids is where a page's drawn lines make cells: groups of lines that touch, with more than the four
// sides of one box (a heading in a frame is no table), or two lines or more across the page that are
// each drawn a column at a time, with the same columns.
func grids(rules []box) []box {
	if len(rules) >= maxRules {
		return nil
	}
	var out, across []box
	var joints []float64 // where each of across has its first column's end
	seen := make([]bool, len(rules))
	for i := range rules {
		if seen[i] {
			continue
		}
		seen[i] = true
		all, joint := rules[i], math.Inf(1)
		var xs, ys []float64
		for queue := []int{i}; len(queue) > 0; queue = queue[1:] {
			r := rules[queue[0]]
			all, joint = all.union(r), math.Min(joint, r.x1)
			if r.x1-r.x0 < r.y1-r.y0 {
				xs = append(xs, r.x0)
			} else {
				ys = append(ys, r.y0)
			}
			for j := range rules {
				if !seen[j] && r.touches(rules[j], ruleGap, ruleGap) {
					seen[j] = true
					queue = append(queue, j)
				}
			}
		}
		switch c, r := distinct(xs), distinct(ys); {
		case c >= 2 && r >= 2 && c+r >= 5:
			out = append(out, all)
		case c == 0 && r == 1:
			if joint < all.x1-ruleGap {
				across, joints = append(across, all), append(joints, joint)
			}
		}
	}
	used := make([]bool, len(across))
	for i, all := range across {
		n := 0
		for j := i; j < len(across); j++ {
			same := math.Abs(across[i].x0-across[j].x0) + math.Abs(across[i].x1-across[j].x1) + math.Abs(joints[i]-joints[j])
			if !used[j] && same <= ruleGap {
				used[j] = true
				all = all.union(across[j])
				n++
			}
		}
		if n >= 2 {
			out = append(out, all)
		}
	}
	return out
}

// distinct is how many of these places are more than a line's doubled edge apart.
func distinct(at []float64) int {
	slices.Sort(at)
	n, last := 0, math.Inf(-1)
	for _, v := range at {
		if v-last > 2*ruleGap {
			n, last = n+1, v
		}
	}
	return n
}

// cell is a run of text on a line with no wide gap in it.
type cell struct {
	box
	size   float64
	chars  int
	number bool // it has a digit
	math   bool // part of it is in a font for formulas
}

// mathFonts are the fonts of formulas, TeX's and Word's, whose parts stand apart like cells.
var mathFonts = regexp.MustCompile(`^(?:CMMI|CMSY|CMEX|CMBSY|MSAM|MSBM|MTMI|MTSY|MTEX|RMTMI|EUFM|EUSM)|Math|^Symbol`)

// cellsOf cuts a line's pieces at its wide gaps. A font that gives no widths draws its letters at one
// place, so there a run's width is taken as half its size a letter.
func cellsOf(line []pdf.Text) []cell {
	var out []cell
	font, formula := "", false
	run, runX := 0, math.NaN() // letters with no width drawn at runX
	for _, p := range line {
		if strings.TrimSpace(p.S) == "" {
			continue
		}
		if p.Font != font {
			font, formula = p.Font, mathFonts.MatchString(p.Font)
		}
		size := math.Max(math.Abs(p.FontSize), 1)
		end := p.X + p.W
		if p.W <= 0 {
			if math.Abs(p.X-runX) > 0.01 {
				run, runX = 0, p.X
			}
			run++
			end = p.X + 0.5*size*float64(run)
		}
		n := len(out)
		if n == 0 || p.X-out[n-1].x1 > cellGap*size || p.X < out[n-1].x0-size {
			out = append(out, cell{box: box{p.X, p.Y, end, p.Y + 0.7*size}, size: size})
			n++
		}
		c := &out[n-1]
		c.x1, c.size = math.Max(c.x1, end), math.Max(c.size, size)
		c.chars++
		c.math = c.math || formula
		c.number = c.number || strings.ContainsAny(p.S, "0123456789")
	}
	return out
}

// tableRows is where a page's cells stand side by side in rows whose columns line up: three rows or
// more, or two of three cells. Two columns of prose stand side by side too, so a row holds at most one
// long cell, and one beside it only with a number or a third cell.
func tableRows(cells []cell) []box {
	cells = slices.DeleteFunc(slices.Clone(cells), func(c cell) bool { return c.math })
	slices.SortStableFunc(cells, func(a, b cell) int { return cmp.Compare(b.y0, a.y0) })
	type region struct {
		box
		last       []cell // its last row
		rows, most int
	}
	var regions []region
	for i := 0; i < len(cells); {
		j := i + 1
		for j < len(cells) && cells[i].y0-cells[j].y0 <= 0.3*cells[i].size {
			j++
		}
		row := slices.Clone(cells[i:j])
		i = j
		slices.SortStableFunc(row, func(a, b cell) int { return cmp.Compare(a.x0, b.x0) })
		for len(row) > 0 {
			n, long, numbers, letters := 0, 0, 0, 0
			for ; n < len(row); n++ {
				c := row[n]
				if c.chars > shortCell {
					long++
				}
				if long > 1 {
					break
				}
				if c.chars <= shortCell && c.number {
					numbers++
				}
				if c.chars == 1 && !c.number {
					letters++
				}
			}
			run := row[:n]
			row = row[n:]
			if n < 2 || long > 0 && numbers == 0 && n < 3 || 2*letters > n { // or a title with its letters spread out
				continue
			}
			all, size := run[0].box, run[0].size
			for _, c := range run[1:] {
				all, size = all.union(c.box), math.Max(size, c.size)
			}
			found := false
			for r := len(regions) - 1; r >= max(0, len(regions)-8); r-- {
				g := &regions[r]
				if gap := g.y0 - all.y1; gap <= tableSkip*size && linedUp(g.last, run, false) ||
					gap <= numberSkip*size && linedUp(g.last, run, true) {
					g.box, g.last, g.rows, g.most = g.union(all), run, g.rows+1, max(g.most, n)
					found = true
					break
				}
			}
			if !found {
				regions = append(regions, region{box: all, last: run, rows: 1, most: n})
			}
		}
	}
	var out []box
	for _, g := range regions {
		if g.rows >= 3 || g.rows == 2 && g.most >= 3 {
			out = append(out, g.box)
		}
	}
	return out
}

// tableSkip is how far apart, in font sizes, a table's rows may be: its labels and wrapped cells stand
// between them. Rows whose numbers line up may be numberSkip apart: a balance sheet's longer labels.
const (
	tableSkip  = 4.0
	numberSkip = 10.0
)

// linedUp says whether two rows share two columns or more: cells that start, end or are centered at
// about the same place. With numbers set, only numbers that end there count.
func linedUp(a, b []cell, numbers bool) bool {
	n := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		near := 0.8 * math.Max(a[i].size, b[j].size)
		p, q := a[i], b[j]
		ends := math.Abs(p.x1-q.x1) <= near
		if numbers {
			ends = ends && p.number && q.number && p.chars <= shortCell && q.chars <= shortCell
		} else {
			ends = ends || math.Abs(p.x0-q.x0) <= near || math.Abs(p.x0+p.x1-q.x0-q.x1) <= near
		}
		switch {
		case ends:
			if n++; n == 2 {
				return true
			}
			i, j = i+1, j+1
		case p.x1 < q.x1:
			i++
		default:
			j++
		}
	}
	return false
}

// tallCell is how tall a table's cell is at most, in font sizes: a taller one is a frame around a
// page's text or a column of it.
const tallCell = 30

// cellHeight is the height of the cell of grid g that the point is in: from the drawn line next below it
// to the one next above.
func cellHeight(g box, rules []box, x, y float64) float64 {
	low, high := g.y0, g.y1
	for _, r := range rules {
		if r.x1-r.x0 < r.y1-r.y0 || x < r.x0-ruleGap || x > r.x1+ruleGap {
			continue
		}
		if r.y0 <= y {
			low = math.Max(low, r.y0)
		} else {
			high = math.Min(high, r.y0)
		}
	}
	return high - low
}

// labelScale is how much larger than a table's usual text a label in it may be.
const labelScale = 1.15

// markTables sets which of a page's lines are in one of its tables, or label one: right over its first
// row. A line in clearly larger letters than the table's is a heading beside it.
func markTables(lines []textLine, cells []cell, rules []box) {
	mark := func(in func(l textLine, y float64) bool, set func(l *textLine)) {
		var inside []int
		letters := map[float64]int{}
		for i, l := range lines {
			if l.letters > 0 && in(l, l.y+0.3*l.size) {
				inside = append(inside, i)
			}
			if l.size > 0 && in(l, l.y+0.3*l.size) {
				letters[l.size] += max(l.end-l.start, 1)
			}
		}
		usual, most := 0.0, 0
		for s, n := range letters {
			if n > most || n == most && s > usual {
				usual, most = s, n
			}
		}
		for _, i := range inside {
			if lines[i].size <= usual*labelScale {
				set(&lines[i])
			}
		}
	}
	for _, g := range grids(rules) {
		mark(func(l textLine, y float64) bool {
			x := (l.x0 + l.x1) / 2
			return x >= g.x0 && x <= g.x1 && y >= g.y0 && y <= g.y1 && cellHeight(g, rules, x, y) <= tallCell*l.size
		}, func(l *textLine) { l.table = true })
	}
	for _, g := range tableRows(cells) {
		mark(func(l textLine, y float64) bool {
			return l.x0 <= g.x1 && l.x1 >= g.x0 && y >= g.y0-0.5*l.size && y <= g.y1+1.2*l.size
		}, func(l *textLine) { l.row = true })
	}
}
