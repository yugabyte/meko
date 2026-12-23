package memory

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yugabyte/meko/src/meko/internal/knowledge"
	"github.com/yugabyte/meko/src/meko/internal/store"
)

func file(n int64) store.KBKey  { return store.KBKey{Document: n} }
func promo(n int64) store.KBKey { return store.KBKey{Promoted: n} }

// cand is a candidate chunk of a file, with a rerank score unless it's negative.
func cand(row, doc int64, score float64) KBResult {
	r := KBResult{rowid: row, key: file(doc)}
	if score >= 0 {
		r.RerankScore = &score
	}
	return r
}

func TestPerDoc(t *testing.T) {
	hits := make([]store.KBHit, 0, 6)
	for i, k := range []store.KBKey{file(1), file(1), file(1), file(2), promo(1), file(3)} {
		hits = append(hits, store.KBHit{Rowid: int64(i), Key: k})
	}
	rows := func(hs []store.KBHit) (out []int64) {
		for _, h := range hs {
			out = append(out, h.Rowid)
		}
		return out
	}
	if got := rows(perDoc(hits, 4, 2)); !reflect.DeepEqual(got, []int64{0, 1, 3, 4}) {
		t.Errorf("got %v", got)
	}
	if got := perDoc(nil, 4, 2); got != nil {
		t.Errorf("of nothing: %v", got)
	}
}

func TestRankDocs(t *testing.T) {
	keys := func(ds []rankedDoc) (out []int64) {
		for _, d := range ds {
			out = append(out, d.key.Document)
		}
		return out
	}
	// Merged order 1, 2, 3; the reranker puts 3 first and 1 last.
	cands := []KBResult{cand(1, 1, 0.1), cand(2, 2, 0.5), cand(3, 3, 0.9)}
	if got := keys(rankDocs(cands, 0.7)); !reflect.DeepEqual(got, []int64{3, 2, 1}) {
		t.Errorf("mostly reranked: %v", got)
	}
	if got := keys(rankDocs(cands, 0.1)); !reflect.DeepEqual(got, []int64{1, 2, 3}) {
		t.Errorf("mostly merged: %v", got)
	}
	// A file scores its best chunk, plus a fifth of its second and third, and nothing for its fourth.
	docs := rankDocs([]KBResult{cand(1, 1, 0.9), cand(2, 1, 0.8), cand(3, 1, 0.7), cand(4, 1, 0.6)}, 0.7)
	want := 1.0/21 + 0.2/22 + 0.2/23
	if len(docs) != 1 || len(docs[0].hits) != 4 || math.Abs(docs[0].score-want) > 1e-12 {
		t.Errorf("one file's score %+v, want %v", docs, want)
	}
	// Without rerank scores the merged order stands.
	unranked := []KBResult{cand(1, 5, -1), cand(2, 4, -1), cand(3, 6, -1)}
	if got := keys(rankDocs(unranked, 0.7)); !reflect.DeepEqual(got, []int64{5, 4, 6}) {
		t.Errorf("unranked: %v", got)
	}
	if got := rankDocs(nil, 0.7); len(got) != 0 {
		t.Errorf("of nothing: %v", got)
	}
}

