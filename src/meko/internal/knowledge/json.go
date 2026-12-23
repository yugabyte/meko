package knowledge

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
)

// JSON's limits. A file larger than maxJSONBytes, nested deeper than maxJSONDepth, or with more
// values than one per bytesPerValue bytes of it (plus minValues) is chunked as text. A decoded
// value costs about 100 bytes, so without the value budget tiny values ("[{},{},...]") would cost
// about 35 times the file. With it, chunking 16 MiB of JSON measured a peak heap of 170 MiB (10.7
// times) for records right at the budget, and for an array of articles; as text, 100 MiB.
const (
	maxJSONBytes  = 16 << 20
	maxJSONDepth  = 64
	bytesPerValue = 32
	minValues     = 1024
	// smallRecord is the mean length, in characters, under which a file's records are packed into
	// shared chunks instead of a section each, so a file of tiny records ({"id": 1, "tag": "a"})
	// doesn't become a chunk per record.
	smallRecord = 2 * minBody
	// shortValue is the longest string, in characters, that's a fact about a record (its source, its
	// date) rather than its text.
	shortValue = 100
)

// titleKeys are the fields that name a record, in the order they're looked for (case ignored).
var titleKeys = []string{"title", "name", "headline", "subject"}

// jsonValue is a JSON value with its object's fields in file order.
type jsonValue struct {
	kind   byte // 'o' object, 'a' array, 's' string, 'n' number, 'b' boolean, 'z' null
	s      string
	keys   []string
	values []*jsonValue
}

// jsonSections reads JSON objects as a document. Records are the top-level object, the objects of
// a top-level array, or the objects of a top-level object's one array of objects ({"articles":
// [...]}), the wrapper. The title is the wrapper's title field; else, for a file of one record,
// the record's; else "". A record's short fields (source, date) are its section's meta line, its
// long strings its text, their escapes decoded and their line ends made "\n", so a line break is a
// line break. A file of several records gives each a section named by its title field, so every
// chunk says which record it's from; records shorter than smallRecord on average are packed
// instead, one section of all of them, each written out whole, so chunks hold several. A wrapper's
// other fields, its short ones too, are a section before the records. ok is false for text that
// isn't JSON, isn't objects, or passes the limits, one of them on the text its paths add up to.
func jsonSections(text string) (title string, sections []section, ok bool) {
	if len(text) > maxJSONBytes {
		return "", nil, false
	}
	top, err := parseJSON(text)
	if err != nil {
		return "", nil, false
	}
	var wrapper *jsonValue
	records := []*jsonValue{top}
	switch {
	case top.kind == 'a' && objects(top):
		records = top.values
	case top.kind == 'a':
		return "", nil, false
	case top.kind != 'o':
		return "", nil, false
	default:
		if i := recordList(top); i >= 0 {
			wrapper, records = top, top.values[i].values
		}
	}
	single := len(records) == 1
	room := textCap(len(text)) // what the paths written may add up to, in bytes
	var shared []string        // the wrapper's short fields, a fact about every record
	if wrapper != nil {
		var t int
		title, t = titleOf(wrapper)
		// The wrapper's other fields are a section of their own, its short fields too: they're on
		// each record's meta line only while it has room, so they're always in some chunk.
		rest := textWriter{room: &room}
		alone := soleText(wrapper, t)
		for i, k := range wrapper.keys {
			v := wrapper.values[i]
			if i == t || v.kind == 'a' && objects(v) && sameSlice(v.values, records) {
				continue
			}
			if f, ok := fact(k, v); ok && runes(f) <= maxMeta { // a longer one fits no meta line
				shared = append(shared, f)
			}
			rest.value(k, v, alone)
		}
		if s := rest.String(); s != "" {
			sections = append(sections, section{text: s})
		}
	}
	if !single && packed(records) {
		blocks := make([]string, 0, len(records))
		for _, r := range records {
			w := textWriter{room: &room}
			alone := soleText(r, -1)
			for i, k := range r.keys {
				w.value(k, r.values[i], alone)
			}
			if b := w.String(); b != "" {
				blocks = append(blocks, b)
			}
		}
		if room < 0 {
			return "", nil, false
		}
		_, meta, _ := record(&jsonValue{kind: 'o'}, shared, &room)
		return title, append(sections, section{meta: meta, text: strings.Join(blocks, "\n\n")}), true
	}
	for _, r := range records {
		name, meta, body := record(r, shared, &room)
		if single && (title == "" || name == "") { // one record names the document, unless its wrapper does
			title = cmp.Or(title, name)
			sections = append(sections, section{meta: meta, text: body})
			continue
		}
		s := section{meta: meta, text: body}
		if name != "" {
			s.path = []string{shorten(name, maxHeading)}
		}
		sections = append(sections, s)
	}
	return title, sections, room >= 0
}

