package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// embedCards gives every waiting card vec.
func embedCards(t *testing.T, s *Store, vec []float32) int {
	t.Helper()
	ctx := context.Background()
	pending, err := s.PendingKBCards(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range pending {
		if err = s.PutKBCardVectors(ctx, []int64{c.Rowid}, [][]float32{vec}); err != nil {
			t.Fatal(err)
		}
	}
	return len(pending)
}

// cardRows is how many cards, card vectors and whole-file word entries there are.
func cardRows(t *testing.T, s *Store) [3]int {
	t.Helper()
	var n [3]int
	for i, table := range []string{"kb_cards", "kb_cards_vec", "kb_docs_fts"} {
		if err := s.r.QueryRow("SELECT count(*) FROM " + table).Scan(&n[i]); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

func keys(hits []KBDocHit) []KBKey {
	out := make([]KBKey, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.Key)
	}
	return out
}

func TestCards(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	addDoc(t, s, "a", hashOf('1'), "one.txt")
	d, _ := s.ClaimDocument(ctx)
	if err := s.AddCard(ctx, d.Rowid, Card{Text: "one card", Title: "Zebra report", Body: "the lions slept"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddChunks(ctx, *d, 0, []ChunkText{{Text: "P\n\nthe lions", Prefix: 3},
		{Text: "P\n\nlions slept", Prefix: 3, Overlap: 5}}, true); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.PendingKBChunks(ctx, 10)
	if err := s.PutKBChunkVectors(ctx, []int64{pending[0].Rowid, pending[1].Rowid},
		[][]float32{unit(1, 0, 0), unit(1, 0, 0)}); err != nil {
		t.Fatal(err)
	}
	// Its chunks are embedded, its card isn't: not finished, and not found by its card or its words.
	if got, _ := s.GetDocument(ctx, "a", d.ID); got.Status != DocProcessing {
		t.Fatalf("COMPLETED before its card was embedded: %+v", got)
	}
	if hits, err := s.SearchKBDocuments(ctx, "a", "lions", unit(1, 0, 0), 5); err != nil || len(hits) != 0 {
		t.Errorf("an unfinished file was found: %+v %v", hits, err)
	}
	if n := embedCards(t, s, unit(0, 1, 0)); n != 1 {
		t.Fatalf("%d cards waited", n)
	}
	if got, _ := s.GetDocument(ctx, "a", d.ID); got.Status != DocCompleted {
		t.Fatalf("not COMPLETED with its card: %+v", got)
	}

	// A second file has the word in its text only: the one with it in its title comes first.
	addDoc(t, s, "a", hashOf('2'), "two.txt")
	e, _ := s.ClaimDocument(ctx)
	_ = s.AddCard(ctx, e.Rowid, Card{Text: "two card", Title: "Trip", Body: "we saw one zebra there"})
	_ = s.AddChunks(ctx, *e, 0, chunkTexts("we saw one zebra"), true)
	pending, _ = s.PendingKBChunks(ctx, 10)
	_ = s.PutKBChunkVectors(ctx, []int64{pending[0].Rowid}, [][]float32{unit(1, 0, 0)})
	embedCards(t, s, unit(0, 0, 1))
	k1, k2 := KBKey{Document: d.Rowid}, KBKey{Document: e.Rowid}
	hits, err := s.SearchKBDocuments(ctx, "a", "which zebra?", unit(1, 0, 0), 5)
	if err != nil || !reflect.DeepEqual(keys(hits), []KBKey{k1, k2}) {
		t.Errorf("by words: %+v %v", hits, err)
	}
	if hits, _ = s.SearchKBDocuments(ctx, "a", "which zebra?", unit(1, 0, 0), 1); len(hits) != 1 {
		t.Errorf("k isn't kept to: %+v", hits)
	}
	hits, err = s.SearchKBCards(ctx, "a", unit(0, 0, 1), 5)
	if err != nil || !reflect.DeepEqual(keys(hits), []KBKey{k2, k1}) || hits[0].Distance > 1e-6 {
		t.Errorf("by card: %+v %v", hits, err)
	}
	for _, q := range []string{"the and of", ""} {
		if hits, err = s.SearchKBDocuments(ctx, "a", q, unit(1, 0, 0), 5); err != nil || len(hits) != 0 {
			t.Errorf("words %q: %+v %v", q, hits, err)
		}
	}
	if hits, _ = s.SearchKBDocuments(ctx, "b", "zebra", unit(1, 0, 0), 5); len(hits) != 0 {
		t.Errorf("another datapack's: %+v", hits)
	}

	// Its chunks come back in order, with how they were cut.
	src, err := s.KBSourceOf(ctx, "a", k1, nil)
	if err != nil || src.DocumentID != d.ID || src.Filename != "one.txt" ||
		len(src.Pieces) != 2 || src.Pieces[1].Text != "P\n\nlions slept" ||
		src.Pieces[1].Prefix != 3 || src.Pieces[1].Overlap != 5 {
		t.Errorf("source %+v %v", src, err)
	}
	if _, err = s.KBSourceOf(ctx, "b", k1, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("another datapack's file: %v", err)
	}

	// A card stays the file's one card; a deleted file takes its own along, vector and words too.
	if err = s.AddCard(ctx, d.Rowid, Card{Text: "again"}); err != nil || cardRows(t, s) != [3]int{2, 2, 2} {
		t.Errorf("a second card: %v %v", err, cardRows(t, s))
	}
	if _, _, err = s.DeleteDocument(ctx, "a", d.ID); err != nil || cardRows(t, s) != [3]int{1, 1, 1} {
		t.Errorf("after the delete: %v %v", err, cardRows(t, s))
	}
	if err = s.AddCard(ctx, d.Rowid, Card{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a card for a deleted file: %v", err)
	}
	if err = s.DeleteDatapack(ctx, "a", true); err != nil || cardRows(t, s) != [3]int{} {
		t.Errorf("after the datapack's delete: %v %v", err, cardRows(t, s))
	}
}

// A card embedded after its file was deleted, failed or put back in the queue goes nowhere.
func TestCardDroppedMeanwhile(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	addDoc(t, s, "a", hashOf('1'), "one.txt")
	for name, drop := range map[string]func(*Document) error{
		"requeued": func(*Document) error { _, err := s.RequeueProcessing(ctx); return err },
		"failed":   func(d *Document) error { return s.FailDocument(ctx, d.Rowid, "no") },
	} {
		d, err := s.ClaimDocument(ctx)
		if err != nil || d == nil {
			t.Fatal(name, d, err)
		}
		if err = s.AddCard(ctx, d.Rowid, Card{Text: "c", Body: "words"}); err != nil {
			t.Fatal(name, err)
		}
		pending, _ := s.PendingKBCards(ctx, 5)
		if err = drop(d); err != nil {
			t.Fatal(name, err)
		}
		if err = s.PutKBCardVectors(ctx, []int64{pending[0].Rowid}, [][]float32{unit(1, 0, 0)}); err != nil {
			t.Error(name, err)
		}
		if n := cardRows(t, s); n != [3]int{} {
			t.Errorf("%s: %v rows left", name, n)
		}
		// A FAILED file uploaded again is queued again.
		if _, _, err = s.AddDocument(ctx, Document{DatapackID: "a", ContentHash: hashOf('1')}); err != nil {
			t.Fatal(name, err)
		}
	}
}

// Upgrading from before cards: promoted memories get theirs in the migration, and the indexer finds
// the files that need one.
func TestCardsAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	full := migrationSource
	t.Cleanup(func() { migrationSource = full })
	before := fstest.MapFS{}
	names, _ := fs.Glob(full, "*.sql")
	for _, n := range names {
		if n < "0017" {
			b, _ := fs.ReadFile(full, n)
			before[n] = &fstest.MapFile{Data: b}
		}
	}
	migrationSource = before
	s := open(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const at = "2026-10-01T00:00:00.000000000Z"
	stmts := append(make([]string, 0, 7),
		"INSERT INTO settings(key, value) VALUES ('"+keyEmbedderProvider+"', '"+testModel.Provider+"'), ('"+
			keyEmbedderModel+"', '"+testModel.Model+"'), ('"+keyEmbeddingDims+"', '"+
			fmt.Sprint(testModel.Dims)+"')",
		"INSERT INTO datapacks(id, name, created_at, updated_at) VALUES ('a', 'dp-a', '', '')",
		"INSERT INTO promoted_memories(id, datapack_id, agent_id, conversation_id, text, created_at, "+
			"updated_at, promoted_at) VALUES ('m1', 'a', 'ag', 'conv', 'an old promotion', '"+at+"', '"+at+"', '"+at+"')")
	for i, status := range []string{DocCompleted, DocFailed, DocCompleted, DocQueued} {
		stmts = append(stmts, fmt.Sprintf("INSERT INTO kb_documents(rowid, id, datapack_id, document_key, filename, "+
			"document_type, content_hash, size_bytes, status, uploaded_at) VALUES "+
			"(%d, 'd%[1]d', 'a', 'k', 'f.txt', 'text/plain', 'h%[1]d', 1, '%s', '%s')",
			i+1, status, at))
	}
	for _, q := range stmts {
		if _, err := s.w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	migrationSource = full
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if n := embedCards(t, s, unit(1, 0, 0)); n != 1 {
		t.Fatalf("%d cards for the old promotion", n)
	}
	for what, search := range map[string]func() ([]KBDocHit, error){
		"card":  func() ([]KBDocHit, error) { return s.SearchKBCards(ctx, "a", unit(1, 0, 0), 5) },
		"words": func() ([]KBDocHit, error) { return s.SearchKBDocuments(ctx, "a", "promotion", unit(1, 0, 0), 5) },
	} {
		if hits, err := search(); err != nil || len(hits) != 1 || hits[0].Key.Promoted == 0 {
			t.Errorf("the old promotion by its %s: %+v %v", what, hits, err)
		}
	}
	var got []string
	after := int64(0)
	for {
		d, err := s.CardlessDocument(ctx, after)
		if err != nil {
			t.Fatal(err)
		}
		if d == nil {
			break
		}
		got, after = append(got, d.ID), d.Rowid
	}
	if fmt.Sprint(got) != "[d1 d3]" {
		t.Errorf("files without cards: %v", got)
	}
	if err := s.AddCard(ctx, 1, Card{Text: "c"}); err != nil {
		t.Fatal(err)
	}
	if d, err := s.CardlessDocument(ctx, 0); err != nil || d == nil || d.ID != "d3" {
		t.Errorf("after the first got its card: %+v %v", d, err)
	}
}

// What one datapack holds doesn't change how another's files rank: a word all of its files share says
// little about them, however rare it is elsewhere.
func TestDocumentWordsWeighWithinTheDatapack(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	add := func(dp string, n int, body string) KBKey {
		d := addDoc(t, s, dp, fmt.Sprintf("%064d", n), fmt.Sprintf("f%d.txt", n))
		c, err := s.ClaimDocument(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.AddCard(ctx, c.Rowid, Card{Text: "c", Body: body}); err != nil {
			t.Fatal(err)
		}
		if err = s.AddChunks(ctx, *c, 0, nil, true); err != nil {
			t.Fatal(err)
		}
		return KBKey{Document: d.Rowid}
	}
	for i := range 6 {
		add("a", i, "server server server server")
	}
	add("a", 6, "restart")
	want := add("a", 7, "server flange")
	add("a", 8, "flange restart")
	embedCards(t, s, unit(1, 0, 0))
	search := func() []KBDocHit {
		hits, err := s.SearchKBDocuments(ctx, "a", "server flange", unit(1, 0, 0), 9)
		if err != nil || len(hits) != 8 || hits[0].Key != want {
			t.Fatalf("hits %+v %v", hits, err)
		}
		return hits
	}
	alone := search()
	// Another datapack full of flanges, with no servers.
	for i := range 40 {
		add("b", i, "flange flange")
	}
	embedCards(t, s, unit(1, 0, 0))
	if got := search(); !reflect.DeepEqual(keys(got), keys(alone)) {
		t.Errorf("another datapack changed the order: %v, was %v", keys(got), keys(alone))
	}
	// One word alone, and one beside a word the datapack doesn't have.
	for _, q := range []string{"flange", "flange zebra"} {
		if hits, err := s.SearchKBDocuments(ctx, "a", q, unit(1, 0, 0), 9); err != nil || len(hits) != 2 {
			t.Errorf("%q: hits %+v %v", q, hits, err)
		}
	}
	w, err := s.KBTermWeights(ctx, "a", "server flange")
	if err != nil || w["flange"] <= w["server"] {
		t.Errorf("weights %v %v", w, err)
	}
}

// Files deleted since don't change how the rest rank: FTS5 goes on counting them in a word's rarity.
func TestDocumentWordsAfterDeletes(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	add := func(n int, body string) {
		addDoc(t, s, "a", fmt.Sprintf("%064d", n), fmt.Sprintf("f%d.txt", n))
		c, err := s.ClaimDocument(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.AddCard(ctx, c.Rowid, Card{Text: "c", Body: body}); err != nil {
			t.Fatal(err)
		}
		if err = s.AddChunks(ctx, *c, 0, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 8 {
		add(i, strings.Repeat("customer ", 1+i))
	}
	add(8, "flange")
	add(9, "plain")
	embedCards(t, s, unit(1, 0, 0))
	search := func() []KBKey {
		hits, err := s.SearchKBDocuments(ctx, "a", "customer flange", unit(1, 0, 0), 9)
		if err != nil || len(hits) != 9 {
			t.Fatalf("hits %+v %v", hits, err)
		}
		return keys(hits)
	}
	fresh := search()
	for i := range 200 {
		add(100+i, "customer flange")
	}
	embedCards(t, s, unit(1, 0, 0))
	if _, err := s.w.Exec("DELETE FROM kb_documents WHERE rowid > 10"); err != nil {
		t.Fatal(err)
	}
	if got := search(); !reflect.DeepEqual(got, fresh) {
		t.Errorf("deleted files changed the order: %v, was %v", got, fresh)
	}
}

// Whole files are searched by the words themselves: stems match too many files in a large datapack.
func TestDocumentWordsArentStemmed(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	addDoc(t, s, "a", strings.Repeat("0", 64), "f.txt")
	c, err := s.ClaimDocument(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.AddCard(ctx, c.Rowid, Card{Text: "c", Body: "Deployment notes"}); err != nil {
		t.Fatal(err)
	}
	if err = s.AddChunks(ctx, *c, 0, nil, true); err != nil {
		t.Fatal(err)
	}
	embedCards(t, s, unit(1, 0, 0))
	for q, want := range map[string]int{"deployment": 1, "deployments": 0} {
		if hits, err := s.SearchKBDocuments(ctx, "a", q, unit(1, 0, 0), 9); err != nil || len(hits) != want {
			t.Errorf("%q: hits %+v %v, want %d", q, hits, err, want)
		}
	}
}

// A word in most files still ranks one holding it above none, however many files there are.
func TestDocumentWordsInMostFilesCount(t *testing.T) {
	ctx := context.Background()
	s := openMem(t)
	var first KBKey
	for i := range minWeighableRows + 10 {
		d := addDoc(t, s, "a", fmt.Sprintf("%064d", i), "f.txt")
		c, err := s.ClaimDocument(ctx)
		if err != nil {
			t.Fatal(err)
		}
		body := "customer"
		switch i {
		case 0:
			body, first = "customer flange", KBKey{Document: d.Rowid}
		case 1:
			body = "padding flange"
		}
		if err = s.AddCard(ctx, c.Rowid, Card{Text: "c", Body: body}); err != nil {
			t.Fatal(err)
		}
		if err = s.AddChunks(ctx, *c, 0, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	for embedCards(t, s, unit(1, 0, 0)) > 0 {
	}
	hits, err := s.SearchKBDocuments(ctx, "a", "flange customer", unit(1, 0, 0), 3)
	if err != nil || len(hits) != 3 || hits[0].Key != first {
		t.Errorf("hits %+v %v", hits, err)
	}
}

func TestDocumentTerms(t *testing.T) {
	for q, want := range map[string]string{
		"What's the most latency per customer, and the customer's team?":   "most,latency,customer,team",
		"Why don’t we know if Alice’s server isn't up, or can't it start?": "know,alice,server,up,start",
		"O'Brien's 5 s timeout": "o,brien,5,s,timeout",
	} {
		if got := strings.Join(documentTerms(q), ","); got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
}

// A long file is read at its start and around the chunks found, not whole.
func TestKBSourceOfLongFile(t *testing.T) {
	s, ctx := openMem(t), context.Background()
	addDoc(t, s, "a", hashOf('1'), "long.txt")
	d, _ := s.ClaimDocument(ctx)
	texts := make([]string, wholeChunks+100)
	for i := range texts {
		texts[i] = fmt.Sprintf("chunk %d", i)
	}
	if err := s.AddChunks(ctx, *d, 0, chunkTexts(texts...), true); err != nil {
		t.Fatal(err)
	}
	key := KBKey{Document: d.Rowid}
	all, err := s.KBSourceOf(ctx, "a", key, nil)
	if err != nil || len(all.Pieces) != len(texts) {
		t.Fatalf("%d chunks with none found, %v", len(all.Pieces), err)
	}
	src, err := s.KBSourceOf(ctx, "a", key, []int64{all.Pieces[300].Rowid, all.Pieces[310].Rowid})
	if err != nil || len(src.Pieces) != nearChunks+2*nearChunks+11 {
		t.Fatalf("%d chunks around two, %v", len(src.Pieces), err)
	}
	for i, p := range src.Pieces {
		if p.Gap != (i == nearChunks) {
			t.Errorf("chunk %d (%s): gap %v", i, p.Text, p.Gap)
		}
	}
	if got := src.Pieces[nearChunks].Text; got != "chunk 280" {
		t.Errorf("after the gap: %q", got)
	}
}