func TestMergeRanksAndChoose(t *testing.T) {
	// Fair in all three lists beats first in one.
	a, b := file(1), file(2)
	got := mergeRanks([][]store.KBKey{{a, file(3), b}, {file(4), b}, {file(5), b}})
	if got[0] != b || got[1] != a || len(got) != 5 {
		t.Errorf("merged %v", got)
	}
	if got = mergeRanks([][]store.KBKey{nil, {a}, nil}); !reflect.DeepEqual(got, []store.KBKey{a}) {
		t.Errorf("one list: %v", got)
	}
	// Memories passed on the way come first and take no file's place; those after the last file don't.
	none := store.KBKey{}
	ranking := []store.KBKey{file(1), promo(1), file(2), promo(2), file(3), promo(3)}
	got = choose(ranking, none, 3)
	if want := []store.KBKey{promo(1), promo(2), file(1), file(2), file(3)}; !reflect.DeepEqual(got, want) {
		t.Errorf("chose %v, want %v", got, want)
	}
	many := make([]store.KBKey, 0, 10)
	for i := range 9 {
		many = append(many, promo(int64(i+1)))
	}
	if got = choose(append(many, file(1)), none, 8); len(got) != maxMemories+1 || got[maxMemories] != file(1) {
		t.Errorf("many memories: %v", got)
	}
	// The file with the best chunk leads the files, and takes the last one's place if it wasn't chosen.
	for _, c := range []struct {
		first store.KBKey
		files int
		want  []store.KBKey
	}{
		{file(3), 3, []store.KBKey{promo(1), promo(2), file(3), file(1), file(2)}},
		{file(9), 3, []store.KBKey{promo(1), promo(2), file(9), file(1), file(2)}},
		{file(9), 8, []store.KBKey{promo(1), promo(2), promo(3), file(9), file(1), file(2), file(3)}},
		{file(2), 1, []store.KBKey{file(2)}},
	} {
		if got = choose(ranking, c.first, c.files); !reflect.DeepEqual(got, c.want) {
			t.Errorf("chose %v with %v first of %d, want %v", got, c.first, c.files, c.want)
		}
	}
}

// Irrelevant files take no relevant one's place, not even with the best chunk.
func TestOnlyRelevant(t *testing.T) {
	odd := func(k store.KBKey) bool { return k.Document%2 == 1 }
	ranking := []store.KBKey{file(2), file(4), file(1), file(6), file(3)}
	if r, first := onlyRelevant(slices.Clone(ranking), file(4), odd); !reflect.DeepEqual(choose(r, first, 2),
		[]store.KBKey{file(1), file(3)}) {
		t.Errorf("chose from %v, first %v", r, first)
	}
	if _, first := onlyRelevant(slices.Clone(ranking), file(9), odd); first != file(9) {
		t.Errorf("first %v, want file 9", first)
	}
}

func TestBestFile(t *testing.T) {
	hit := func(k store.KBKey, score float64) KBResult { return KBResult{key: k, RerankScore: &score} }
	got := bestFile([]KBResult{hit(file(1), 0.4), {key: file(2)}}, []KBResult{hit(promo(1), 0.9), hit(file(3), 0.7)})
	if got != file(3) {
		t.Errorf("best file %v", got)
	}
	if got = bestFile([]KBResult{{key: file(1)}}, nil); got != (store.KBKey{}) {
		t.Errorf("without rerank scores: %v", got)
	}
}

// piecesOf is a file's chunks as they're stored; old leaves out how they were cut, as before 0017.
func piecesOf(t *testing.T, name, text string, old bool) []store.KBPiece {
	t.Helper()
	d, err := knowledge.Read(context.Background(), name, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]store.KBPiece, len(d.Chunks))
	for i, c := range d.Chunks {
		out[i] = store.KBPiece{Rowid: int64(i + 1), Text: c.Text, Prefix: c.Prefix, Overlap: c.Overlap}
		if old {
			out[i].Prefix, out[i].Overlap = -1, -1
		}
	}
	return out
}

func numbered(words int) string {
	var b strings.Builder
	for i := range words {
		fmt.Fprintf(&b, "wörd%d ", i)
		if i%40 == 39 {
			b.WriteString("\n\n")
		}
	}
	return b.String()
}

