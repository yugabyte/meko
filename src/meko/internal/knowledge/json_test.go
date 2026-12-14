package knowledge

import (
	"context"
	"strings"
	"testing"
)

func TestJSONRecordChunks(t *testing.T) {
	doc := `{"key": "SUP-1", "summary": "pinned model evicted", "priority": "P1", "labels": ["canary", "ttl"],
	 "description": "Issue summary:\nCustomers saw mixed outputs.\n\nImpact:\n- Several hundred requests",
	 "title_field_name": "summary", "content_field_names": ["description"], "dataset_doc_uuid": "u-1", "empty": null}`
	chunks, err := Chunks(context.Background(), "jira__SUP-1.json", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("want a metadata chunk and a description chunk, got %d: %q", len(chunks), chunks)
	}
	meta, desc := chunks[0], chunks[1]
	if !strings.HasPrefix(meta, "Document: pinned model evicted\n\n") {
		t.Errorf("title from summary (key comes later in titleKeys): %q", meta)
	}
	for _, want := range []string{"key: SUP-1", "priority: P1", "labels: canary, ttl"} {
		if !strings.Contains(meta, want) {
			t.Errorf("metadata misses %q: %q", want, meta)
		}
	}
	for _, gone := range []string{"title_field_name", "dataset_doc_uuid", "empty", "Issue summary"} {
		if strings.Contains(meta, gone) {
			t.Errorf("metadata has %q: %q", gone, meta)
		}
	}
	if !strings.HasPrefix(desc, "Document: pinned model evicted\nSection: description\n\nIssue summary:\nCustomers") {
		t.Errorf("description chunk: real line breaks under a Section prefix: %q", desc)
	}
	if strings.Contains(desc, `\n`) || strings.Contains(desc, `"`) {
		t.Errorf("description still JSON-escaped: %q", desc)
	}
}

func TestJSONLongThreadCutsAtMessages(t *testing.T) {
	var msgs []string
	for i := 0; i < 40; i++ {
		msgs = append(msgs, "Kai - oncall: message number "+strings.Repeat("x", 60))
	}
	doc := `{"channel": "incidents", "participants": ["Kai - oncall"], "messages": "` + strings.Join(msgs, `\n`) + `"}`
	chunks, err := Chunks(context.Background(), "slack.json", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 3 {
		t.Fatalf("a ~4000-char thread should be several chunks, got %d", len(chunks))
	}
	for _, c := range chunks[1:] {
		if !strings.HasPrefix(c, "Document: incidents\nSection: messages\n\n") {
			t.Errorf("every thread chunk names its document and field: %q", c[:60])
		}
		body := c[strings.Index(c, "\n\n")+2:]
		for _, line := range strings.Split(body, "\n") {
			if !strings.HasPrefix(line, "Kai - oncall: message number ") {
				t.Errorf("a cut mid-message: %q", line)
			}
		}
		if runes(c) > ChunkSize {
			t.Errorf("chunk over ChunkSize: %d", runes(c))
		}
	}
}

func TestJSONNotAnObjectIsPlainText(t *testing.T) {
	for _, doc := range []string{`[{"a": 1}, {"a": 2}]`, `"just a string"`, "{\"a\": 1}\n{\"a\": 2}\n", `{"a": `} {
		chunks, err := Chunks(context.Background(), "x.json", []byte(doc))
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		if want := splitText(doc, ChunkSize, ChunkOverlap); strings.Join(chunks, "|") != strings.Join(want, "|") {
			t.Errorf("%q: want plain-text chunks %q, got %q", doc, want, chunks)
		}
	}
}

func TestJSONNoTitleUsesFilename(t *testing.T) {
	chunks, err := Chunks(context.Background(), "docs/note-7.json", []byte(`{"body": "line one\nline two"}`))
	if err != nil || len(chunks) != 1 || !strings.HasPrefix(chunks[0], "Document: note-7\nSection: body\n\nline one\nline two") {
		t.Fatalf("got %q, %v", chunks, err)
	}
}
