package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yugabyte/meko/src/meko/internal/contextengine"
	"github.com/yugabyte/meko/src/meko/internal/store"
)

// The cases knowledge-base search has to hold in, each checked end to end: every type of file, short and
// long, with a fact at its start, middle and end; little room left; files being indexed, deleted and
// left by a stopped server; memories alone; damaged files; and the context engine down.

// caseFile is a file of a type with n paragraphs, holding fact in the one at place.
func caseFile(ext, fact string, n, place int) []byte {
	var b strings.Builder
	paras := make([]string, n)
	for i := range paras {
		paras[i] = fmt.Sprintf("Paragraph %d tells of ordinary things in %s, at some length but with nothing new.", i, ext)
	}
	paras[place] = fact
	switch ext {
	case ".md":
		b.WriteString("# Field notes\n\n")
		for i, p := range paras {
			if i%5 == 0 {
				fmt.Fprintf(&b, "## Part %d\n\n", i/5)
			}
			b.WriteString(p + "\n\n")
		}
	case ".html":
		b.WriteString("<html><body><h1>Field notes</h1>")
		for _, p := range paras {
			b.WriteString("<p>" + p + "</p>\n")
		}
		b.WriteString("</body></html>")
	case ".json":
		body, _ := json.Marshal(strings.Join(paras, "\n\n"))
		fmt.Fprintf(&b, `{"title": "Field notes", "source": "Example Wire", "body": %s}`, body)
	case ".xml":
		b.WriteString("<notes>\n<title>Field notes</title>\n")
		for _, p := range paras {
			b.WriteString("<p>" + p + "</p>\n")
		}
		b.WriteString("</notes>\n")
	case ".csv":
		b.WriteString("id,note\n")
		for i, p := range paras {
			fmt.Fprintf(&b, "%d,\"%s\"\n", i, p)
		}
	default:
		b.WriteString("Field notes\n\n" + strings.Join(paras, "\n\n") + "\n")
	}
	return []byte(b.String())
}

func TestEveryTypeAndLength(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	type want struct{ name, id, key, fact string }
	var wants []want
	n := 0
	for _, ext := range []string{".txt", ".md", ".html", ".json", ".xml", ".csv"} {
		for size, paras := range map[string]int{"short": 8, "long": 300, "very long": 6000} {
			for at, place := range map[string]int{"start": 0, "middle": paras / 2, "end": paras - 1} {
				id := fmt.Sprintf("qzx%dq", n)
				n++
				fact := fmt.Sprintf("The heron %s nests beside the weir at Marlow.", id)
				offer := h.upload(fmt.Sprintf("notes%d%s", n, ext), caseFile(ext, fact, paras, place))
				wants = append(wants, want{size + " " + ext + ", its " + at, id, offer.Key, fact})
			}
		}
	}
	h.index()
	for _, w := range wants {
		doc := h.status(w.key).Document
		if doc.Status != store.DocCompleted {
			t.Errorf("%s: %+v", w.name, doc)
			continue
		}
		res, err := h.svc.SearchKnowledge(ctx, h.dp, "where does heron "+w.id+" nest", 10)
		if err != nil || len(res) == 0 {
			t.Errorf("%s: %d results %v", w.name, len(res), err)
			continue
		}
		all := 0
		for _, r := range res {
			c := utf8.RuneCountInString(r.ChunkText)
			if all += c; c > passageChars {
				t.Errorf("%s: a result of %d characters", w.name, c)
			}
		}
		if all > KnowledgeChars {
			t.Errorf("%s: %d characters in all", w.name, all)
		}
		if res[0].DocumentID != doc.ID || !strings.Contains(res[0].ChunkText, w.fact) {
			t.Errorf("%s: the right file first: %v; its fact isn't in the text: %.80q", w.name,
				res[0].DocumentID == doc.ID, res[0].ChunkText)
		}
	}
}