func TestRebuild(t *testing.T) {
	squash := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	body := numbered(1500)
	for _, old := range []bool{false, true} {
		pieces := piecesOf(t, "f.xml", body, old)
		doc := rebuild(pieces)
		if got, want := squash(string(doc.text)), squash(body); got != want {
			t.Errorf("old=%v: rebuilt %d characters, want %d", old, len(got), len(want))
		}
		for i, p := range pieces {
			_, want := cutPrefix(p)
			if at := doc.at[i]; string(doc.text[at.from:at.to]) != want {
				t.Fatalf("old=%v chunk %d is at %+v: %.60q, want %.60q", old, i, at, string(doc.text[at.from:at.to]), want)
			}
		}
		// Sections keep their headings, each once, and the document's name isn't repeated.
		md := string(rebuild(piecesOf(t, "n.md", "# Ops\n\n"+body+"\n\n## Backups\n\nNightly.", old)).text)
		if strings.Count(md, "Document: ") != 1 || strings.Count(md, "Section: Ops\n") != 1 ||
			!strings.HasSuffix(md, "\n\nSection: Ops > Backups\n\nNightly.") {
			t.Errorf("old=%v Markdown: %.200q ... %.80q", old, md, md[len(md)-80:])
		}
	}
	// Where chunks were left out, a gap says so, and what they shared with the next isn't cut from it.
	pieces := piecesOf(t, "f.txt", body, false)
	pieces = append(pieces[:1:1], pieces[5:]...)
	pieces[1].Gap = true
	doc := rebuild(pieces)
	if want := pieces[0].Text + gap + pieces[1].Text; !strings.HasPrefix(string(doc.text), want) ||
		string(doc.text[doc.at[1].from:doc.at[1].to]) != pieces[1].Text {
		t.Errorf("with a gap: %.300q", string(doc.text))
	}
	// A text file's byline is only in its text.
	news := string(rebuild(piecesOf(t, "a.txt", "Rates rise\nExample Wire · Alice\n\n"+body, false)).text)
	if n := strings.Count(news, "Example Wire"); n != 1 {
		t.Errorf("the byline is there %d times", n)
	}
	if doc := rebuild(nil); len(doc.text) != 0 {
		t.Errorf("of nothing: %q", string(doc.text))
	}
}

func TestPassageWindows(t *testing.T) {
	text := []rune(strings.Repeat("é", 400) + strings.Repeat("a", 9600) + "HIT1" + strings.Repeat("b", 9996) + "HIT2" +
		strings.Repeat("c", 9996))
	one, two := span{10000, 10004}, span{20000, 20004}
	size := utf8.RuneCountInString

	all := aroundAll(text, []span{one, two}, 8000)
	if !strings.Contains(all, "HIT1") || !strings.Contains(all, "HIT2") || strings.Count(all, gap) != 2 ||
		size(all) > 8000 || size(all) < 7990 || !strings.HasPrefix(all, strings.Repeat("é", passageHead)+gap) {
		t.Errorf("around all: %d characters, %d gaps", size(all), strings.Count(all, gap))
	}
	single := aroundOne(text, []span{one, two}, 8000)
	if !strings.Contains(single, "HIT1") || strings.Contains(single, "HIT2") || strings.Count(single, gap) != 1 ||
		size(single) > 8000 || size(single) < 7900 {
		t.Errorf("around one: %d characters, %d gaps", size(single), strings.Count(single, gap))
	}
	if near := aroundOne(text, []span{one, {13000, 13004}}, 8000); !strings.Contains(near, "HIT1") {
		t.Error("two near hits lost the first")
	}
	// At every size and place: valid text, never past the size, and the best hit in when there's room.
	for _, n := range []int{1, 300, 360, 370, 1000, 1001, 5000, 40000} {
		for _, h := range [][]span{nil, {one}, {{0, 1000}}, {{29000, 30000}}, {{0, 30000}}, {two, one}} {
			for name, f := range map[string]func([]rune, []span, int) string{"all": aroundAll, "one": aroundOne} {
				if name == "one" && n < 1000 { // it's always asked for passageChars
					continue
				}
				got := f(text, h, n)
				if size(got) > n || !utf8.ValidString(got) {
					t.Errorf("%s at %d with %v: %d characters", name, n, h, size(got))
				}
				if n >= 5000 && len(h) > 0 && h[0] == one && !strings.Contains(got, "HIT1") {
					t.Errorf("%s at %d lost the hit", name, n)
				}
			}
		}
	}
}

