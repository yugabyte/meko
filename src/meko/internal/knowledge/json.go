package knowledge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Structure-aware JSON chunking, for the MEKO-1493 B1 ablation (ablation/local-meko-json-chunks).
//
// A JSON object is read as a record: its short fields (ids, names, statuses, dates, short lists) are
// its metadata, and its long text fields (messages, description, body, transcript, ...) are its
// content. The metadata becomes the first section, as "key: value" lines; each content field becomes
// a section named after its key, with its string decoded, so its line breaks are real ones that
// splitText can cut at. The sections then go through sectionChunks like Markdown's, so every chunk
// starts with "Document: <title>" and "Section: <field>" and says which record it is from.
//
// The rules are generic: they read no dataset-specific hints such as a "content_field_names" key.
// A file that isn't a single JSON object (an array, a scalar, JSON Lines, or not JSON at all) is
// chunked as plain text, as before.

// longField is the length, in characters, from which a string or a joined list is content rather
// than metadata. A field with a line break is content at any length.
const longField = 300

// titleKeys are the keys tried, in order, for the record's title; the first short string wins.
var titleKeys = []string{"title", "subject", "summary", "name", "company_name", "channel", "key", "id"}

// skipKeys are bookkeeping fields that carry no meaning for search: dropped from the metadata.
var skipKeys = map[string]bool{"title_field_name": true, "content_field_names": true, "dataset_doc_uuid": true}

type jsonField struct {
	key string
	val any
}

// jsonFields reads a JSON object's fields in the file's order. ok is false when data isn't exactly
// one JSON object.
func jsonFields(data []byte) (fields []jsonField, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, _ := t.(string)
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, false
		}
		fields = append(fields, jsonField{key, v})
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err == nil { // anything after the object: JSON Lines or junk
		return nil, false
	}
	return fields, true
}

// scalarText is a scalar's text, and false for null, objects and arrays.
func scalarText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x), true
	case json.Number:
		return x.String(), true
	case bool:
		return fmt.Sprint(x), true
	}
	return "", false
}

// fieldText renders a field's value as text, and whether it is content (long, or multi-line).
func fieldText(v any) (text string, content bool) {
	if s, ok := scalarText(v); ok {
		return s, runes(s) > longField || strings.Contains(s, "\n")
	}
	switch x := v.(type) {
	case []any:
		var items []string
		scalars := true
		for _, it := range x {
			s, ok := scalarText(it)
			if !ok {
				scalars = false
				break
			}
			if s != "" {
				items = append(items, s)
			}
		}
		if scalars {
			joined := strings.Join(items, ", ")
			if runes(joined) <= longField && !strings.Contains(joined, "\n") {
				return joined, false
			}
			return strings.Join(items, "\n"), true
		}
	}
	if v == nil {
		return "", false
	}
	b, _ := json.MarshalIndent(v, "", "  ") // nested objects and mixed lists: kept whole, readable
	return string(b), true
}

// keyHeading turns a key into a section heading: keyHeading("root_cause") is "root cause".
func keyHeading(key string) string { return strings.TrimSpace(strings.ReplaceAll(key, "_", " ")) }

// jsonSections is a JSON record's title and sections, and false when data isn't one JSON object.
func jsonSections(data []byte) (title string, sections []section, ok bool) {
	fields, ok := jsonFields(data)
	if !ok {
		return "", nil, false
	}
	byKey := map[string]any{}
	for _, f := range fields {
		byKey[f.key] = f.val
	}
	for _, k := range titleKeys {
		if s, ok := byKey[k].(string); ok {
			if s = strings.TrimSpace(s); s != "" && runes(s) <= maxHeading && !strings.Contains(s, "\n") {
				title = s
				break
			}
		}
	}
	var meta []string
	var content []section
	for _, f := range fields {
		if skipKeys[f.key] {
			continue
		}
		text, isContent := fieldText(f.val)
		if text == "" {
			continue
		}
		if isContent {
			content = append(content, section{path: []string{keyHeading(f.key)}, text: text})
		} else {
			meta = append(meta, f.key+": "+text)
		}
	}
	if len(meta) > 0 {
		sections = append(sections, section{text: strings.Join(meta, "\n")})
	}
	return title, append(sections, content...), true
}