// However little room is left, a long file's text holds the start of what the search found best, and
// stays within the room.
func TestLittleRoom(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // the same cases each run
	for round := range 3000 {
		var b strings.Builder
		b.WriteString("id,name,what was found\n")
		for b.Len() < 20000 {
			if rnd.IntN(4) == 0 {
				b.WriteString(`7,"two` + "\n" + `lines, ""quoted""",` + strings.Repeat("w", rnd.IntN(2500)) + "\n")
			} else {
				b.WriteString(strings.Repeat("v", 1+rnd.IntN(90)) + "\n")
			}
		}
		text := []rune(b.String())
		hits := make([]span, 1+rnd.IntN(6))
		for i := range hits {
			from := rnd.IntN(len(text) - 1100)
			hits[i] = span{from, from + 1 + rnd.IntN(1000)}
			copy(text[from:], []rune(fmt.Sprintf("H%dH", i)))
		}
		copy(text[hits[0].from:], []rune("BEST")) // no other hit's mark is over it
		size := passageLeast + 1 + rnd.IntN(passageChars-passageLeast)
		for name, f := range map[string]func([]rune, []span, int) string{
			"all": aroundAll, "one": aroundOne, "rows": aroundRows} {
			got := f(text, hits, size)
			if c := utf8.RuneCountInString(got); c > size {
				t.Fatalf("round %d, %s: %d characters of %d", round, name, c, size)
			}
			if name == "one" && hits[0].to-hits[0].from > size-passageHead-20 {
				continue // centered on it, so cut at both ends
			}
			if !strings.Contains(got, "BEST") {
				t.Fatalf("round %d, %s, %d characters: the best passage is missing", round, name, size)
			}
		}
	}
}

// A row far down a large table comes back with the column names, though the table's first chunk, the
// only one that has them, matches the question best, and every row that comes back is whole.
func TestRowOfLargeTable(t *testing.T) {
	const wide = 40 // columns, whose names take more than passageHead characters
	header := "machine,fault code recorded for machine,\"what happened, and when\""
	for i := range wide {
		header += fmt.Sprintf(",a column name %d", i)
	}
	rows := make([]string, 1500)
	for i := range rows {
		rows[i] = fmt.Sprintf("MC%d,E%d,\"It \"\"stalled\"\", then:\nstarted,again\"%s", 1000+i, 100000+i,
			strings.Repeat(",5", wide))
	}
	h := newHarness(t, hashEmbedder)
	h.upload("machines.csv", []byte(header+"\n"+strings.Join(rows, "\n")+"\n"))
	h.index()
	res, err := h.svc.SearchKnowledge(context.Background(), h.dp, "fault code recorded for machine MC2200", 10)
	if err != nil || len(res) != 1 {
		t.Fatal(len(res), err)
	}
	got := res[0].ChunkText
	if !strings.HasPrefix(got, header+"\n") || !strings.Contains(got, rows[1200]) || !strings.Contains(got, gap) ||
		utf8.RuneCountInString(got) > passageChars {
		t.Errorf("%d characters without the column names or the row: %.200q", len(got), got)
	}
	for _, part := range strings.Split(got, gap) {
		rest := strings.TrimPrefix(part, header)
		for _, r := range rows {
			rest = strings.Replace(rest, r, "", 1)
		}
		if strings.TrimSpace(rest) != "" {
			t.Errorf("a cut row: %.200q", strings.TrimSpace(rest))
		}
	}
}