func TestDensest(t *testing.T) {
	text := strings.Repeat("filler words here. ", 200) + "The Turbine blade cracked." +
		strings.Repeat(" more filler text", 200)
	at := densest([]rune(text), map[string]float64{"turbine": 3, "blade": 2, "filler": 0.1})
	if got := string([]rune(text)[at.from:at.to]); !strings.Contains(got, "Turbine blade") || at.to-at.from != denseWidth {
		t.Errorf("chose %+v", at)
	}
	// Accents are ignored, as the word index does, precomposed or not.
	for _, name := range []string{"M\u00fcller", "Mu\u0308ller", "Muller"} {
		for _, term := range []string{"muller", "m\u00fcller"} {
			if at = densest([]rune(strings.Repeat("filler ", 1000)+name), map[string]float64{term: 1}); at.from == 0 {
				t.Errorf("%q isn't found by %q", name, term)
			}
		}
	}
	if at = densest([]rune("short"), map[string]float64{"short": 1}); at != (span{0, 5}) {
		t.Errorf("a short text: %+v", at)
	}
	if at = densest([]rune(text), nil); at.from != 0 {
		t.Errorf("no terms: %+v", at)
	}
}

// promote adds a memory to a conversation and promotes it.
func (h *harness) promote(conv, text string) string {
	h.t.Helper()
	ctx := context.Background()
	added, err := h.svc.AddMemory(ctx, AddMemory{DatapackID: h.dp, AgentID: "a", ConversationID: conv, Text: text})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err = h.svc.PromoteMemories(ctx, h.dp, "a", []string{added[0].ID}); err != nil {
		h.t.Fatal(err)
	}
	return added[0].ID
}

func TestSearchByDocument(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	// Twelve files on one subject, one of them long with its answer deep inside.
	for i := range 11 {
		h.upload(fmt.Sprintf("note%d.txt", i),
			[]byte(fmt.Sprintf("Turbine note %d\n\nThe turbine ran well on day %d.\n", i, i)))
	}
	long := h.upload("manual.txt", []byte("Turbine manual\n\n"+numbered(3000)+
		"\n\nThe turbine flange torque is ninety newton meters.\n\n"+numbered(3000)))
	h.index()
	m1 := h.promote("conv", "Turbine flange torque was agreed with Alice.")
	m2 := h.promote("conv", "Turbine flange bolts come from the north store.")

	const q = "turbine flange torque"
	res, err := h.svc.SearchKnowledge(ctx, h.dp, q, 10)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	files, chars := 0, 0
	for i, r := range res {
		chars += utf8.RuneCountInString(r.ChunkText)
		if r.MetadataFilters["source"] == "memory" {
			seen[fmt.Sprint(r.MetadataFilters["memory_id"])]++
			if files > 0 {
				t.Errorf("result %d: a memory after a file", i)
			}
			continue
		}
		files++
		seen[r.DocumentID]++
		if r.DocumentID == h.status(long.Key).Document.ID {
			if !strings.Contains(r.ChunkText, "ninety newton meters") || !strings.Contains(r.ChunkText, gap) ||
				!strings.HasPrefix(r.ChunkText, "Turbine manual") ||
				utf8.RuneCountInString(r.ChunkText) > passageChars {
				t.Errorf("the manual's text: %d characters, %.80q", len(r.ChunkText), r.ChunkText)
			}
		}
	}
	// Both memories of one conversation come back, and each file once, 8 at most.
	if seen[m1] != 1 || seen[m2] != 1 || files != maxFiles || len(seen) != len(res) || chars > KnowledgeChars ||
		seen[h.status(long.Key).Document.ID] != 1 {
		t.Errorf("%d files, %d characters, seen %v", files, chars, seen)
	}
	// limit caps the files.
	if res, err = h.svc.SearchKnowledge(ctx, h.dp, q, 2); err != nil || len(res) > 2+maxMemories {
		t.Errorf("limit 2: %d results %v", len(res), err)
	}
	if res, err = h.svc.searchKnowledge(ctx, h.dp, q, 8, 1500, 0); err != nil {
		t.Fatal(err)
	}
	chars = 0
	for _, r := range res {
		chars += utf8.RuneCountInString(r.ChunkText)
	}
	if chars > 1500 || chars == 0 {
		t.Errorf("%d characters with room for 1500", chars)
	}
	// A file cut short for want of room still shows what was found in it.
	if res, err = h.svc.searchKnowledge(ctx, h.dp, "ninety newton meters", 1, 1600, 0); err != nil || len(res) == 0 {
		t.Fatal(res, err)
	}
	if last := res[len(res)-1].ChunkText; !strings.Contains(last, "ninety newton meters") {
		t.Errorf("with little room, the manual's text is %.200q", last)
	}

	// With search = "chunks", chunks come back.
	h.svc.kbChunks = true
	res, err = h.svc.SearchKnowledge(ctx, h.dp, q, 10)
	if err != nil || len(res) == 0 {
		t.Fatal(res, err)
	}
	for _, r := range res {
		if utf8.RuneCountInString(r.ChunkText) > knowledge.ChunkSize {
			t.Errorf("a chunk of %d characters", len(r.ChunkText))
		}
	}
}