// packed says whether records are short enough on average to share chunks (smallRecord).
func packed(records []*jsonValue) bool {
	total := 0
	for _, r := range records {
		total += textSize(r)
	}
	return total < smallRecord*len(records)
}

// sameSlice says whether a and b are the same slice.
func sameSlice(a, b []*jsonValue) bool { return len(a) == len(b) && len(a) > 0 && &a[0] == &b[0] }

// parseJSON reads one JSON value, keeping its objects' field order. Text after it is an error.
func parseJSON(text string) (*jsonValue, error) {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	budget := len(text)/bytesPerValue + minValues
	v, err := readJSON(d, 0, &budget)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("text after the JSON value")
	}
	return v, nil
}

var (
	errJSONDepth  = errors.New("JSON nested too deep")
	errJSONValues = errors.New("JSON has too many values for its size")
)

// readJSON reads a value, counting it and every value inside it against budget.
func readJSON(d *json.Decoder, depth int, budget *int) (*jsonValue, error) {
	if depth >= maxJSONDepth { // the top value is depth 0, so maxJSONDepth levels in all
		return nil, errJSONDepth
	}
	if *budget--; *budget < 0 {
		return nil, errJSONValues
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t := t.(type) {
	case json.Delim:
		v := &jsonValue{kind: 'a'}
		if t == '{' {
			v.kind = 'o'
		}
		for d.More() {
			if v.kind == 'o' {
				k, err := d.Token()
				if err != nil {
					return nil, err
				}
				key, _ := k.(string)
				v.keys = append(v.keys, key)
			}
			e, err := readJSON(d, depth+1, budget)
			if err != nil {
				return nil, err
			}
			v.values = append(v.values, e)
		}
		if _, err := d.Token(); err != nil { // the closing delimiter
			return nil, err
		}
		return v, nil
	case string: // extract made the file's line ends "\n"; escaped ones ("\r\n", "\r") are made so here
		return &jsonValue{kind: 's', s: lineEnds(t)}, nil
	case json.Number:
		return &jsonValue{kind: 'n', s: t.String()}, nil
	case bool:
		if t {
			return &jsonValue{kind: 'b', s: "true"}, nil
		}
		return &jsonValue{kind: 'b', s: "false"}, nil
	default:
		return &jsonValue{kind: 'z'}, nil
	}
}

// lineEnds makes "\r\n" and a lone "\r" in s "\n".
func lineEnds(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// objects says whether an array holds objects only, at least one.
func objects(a *jsonValue) bool {
	if len(a.values) == 0 {
		return false
	}
	for _, v := range a.values {
		if v.kind != 'o' {
			return false
		}
	}
	return true
}

// recordList is the index of an object's array of records, or -1: its one array of objects, when
// that array holds most of the object's text ({"source": "x", "articles": [...]}). An article with a
// list of objects beside its text ({"body": "...", "authors": [{"name": "Ada"}]}) is one record.
func recordList(o *jsonValue) int {
	found := -1
	for i, v := range o.values {
		if v.kind == 'a' && objects(v) {
			if found >= 0 {
				return -1
			}
			found = i
		}
	}
	if found < 0 || 2*textSize(o.values[found]) <= textSize(o) {
		return -1
	}
	return found
}

// textSize is how many characters of strings a value holds, its keys' included.
func textSize(v *jsonValue) int {
	n := runes(v.s)
	for _, k := range v.keys {
		n += runes(k)
	}
	for _, e := range v.values {
		n += textSize(e)
	}
	return n
}

// titleOf is an object's title, from the first of titleKeys that holds a short string, and that
// field's index (-1 with none).
func titleOf(o *jsonValue) (string, int) {
	for _, want := range titleKeys {
		for i, k := range o.keys {
			v := o.values[i]
			if !strings.EqualFold(k, want) || v.kind != 's' {
				continue
			}
			if t := strings.Join(strings.Fields(v.s), " "); t != "" && runes(t) <= maxHeading {
				return t, i
			}
		}
	}
	return "", -1
}

// fact is a short scalar field as "key: value", and whether it is one: a number, a boolean, or a
// string of at most shortValue characters on one line.
func fact(key string, v *jsonValue) (string, bool) {
	switch {
	case v.kind == 'n' || v.kind == 'b':
	case v.kind == 's' && v.s != "" && runes(v.s) <= shortValue && !strings.Contains(v.s, "\n"):
	default:
		return "", false
	}
	return key + ": " + strings.TrimSpace(v.s), true
}

// record is a record's title, meta line and text. The meta line holds its short fields, then the
// shared ones, while they fit in maxMeta; the rest of its fields, in file order, are its text: its one
// long string as itself, several each under its name, anything nested as "path: value" lines. A record of
// short fields only has them as its text too, so it still makes a chunk.
func record(r *jsonValue, shared []string, room *int) (title, meta, body string) {
	title, t := titleOf(r)
	var metaParts, lines []string
	used := 0
	addMeta := func(f string) bool {
		n := runes(f)
		if used > 0 {
			n += 2 // "; "
		}
		if used+n > maxMeta {
			return false
		}
		used += n
		metaParts = append(metaParts, f)
		return true
	}
	w, alone := textWriter{room: room}, soleText(r, t)
	for i, k := range r.keys {
		if i == t {
			continue
		}
		v := r.values[i]
		if f, ok := fact(k, v); ok {
			lines = append(lines, f)
			if addMeta(f) {
				continue
			}
		}
		w.value(k, v, alone)
	}
	body = w.String()
	if strings.TrimSpace(body) == "" { // short fields only: they're its text, not its meta line
		if title != "" {
			lines = append([]string{r.keys[t] + ": " + title}, lines...)
		}
		body, metaParts, used = strings.Join(lines, "\n"), nil, 0
	}
	for _, f := range shared {
		addMeta(f)
	}
	return title, strings.Join(metaParts, "; "), body
}

// textWriter writes a record's text: blocks a blank line apart, "path: value" lines one per line.
type textWriter struct {
	b      strings.Builder
	inLine bool // the last thing written was a "path: value" line
	// room is how many bytes of paths may still be written, for all of a file's writers. A path is
	// written for each value under it, so one very long key could otherwise fill the memory. Below
	// 0, nothing more is written.
	room *int
}

func (w *textWriter) String() string { return w.b.String() }

func (w *textWriter) block(s string) {
	if w.b.Len() > 0 {
		w.b.WriteString("\n\n")
	}
	w.b.WriteString(s)
	w.inLine = false
}

func (w *textWriter) line(s string) {
	switch {
	case w.b.Len() == 0:
	case w.inLine:
		w.b.WriteString("\n")
	default:
		w.b.WriteString("\n\n")
	}
	w.b.WriteString(s)
	w.inLine = true
}

// soleText says whether an object has at most one long string among its fields, not counting the title's
// (its index, or -1). That one is the object's text and needs no name; two would run together.
func soleText(o *jsonValue, title int) bool {
	n := 0
	for i, v := range o.values {
		if _, short := fact("", v); i != title && v.kind == 's' && !short && strings.TrimSpace(v.s) != "" {
			n++
		}
	}
	return n <= 1
}

// value writes a field. A long string gets its path on the line before it, unless it's its record's
// only one (alone). Objects and arrays are walked, their scalars written as "path: value", with an
// element's place in its array in the path.
func (w *textWriter) value(path string, v *jsonValue, alone bool) {
	if *w.room -= len(path); *w.room < 0 {
		return
	}
	switch v.kind {
	case 'z':
	case 's':
		if f, ok := fact(path, v); ok {
			w.line(f)
			return
		}
		if s := strings.TrimSpace(v.s); s != "" {
			if alone {
				w.block(s)
			} else {
				w.block(path + ":\n" + s)
			}
		}
	case 'n', 'b':
		w.line(path + ": " + v.s)
	case 'o':
		for i, k := range v.keys {
			if *w.room < 0 { // before joining a long path once more
				return
			}
			w.value(path+"."+k, v.values[i], false)
		}
	case 'a':
		short := make([]string, 0, len(v.values))
		for _, e := range v.values {
			if e.kind != 'n' && e.kind != 'b' && (e.kind != 's' || runes(e.s) > shortValue || strings.Contains(e.s, "\n")) {
				break
			}
			short = append(short, strings.TrimSpace(e.s))
		}
		if len(v.values) > 0 && len(short) == len(v.values) { // a list of short values, on one line
			w.line(path + ": " + strings.Join(short, ", "))
			return
		}
		for i, e := range v.values {
			if *w.room < 0 {
				return
			}
			at := path
			if len(v.values) > 1 { // says which one a value is of
				at += "[" + strconv.Itoa(i) + "]"
			}
			w.value(at, e, false)
		}
	}
}
