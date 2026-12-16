package memory

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBlendAndPickDocs(t *testing.T) {
	c := func(id, doc string, score float64) KBResult {
		return KBResult{ID: id, DocumentID: doc, RerankScore: &score}
	}
	// fused order a, b, c, d; the reranker prefers d, then c.
	got := blend([]KBResult{c("a", "A", 0.1), c("b", "B", 0.2), c("c", "A", 0.8), c("d", "D", 0.9)})
	var ids string
	for _, g := range got {
		ids += g.ID
	}
	// a .45/21+.55/24=.04435 b .45/22+.55/23=.04437 c .45/23+.55/22=.04457 d .45/24+.55/21=.04494
	if ids != "dcba" {
		t.Errorf("blended order %q", ids)
	}
	docs := pickDocs(got, 2)
	// A has two chunks, so its .04457+.2x.04435 beats D's .04494; B is cut.
	if len(docs) != 2 || docs[0][0].DocumentID != "A" || docs[1][0].DocumentID != "D" || len(docs[0]) != 2 {
		t.Errorf("picked %+v", docs)
	}
}

func TestStitch(t *testing.T) {
	if got := stitch([]string{"one two three four", "three four five six", "seven"}); got != "one two three four five six\nseven" {
		t.Errorf("plain: %q", got)
	}
	p := "Document: ENG-1\nSection: body\n\n"
	got := stitch([]string{"Document: ENG-1\nSection: metadata\n\nstatus: open", p + "alpha beta gamma delta", p + "gamma delta epsilon"})
	want := "Document: ENG-1\nSection: metadata\n\nstatus: open\n\nSection: body\n\nalpha beta gamma delta epsilon"
	if got != want {
		t.Errorf("sections: %q", got)
	}
}

func TestWindowAround(t *testing.T) {
	short := "short text"
	if windowAround(short, []string{"text"}, 100, 10) != short {
		t.Error("a short document changed")
	}
	hit := "THE HIT é is here"
	long := "HEADER" + strings.Repeat("é", 5000) + hit + strings.Repeat("z", 5000)
	got := windowAround(long, []string{hit}, 1000, 50)
	if n := utf8.RuneCountInString(got); n > 1000 || !strings.HasPrefix(got, "HEADER") || !strings.Contains(got, hit) ||
		!strings.Contains(got, "\n...\n") {
		t.Errorf("window of %d: %.80q", n, got)
	}
	if got = windowAround(long, []string{"absent"}, 1000, 50); utf8.RuneCountInString(got) != 1000 {
		t.Error("no hit: want the start of the document")
	}
}

// TestSearchExpand checks the A2e arm returns each document once, whole, with no more than 8.
func TestSearchExpand(t *testing.T) {
	h := newHarness(t, hashEmbedder)
	var long strings.Builder
	for i := 0; i < 40; i++ {
		long.WriteString("Backups run nightly and are kept for thirty days in cold storage number " + strings.Repeat("x", i+1) + ".\n")
	}
	h.upload("backups.txt", []byte(long.String()))
	h.upload("pager.txt", []byte("The pager rotation changes every Monday."))
	h.index()
	res, err := h.svc.SearchKnowledgeMode(context.Background(), h.dp, "how long are backups kept", 10, SearchExpand)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	whole := false
	for _, r := range res {
		if seen[r.DocumentID] {
			t.Errorf("document %s returned twice", r.DocumentID)
		}
		seen[r.DocumentID] = true
		whole = whole || r.ChunkText == strings.TrimSpace(long.String())
	}
	if len(res) == 0 || len(res) > expandDocs || !whole {
		t.Errorf("%d results, whole document found: %v", len(res), whole)
	}
}
