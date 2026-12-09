package knowledge

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// JSON's limits: a file larger than maxJSONBytes, or nested deeper than maxJSONDepth, is chunked as
// text, as before, since its decoded tree would cost several times its size.
const (
	maxJSONBytes = 16 << 20
	maxJSONDepth = 64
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

// jsonSections reads JSON objects as a document: the title and a section per record, so every chunk
// says which record it's from. Records are the top-level object, the objects of a top-level array,
// or the objects of a top-level object's one array of objects ({"articles": [...]}). A record's
// title field names it; its short fields (source, date) are its section's meta line, and its long
// strings are its text, their escapes decoded so a "\n" is a line break. ok is false for text that
// isn't JSON, isn't objects, or passes the size or depth limit.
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
	single := wrapper == nil && top.kind == 'o'
	var shared []string // the wrapper's short fields, a fact about every record
	if wrapper != nil {
		var t int
		title, t = titleOf(wrapper)
		var rest textWriter // the wrapper's other fields, a section of their own
		for i, k := range wrapper.keys {
			v := wrapper.values[i]
			switch f, ok := fact(k, v); {
			case i == t || v.kind == 'a' && objects(v) && sameSlice(v.values, records):
			case ok:
				shared = append(shared, f)
			default:
				rest.value(k, v, true)
			}
		}
		if s := rest.String(); s != "" {
			sections = append(sections, section{text: s})
		}
	}
	for _, r := range records {
		name, meta, body := record(r, shared)
		if single {
			title = name
			sections = append(sections, section{meta: meta, text: body})
			continue
		}
		s := section{meta: meta, text: body}
		if name != "" {
			s.path = []string{shorten(name, maxHeading)}
		}
		sections = append(sections, s)
	}
	return title, sections, true
}

// sameSlice says whether a and b are the same slice.
func sameSlice(a, b []*jsonValue) bool { return len(a) == len(b) && len(a) > 0 && &a[0] == &b[0] }

// parseJSON reads one JSON value, keeping its objects' field order. Text after it is an error.
func parseJSON(text string) (*jsonValue, error) {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	v, err := readJSON(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("text after the JSON value")
	}
	return v, nil
}

var errJSONDepth = errors.New("JSON nested too deep")

func readJSON(d *json.Decoder, depth int) (*jsonValue, error) {
	if depth > maxJSONDepth {
		return nil, errJSONDepth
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
			e, err := readJSON(d, depth+1)
			if err != nil {
				return nil, err
			}
			v.values = append(v.values, e)
		}
		if _, err := d.Token(); err != nil { // the closing delimiter
			return nil, err
		}
		return v, nil
	case string:
		return &jsonValue{kind: 's', s: t}, nil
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
// shared ones, while they fit in maxMeta; the rest of its fields, in file order, are its text: a long
// string as itself, anything nested as "path: value" lines. A record of short fields only has them
// as its text too, so it still makes a chunk.
func record(r *jsonValue, shared []string) (title, meta, body string) {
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
	var w textWriter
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
		w.value(k, v, true)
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

// value writes a field. A top-level long string is its text alone; a nested one gets its path on
// the line before it. Objects and arrays are walked, their scalars written as "path: value".
func (w *textWriter) value(path string, v *jsonValue, top bool) {
	switch v.kind {
	case 'z':
	case 's':
		if f, ok := fact(path, v); ok {
			w.line(f)
			return
		}
		if s := strings.TrimSpace(v.s); s != "" {
			if top {
				w.block(s)
			} else {
				w.block(path + ":\n" + s)
			}
		}
	case 'n', 'b':
		w.line(path + ": " + v.s)
	case 'o':
		for i, k := range v.keys {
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
		for _, e := range v.values {
			w.value(path, e, false)
		}
	}
}