// Chunks of a table indexed before their overlap was kept join on the rows they repeat, not on a value
// that happens to end one row and start the next.
func TestRebuildOldTable(t *testing.T) {
	old := func(texts ...string) (ps []store.KBPiece) {
		for _, s := range texts {
			ps = append(ps, store.KBPiece{Text: s, Prefix: -1, Overlap: -1})
		}
		return ps
	}
	long := strings.Repeat("a long cell of words ", 5)
	for _, c := range []struct {
		pieces []store.KBPiece
		want   string
	}{
		{old("d,e\nAlice,2024-01-05", "2024-01-05,Bob"), "d,e\nAlice,2024-01-05\n2024-01-05,Bob"},
		{old("d,e\n2024-01-05,Al", "2024-01-05,Al\n2024-01-06,Bo"), "d,e\n2024-01-05,Al\n2024-01-06,Bo"},
		{old("start of it "+long, long+"and its end"), "start of it " + long + "and its end"},
	} {
		if got := string(rebuild("t.csv", c.pieces).text); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestRowEdges(t *testing.T) {
	for text, want := range map[string]int{
		"a,b\n1,2\n":                      2,
		"a,b\n1,2":                        2,
		"a,b\n1,\"x\ny\"\n2,3\n":          3,
		"a,b\n1,\"x\"\"\ny\"\n2,3\n":      3,
		"a,b\n1,5\" pipe\n2,6\" pipe\n":   3, // a quote inside a cell is only a character
		"a,b\n1,\"never closed\n2,3\n":    3,
		"a\n\"cut" + gap + "off\"\nb,c\n": 5, // text was left out: the quote's other half isn't its own
	} {
		if rows, _ := rowEdges([]rune(text)); len(rows)-1 != want {
			t.Errorf("%q has %d rows, want %d", text, len(rows)-1, want)
		}
	}
}

// A new file is searchable before the files indexed earlier all have their cards, and its own search
// words find the old ones meanwhile.
func TestNewFileGoesFirst(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	const old = 6 * embedBatch
	for i := range old {
		h.upload(fmt.Sprintf("f%d.txt", i), fmt.Appendf(nil, "Note %d\n\nThe heron %d nests.\n", i, i))
	}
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
	step := func() int { // the indexer always gets there before the embedder's next batch
		t.Helper()
		if err = h.svc.IndexQueued(ctx); err != nil {
			t.Fatal(err)
		}
		if err = h.svc.AddMissingCards(ctx); err != nil {
			t.Fatal(err)
		}
		n, serr := h.svc.embedKnowledgeBatch(ctx)
		if serr != nil {
			t.Fatal(serr)
		}
		return n
	}
	step()
	offer := h.upload("new.txt", []byte("New\n\nThe otter sleeps.\n"))
	steps := 0
	for ; h.status(offer.Key).Document.Status != store.DocCompleted; steps++ {
		if steps > old {
			t.Fatal("the new file is never done")
		}
		step()
	}
	if steps > maxWaitingCards/embedBatch+2 {
		t.Errorf("the new file waited for %d batches", steps)
	}
	if h.svc.cardsDone.Load() {
		t.Error("the old files all had their cards first")
	}
	if res, serr := h.svc.SearchKnowledge(ctx, h.dp, "heron 300", 10); serr != nil || len(res) == 0 {
		t.Errorf("the old files meanwhile: %+v %v", res, serr)
	}
	for !h.svc.cardsDone.Load() || step() > 0 { // and the old ones get theirs after it
		if steps++; steps > old {
			t.Fatal("the old files' cards are never done")
		}
		step()
	}
}

// While a file is indexed, or was left half done by a stopped server, search still finds the others; the
// next start indexes it once.
func TestSearchWhileIndexing(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	h.upload("done.txt", []byte("Done\n\nThe heron nests by the weir.\n"))
	h.index()
	offer := h.upload("half.txt", caseFile(".txt", "The heron nests in the unfinished file.", 300, 0))
	d, err := h.st.ClaimDocument(ctx)
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if err = h.st.AddCard(ctx, d.Rowid, store.Card{Text: "heron", Title: "heron", Body: "heron unfinished"}); err != nil {
		t.Fatal(err)
	}
	if err = h.st.AddChunks(ctx, *d, 0, []store.ChunkText{{Text: "The heron nests in the unfinished file."}},
		false); err != nil {
		t.Fatal(err)
	}
	if err = h.svc.EmbedPending(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.SearchKnowledge(ctx, h.dp, "where does the heron nest by the weir", 10)
	if err != nil || len(res) == 0 || res[0].DocumentID == d.ID {
		t.Errorf("while a file is indexed: %+v %v", res, err)
	}
	if n, rerr := h.svc.RequeueInterrupted(ctx); rerr != nil || n != 1 {
		t.Fatal(n, rerr)
	}
	h.index()
	if st := h.status(offer.Key).Document; st.Status != store.DocCompleted || st.ChunksProcessed != *st.ChunksTotal {
		t.Errorf("after a restart: %+v", st)
	}
	res, err = h.svc.SearchKnowledge(ctx, h.dp, "heron unfinished", 10)
	if err != nil || len(res) != 2 || strings.Count(res[0].ChunkText, "unfinished file") != 1 {
		t.Errorf("after a restart: %d results %v", len(res), err)
	}
}

// A datapack with promoted memories and no files answers from them, and an empty one with nothing.
func TestOnlyMemories(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	if res, err := h.svc.SearchKnowledge(ctx, h.dp, "migrations", 10); err != nil || len(res) != 0 {
		t.Fatalf("an empty datapack: %+v %v", res, err)
	}
	ids := make([]string, 0, 9)
	for i := range 9 {
		m, err := h.svc.AddMemory(ctx, AddMemory{DatapackID: h.dp, AgentID: "a", ConversationID: "c",
			Text: fmt.Sprintf("Migration gotcha %d: check step %d first.", i, i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m[0].ID)
	}
	if _, err := h.svc.PromoteMemories(ctx, h.dp, "a", ids); err != nil {
		t.Fatal(err)
	}
	h.index()
	res, err := h.svc.SearchKnowledge(ctx, h.dp, "migration gotcha", 10)
	if err != nil || len(res) != maxMemories {
		t.Errorf("%d memories %v", len(res), err)
	}
}

// A damaged file fails or is read as far as it goes; the files after it are indexed and found.
func TestDamagedFilesStopNothing(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	deep := strings.Repeat("[", 100000)
	files := map[string]string{
		"cut.pdf":   "%PDF-1.7\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\nxref\n0 1\ntrailer\n<<",
		"deep.json": deep, "cut.json": `{"title": "Cut", "body": "it stops he`, "deep.xml": strings.Repeat("<a>", 100000),
		"cut.xml": "<a><b>it stops", "quote.csv": "a,b\n\"" + strings.Repeat("x,\n", 50000), "blank.txt": " \n\n ",
		"tags.html": strings.Repeat("<div>", 50000) + "x", "line.txt": strings.Repeat("x", 300000),
		"quote.md": strings.Repeat("> ", 20000) + "x",
	}
	keys := make([]string, 0, len(files))
	for name, data := range files {
		keys = append(keys, h.upload(name, []byte(data)).Key)
	}
	good := h.upload("good.txt", []byte("Good\n\nThe heron nests by the weir.\n"))
	h.index()
	for _, k := range keys {
		if d := h.status(k).Document; d.Status != store.DocCompleted && d.Status != store.DocFailed {
			t.Errorf("%s is %s", d.Filename, d.Status)
		}
	}
	res, err := h.svc.SearchKnowledge(ctx, h.dp, "where does the heron nest", 10)
	if err != nil || len(res) == 0 || res[0].DocumentID != h.status(good.Key).Document.ID {
		t.Errorf("the good file: %+v %v", res, err)
	}
}

// With the context engine down a search says so, and works again once it's back.
func TestSearchWithoutTheEngine(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	h.upload("a.txt", []byte("A\n\nThe heron nests by the weir.\n"))
	h.index()
	h.stopContextEngine()
	if res, err := h.svc.SearchKnowledge(ctx, h.dp, "heron", 10); err == nil {
		t.Errorf("no error with the engine down: %+v", res)
	}
	h.startContextEngine()
	if res, err := h.svc.SearchKnowledge(ctx, h.dp, "heron", 10); err != nil || len(res) != 1 {
		t.Errorf("once it's back: %+v %v", res, err)
	}
}

// With the reranker down a search still finds its files, in the order the searches gave them.
func TestSearchWithoutTheReranker(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, hashEmbedder)
	good := h.upload("a.txt", []byte("A\n\nThe heron nests by the weir.\n"))
	h.upload("b.txt", []byte("B\n\nThe otter sleeps under the bridge.\n"))
	long := h.upload("c.txt", caseFile(".txt", "The kingfisher dives at noon.", 300, 150))
	h.index()
	// The engine, but for reranking.
	sock := filepath.Join(filepath.Dir(h.l.ContextEngineSock), "no-rerank.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	to := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "engine"})
	to.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", h.l.ContextEngineSock)
	}}
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/rerank") {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			to.ServeHTTP(w, r)
		})}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()
	h.svc.eng = contextengine.NewClient(sock, h.token)
	for q, want := range map[string]struct{ key, text string }{
		"where does the heron nest":     {good.Key, "nests by the weir"},
		"when does the kingfisher dive": {long.Key, "kingfisher dives at noon"},
	} {
		res, err := h.svc.SearchKnowledge(ctx, h.dp, q, 10)
		if err != nil || len(res) == 0 || res[0].RerankScore != nil ||
			res[0].DocumentID != h.status(want.key).Document.ID || !strings.Contains(res[0].ChunkText, want.text) {
			t.Errorf("%s: %+v %v", q, res, err)
		}
	}
}