// Memories and files are ranked together: a few files still come back among many memories, and a
// memory with the answer among many files.
func TestMemoriesAndFilesTogether(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	offer := h.upload("pumps.txt", []byte("Pump guide\n\nThe pump inlet valve opens clockwise.\n"))
	h.index()
	for i := range 80 {
		h.promote(fmt.Sprintf("c%d", i%7), fmt.Sprintf("Pump %d inlet was checked.", i))
	}
	res, err := h.svc.SearchKnowledge(ctx, h.dp, "pump inlet valve", 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range res {
		found = found || r.DocumentID == h.status(offer.Key).Document.ID
	}
	if !found || len(res) > 1+maxMemories {
		t.Errorf("among many memories: the file found is %v, of %d results", found, len(res))
	}
	for i := range 40 {
		h.upload(fmt.Sprintf("p%d.txt", i), []byte(fmt.Sprintf("Pump log %d\n\nPump inlet reading %d was normal.\n", i, i)))
	}
	h.index()
	id := h.promote("c", "Pump inlet seal kits are stored in cabinet nine.")
	res, err = h.svc.SearchKnowledge(ctx, h.dp, "pump inlet seal kits cabinet", 10)
	if err != nil || len(res) == 0 || res[0].MetadataFilters["memory_id"] != id {
		t.Errorf("among many files: %+v %v", res, err)
	}
}

// A record far down a long list comes back, though the list's first chunk, the only one with a table's
// column names, matches the question best. Records come back whole, and so do the column names.
func TestRecordOfLongList(t *testing.T) {
	const note = "seen by the crew of the night shift, who left it running until the morning"
	const wide = 40 // columns, whose names take more than passageHead characters
	var header, csv, xml, jsn, tiny strings.Builder
	header.WriteString("machine,fault code recorded for machine")
	for i := range wide {
		fmt.Fprintf(&header, ",a column name %d", i)
	}
	csv.WriteString(header.String() + "\n")
	xml.WriteString("<machines>\n<m fault=\"fault code recorded for machine\"/>\n")
	jsn.WriteString(`[{"machine": "none", "fault code": "fault code recorded for machine"}`)
	tiny.WriteString(jsn.String()) // too many values for its size to be read as records
	for i := range 1500 {
		fmt.Fprintf(&csv, "MC%d,E%d%s\n", 1000+i, 100000+i, strings.Repeat(",5", wide))
		fmt.Fprintf(&xml, "<m><id>MC%d</id><fault>E%d</fault></m>\n", 1000+i, 100000+i)
		fmt.Fprintf(&jsn, `,{"machine": "MC%d", "fault code": "E%d", "note": "%s"}`, 1000+i, 100000+i, note)
		fmt.Fprintf(&tiny, `,{"machine": "MC%d", "fault code": "E%d"}`, 1000+i, 100000+i)
	}
	xml.WriteString("</machines>\n")
	jsn.WriteString("]")
	tiny.WriteString("]")
	for _, c := range []struct{ name, text, start, record, end string }{
		{"m.csv", csv.String(), header.String() + "\n", "MC2200,E101200" + strings.Repeat(",5", wide), "\n"},
		{"m.xml", xml.String(), "<machines>\n", "<m><id>MC2200</id><fault>E101200</fault></m>", "\n"},
		{"m.json", jsn.String(), "m\n", "machine: MC2200\nfault code: E101200\nnote: " + note, "\n\n"},
		{"tiny.json", tiny.String(), `[{"machine": "none"`, `{"machine": "MC2200", "fault code": "E101200"},`, "},"},
	} {
		h := newHarness(t, hashEmbedder)
		h.upload(c.name, []byte(c.text))
		h.index()
		res, err := h.svc.SearchKnowledge(context.Background(), h.dp, "fault code recorded for machine MC2200", 10)
		if err != nil || len(res) != 1 {
			t.Fatal(c.name, len(res), err)
		}
		got := res[0].ChunkText
		if !strings.HasPrefix(got, c.start) || !strings.Contains(got, c.record) || !strings.Contains(got, gap) ||
			utf8.RuneCountInString(got) > passageChars {
			t.Errorf("%s: %d characters, %.200q", c.name, len(got), got)
		}
		whole := map[string]bool{"": true}
		doc := c.text
		if c.name == "m.json" {
			doc = "m\n\nmachine: none\nfault code: fault code recorded for machine\n\n"
			for i := range 1500 {
				doc += fmt.Sprintf("machine: MC%d\nfault code: E%d\nnote: %s\n\n", 1000+i, 100000+i, note)
			}
		}
		for _, r := range strings.Split(doc, c.end) {
			whole[strings.TrimSpace(r)] = true
		}
		// Two chunks of a list join at a line break, so their records read as one there.
		got = strings.ReplaceAll(got, "\nmachine: ", "\n\nmachine: ")
		for _, part := range strings.Split(got, gap) {
			for _, r := range strings.Split(part, c.end) {
				if !whole[strings.TrimSpace(r)] {
					t.Errorf("%s: a cut record %q", c.name, r)
				}
			}
		}
	}
}

// Text with no record's end near is cut as prose, and within the size.
func TestAroundRecordsOfOneLine(t *testing.T) {
	text := []rune(strings.Repeat("word ", 4000))
	for _, size := range []int{1000, 8000} {
		got := aroundRecords(text, []span{{9000, 9900}}, size, "\n")
		if n := utf8.RuneCountInString(got); n > size || n < size/2 {
			t.Errorf("%d characters of %d", n, size)
		}
	}
}

// Cards for files indexed before them never fill more of the embedder's queue than maxWaitingCards.
func TestMissingCardsLimit(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	for i := range maxWaitingCards + 100 {
		h.upload(fmt.Sprintf("f%d.txt", i), []byte(fmt.Sprintf("Note %d\n\nThe heron %d nests.\n", i, i)))
	}
	h.index()
	db, err := sql.Open("sqlite3", "file:"+h.l.DB+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// All but one of the first group's cards wait already.
	if _, err = db.Exec("DELETE FROM kb_cards WHERE rowid > ?", embedBatch-1); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE kb_cards SET embedded = 0"); err != nil {
		t.Fatal(err)
	}
	h.svc.cardsDone.Store(false)
	h.svc.cardsAfter = 0
	for range 3 { // it's woken again and again while they wait
		if err = h.svc.AddMissingCards(ctx); err != nil {
			t.Fatal(err)
		}
	}
	waiting, err := h.st.PendingKBCards(ctx, 10*maxWaitingCards)
	if err != nil || len(waiting) > maxWaitingCards || len(waiting) <= embedBatch {
		t.Errorf("%d cards wait, at most %d may: %v", len(waiting), maxWaitingCards, err)
	}
}

// Long memories leave room for files.
func TestLongMemoriesLeaveRoom(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	guide := h.upload("pumps.txt", []byte("Pump guide\n\nThe pump inlet valve opens clockwise.\n"))
	h.index()
	for i := range maxMemories {
		h.promote("c", fmt.Sprintf("Pump inlet valve notes %d. ", i)+numbered(1500))
	}
	res, err := h.svc.SearchKnowledge(ctx, h.dp, "pump inlet valve", 10)
	if err != nil || len(res) < 3 {
		t.Fatal(len(res), err)
	}
	used := 0
	for _, r := range res[:len(res)-1] {
		used += utf8.RuneCountInString(r.ChunkText)
	}
	if last := res[len(res)-1]; last.DocumentID != h.status(guide.Key).Document.ID || used > KnowledgeChars/2 {
		t.Errorf("%d characters of memories, then %.80q", used, last.ChunkText)
	}
}

// Files indexed before cards get theirs when the indexer has nothing queued, whether or not their
// bytes can still be read, and are found meanwhile.
func TestAddMissingCards(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	a := h.upload("alpha.txt", []byte("Alpha title\nExample Wire · Alice\n\nThe heron nests by the weir.\n"))
	b := h.upload("beta.txt", []byte("Beta title\n\nThe otter sleeps under the bridge.\n"))
	h.index()
	db, err := sql.Open("sqlite3", "file:"+h.l.DB+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("DELETE FROM kb_cards"); err != nil {
		t.Fatal(err)
	}
	h.svc.cardsDone.Store(false)
	h.svc.cardsAfter = 0
	// Found by its chunks while it has no card.
	if res, serr := h.svc.SearchKnowledge(ctx, h.dp, "heron weir", 10); serr != nil || len(res) == 0 ||
		!strings.Contains(res[0].ChunkText, "heron") {
		t.Fatalf("without cards: %+v %v", res, serr)
	}
	beta := h.status(b.Key).Document
	if err = os.Remove(filepath.Join(h.l.KnowledgeFiles, h.dp, beta.ContentHash)); err != nil {
		t.Fatal(err)
	}
	// A queued file goes first.
	h.upload("gamma.txt", []byte("Gamma title\n\nA new file.\n"))
	if err = h.svc.AddMissingCards(ctx); err != nil || h.svc.cardsDone.Load() {
		t.Fatalf("cards were added before a queued file was indexed: %v", err)
	}
	h.index()
	if err = h.svc.AddMissingCards(ctx); err != nil || !h.svc.cardsDone.Load() {
		t.Fatalf("the missing cards: %v", err)
	}
	cards, err := h.st.PendingKBCards(ctx, 10)
	if err != nil || len(cards) != 2 ||
		cards[0].Text != "Alpha title\nExample Wire · Alice\nThe heron nests by the weir." ||
		!strings.HasPrefix(cards[1].Text, "beta\n") || !strings.Contains(cards[1].Text, "otter") {
		t.Fatalf("cards %+v %v", cards, err)
	}
	if st := h.status(a.Key).Document; st.Status != store.DocCompleted || st.ChunksProcessed != 1 {
		t.Errorf("the file changed: %+v", st)
	}
	h.index()
	for q, id := range map[string]string{"example wire": h.status(a.Key).Document.ID, "otter": beta.ID} {
		if res, err := h.svc.SearchKnowledge(ctx, h.dp, q, 10); err != nil || len(res) == 0 || res[0].DocumentID != id {
			t.Errorf("%s: %+v %v", q, res, err)
		}
	}
}
