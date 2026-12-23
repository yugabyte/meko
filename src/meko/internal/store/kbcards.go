package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode"
)

// KBKey says which file or promoted memory a chunk or card belongs to: one of the two is set. (A
// document id can't: a promoted memory's is its conversation, which others share.)
type KBKey struct {
	Document, Promoted int64
}

// Card is what a file's card row and whole-file keyword entry are made from.
type Card struct {
	Text  string // embedded
	Title string // the title and facts, whose words count more
	Body  string // the file's text
}

// AddCard gives a file that's being indexed, or that was finished without one, its card, to be
// embedded, and indexes its words. A file that has one already keeps it. ErrNotFound when the file
// is gone, or is waiting in the queue or FAILED.
func (s *Store) AddCard(ctx context.Context, document int64, c Card) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var dp string
	err = tx.QueryRowContext(ctx, "SELECT datapack_id FROM kb_documents WHERE rowid = ? AND status IN (?, ?)",
		document, DocProcessing, DocCompleted).Scan(&dp)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err = addCard(ctx, tx, dp, KBKey{Document: document}, c); err != nil {
		return err
	}
	return tx.Commit()
}

// addCard stores a card and its words, and returns its rowid, or 0 when key already has one.
func addCard(ctx context.Context, tx *sql.Tx, datapack string, key KBKey, c Card) (int64, error) {
	id := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: n != 0} }
	res, err := tx.ExecContext(ctx, "INSERT INTO kb_cards(datapack_id, document_rowid, promoted_rowid, text) "+
		"VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", datapack, id(key.Document), id(key.Promoted), c.Text)
	if err != nil {
		return 0, err
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n == 0 {
		return 0, rerr
	}
	rowid, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO kb_docs_fts(rowid, datapack_id, title, body) VALUES (?, ?, ?, ?)",
		rowid, datapack, c.Title, c.Body)
	return rowid, err
}

// embedCard stores a card's vector and marks it embedded.
func embedCard(ctx context.Context, tx *sql.Tx, rowid int64, datapack string, file bool, blob []byte) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO kb_cards_vec(rowid, datapack_id, source, embedding) "+
		"VALUES (?, ?, ?, ?)", rowid, datapack, kbSource(file), blob); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE kb_cards SET embedded = 1 WHERE rowid = ?", rowid)
	return err
}

// PendingKBCards is up to limit cards that have no vector yet, oldest first.
func (s *Store) PendingKBCards(ctx context.Context, limit int) ([]KBChunk, error) {
	return s.pendingKB(ctx, "kb_cards", limit)
}

// PutKBCardVectors stores cards' vectors, and completes the files that were waiting only for theirs.
// A card deleted meanwhile is skipped.
func (s *Store) PutKBCardVectors(ctx context.Context, rowids []int64, vectors [][]float32) error {
	dims, err := s.vectorDims(ctx)
	if err != nil {
		return err
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var docs []int64
	for i, id := range rowids {
		var blob []byte
		if blob, err = vectorBlob(vectors[i], dims); err != nil {
			return err
		}
		var dp string
		var doc sql.NullInt64
		err = tx.QueryRowContext(ctx, "SELECT datapack_id, document_rowid FROM kb_cards WHERE rowid = ? "+
			"AND embedded = 0", id).Scan(&dp, &doc)
		if errors.Is(err, sql.ErrNoRows) { // deleted meanwhile
			continue
		}
		if err != nil {
			return err
		}
		if err = embedCard(ctx, tx, id, dp, doc.Valid, blob); err != nil {
			return err
		}
		if doc.Valid {
			docs = append(docs, doc.Int64)
		}
	}
	if err = completeDocuments(ctx, tx, docs); err != nil {
		return err
	}
	return tx.Commit()
}

// CardlessDocument is the first COMPLETED file after rowid after that has no card (it was indexed
// before cards), or nil when there's none.
func (s *Store) CardlessDocument(ctx context.Context, after int64) (*Document, error) {
	d, err := s.documentWhere(ctx, s.r, "d.rowid > ? AND d.status = ? AND NOT EXISTS "+
		"(SELECT 1 FROM kb_cards k WHERE k.document_rowid = d.rowid) ORDER BY d.rowid LIMIT 1", after, DocCompleted)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return &d, err
}

// KBDocHit is a file or promoted memory found by its card or its words.
type KBDocHit struct {
	Key      KBKey
	Distance float64 // its card's cosine distance from the query
}

// unfinishedRoom is how many times more rows a card or whole-file search takes than it was asked for,
// since those of files still being indexed are dropped after it.
const unfinishedRoom = 4

// finishedCard keeps the cards of COMPLETED files, and promoted memories' that are embedded.
const finishedCard = "JOIN kb_cards k ON k.rowid = hits.rowid AND k.embedded = 1 " +
	"LEFT JOIN kb_documents d ON d.rowid = k.document_rowid WHERE (d.rowid IS NULL OR d.status = '" + DocCompleted + "')"

// SearchKBCards is the datapack's k files and promoted memories whose cards are nearest to query,
// nearest first.
func (s *Store) SearchKBCards(ctx context.Context, datapack string, query []float32, k int) ([]KBDocHit, error) {
	release, err := s.searchSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	dims, err := s.vectorDims(ctx)
	if err != nil {
		return nil, err
	}
	blob, err := vectorBlob(query, dims)
	if err != nil {
		return nil, err
	}
	return s.docHits(ctx, "WITH hits AS MATERIALIZED (SELECT rowid, distance FROM kb_cards_vec "+
		"WHERE embedding MATCH ? AND k = ? AND datapack_id = ?) "+
		"SELECT k.document_rowid, k.promoted_rowid, hits.distance FROM hits "+finishedCard+
		" ORDER BY hits.distance, hits.rowid LIMIT ?", blob, min(max(k, 1)*unfinishedRoom, maxKNN), datapack, k)
}

// titleWeight is how much more a word in a file's title and facts counts than one in its text.
const titleWeight = "2.5"

// SearchKBDocuments is the datapack's k files and promoted memories whose whole text best matches any
// of query's words, best first by BM25, leaving out stop words.
// queryVector is for their distances.
func (s *Store) SearchKBDocuments(ctx context.Context, datapack, query string, queryVector []float32, k int) (
	[]KBDocHit, error) {
	release, err := s.searchSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	dims, err := s.vectorDims(ctx)
	if err != nil {
		return nil, err
	}
	blob, err := vectorBlob(queryVector, dims)
	if err != nil {
		return nil, err
	}
	hits, args, err := s.wordHits(ctx, datapack, documentTerms(query))
	if err != nil || hits == "" {
		return nil, err
	}
	args = append(args, max(k, 1)*unfinishedRoom, blob, k)
	return s.docHits(ctx, "WITH hits AS MATERIALIZED ("+hits+" ORDER BY rank LIMIT ?) "+
		"SELECT k.document_rowid, k.promoted_rowid, "+
		"vec_distance_cosine((SELECT v.embedding FROM kb_cards_vec v WHERE v.rowid = hits.rowid), ?) FROM hits "+
		finishedCard+" ORDER BY hits.rank, hits.rowid LIMIT ?", args...)
}

// wordHits is a query for the rowid and rank (lower is better) of the datapack's files holding any of
// the terms, with its arguments, or "" when none does.
//
// Each term is ranked on its own and scaled from the weight FTS5's bm25() gives it to rarity within the
// datapack. bm25() counts a word over every datapack's files, so a word all of one datapack's files
// share would count as rare because the others don't have it, and it weighs a word in half or more of
// the files at nothing. Files deleted since count in its rarity too (wordRows). That makes a query as
// slow as its common words: about 4 s for 500,000 files, where one query for every term takes 0.7 s but
// ranks a little differently.
func (s *Store) wordHits(ctx context.Context, datapack string, terms []string) (string, []any, error) {
	const ranked = "bm25(kb_docs_fts, 0.0, " + titleWeight + ", 1.0) AS rank FROM kb_docs_fts WHERE kb_docs_fts MATCH ?"
	all, own, err := s.cardCounts(ctx, datapack)
	if err != nil {
		return "", nil, err
	}
	indexed, err := s.wordRows(ctx)
	if err != nil {
		return "", nil, err
	}
	var parts []string
	var args []any
	for _, t := range terms {
		match := kbDocsIndex.query(datapack, []string{t})
		n, err := s.matches(ctx, kbDocsIndex, match)
		if err != nil {
			return "", nil, err
		}
		if n == 0 {
			continue
		}
		everywhere := n
		if own < all {
			if everywhere, err = s.termRows(ctx, kbDocsIndex, t); err != nil {
				return "", nil, err
			}
		}
		parts = append(parts, "SELECT rowid, ? * "+ranked)
		args = append(args, rarity(own, n)/bm25Rarity(indexed, everywhere), match)
	}
	switch len(parts) {
	case 0:
		return "", nil, nil
	case 1: // SQLite would fold a lone part into the GROUP BY, where bm25() can't run
		return parts[0], args, nil
	}
	return "SELECT rowid, sum(rank) AS rank FROM (" + strings.Join(parts, " UNION ALL ") + ") GROUP BY rowid", args, nil
}

// rarity is how much a word that n of rows files hold says about one of them. It's never nothing: a
// word in most files still counts a little.
func rarity(rows, n int) float64 {
	return math.Log(1 + (float64(rows-n)+0.5)/(float64(n)+0.5))
}

// bm25Rarity is how much FTS5's bm25() counts a word that n of rows rows hold.
func bm25Rarity(rows, n int) float64 {
	return max(math.Log((float64(rows-n)+0.5)/(float64(n)+0.5)), 1e-6)
}

// wordRows is how many rows bm25() takes the whole-file index to have, by which it weighs a word. That's
// all it was ever given: deleting one from an index that keeps no text doesn't lower it. FTS5 keeps the
// count first in the record with id 1 of its data table, as a varint.
func (s *Store) wordRows(ctx context.Context) (int, error) {
	var totals []byte
	err := s.r.QueryRowContext(ctx, "SELECT block FROM kb_docs_fts_data WHERE id = 1").Scan(&totals)
	if err != nil {
		return 0, err
	}
	n := 0
	for i, b := range totals {
		if i == 8 { // more than any count takes
			break
		}
		if n = n<<7 | int(b&0x7f); b < 0x80 {
			break
		}
	}
	return n, nil
}

// cardCounts is how many cards there are, and how many are the datapack's.
func (s *Store) cardCounts(ctx context.Context, datapack string) (all, own int, err error) {
	err = s.r.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM kb_cards), "+
		"(SELECT count(*) FROM kb_cards WHERE datapack_id = ?)", datapack).Scan(&all, &own)
	return all, own, err
}

// documentStopWords are the words a search of whole files leaves out: only those that say nothing
// about any file. It's the list the search was measured with, shorter than stopWords.
var documentStopWords = wordSet(`a an the and or of to in on for with by at from is are was were be been
it its this that these those what which who whom whose when where why how does do did can could should
would will shall may might must has have had not no yes if then than as into about over under after
before between during per via vs i we you they he she them our your their my me us any all each other
such only also there here`)

// documentTerms is a query's distinct words for a search of whole files, lowercased, without
// documentStopWords, at most maxTerms.
func documentTerms(query string) []string {
	seen := map[string]bool{}
	var terms []string
	for _, w := range strings.FieldsFunc(withoutContractions(strings.ToLower(query)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if !documentStopWords[w] && !seen[w] && len(terms) < maxTerms {
			seen[w] = true
			terms = append(terms, w)
		}
	}
	return terms
}

// contraction is what an apostrophe leaves behind that says nothing: "don't" and the "'s" of "what's".
// The index splits words at apostrophes, so they'd be looked up as "don", "t" and "s".
var contraction = regexp.MustCompile(`\pL+n['’]t\b|['’](s|d|m|t|ll|re|ve)\b`)

func withoutContractions(s string) string { return contraction.ReplaceAllString(s, " ") }

// KBTermWeights is query's words, without stop words, each with how rare it is among the datapack's
// files: the rarer, the more a passage holding it says.
func (s *Store) KBTermWeights(ctx context.Context, datapack, query string) (map[string]float64, error) {
	release, err := s.searchSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	_, own, err := s.cardCounts(ctx, datapack)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, t := range documentTerms(query) {
		n, err := s.matches(ctx, kbDocsIndex, kbDocsIndex.query(datapack, []string{t}))
		if err != nil {
			return nil, err
		}
		out[t] = rarity(own, n)
	}
	return out, nil
}

// termRows is how many of the index's rows hold a term.
func (s *Store) termRows(ctx context.Context, x ftsIndex, term string) (int, error) {
	return s.matches(ctx, x, x.columns+":"+ftsQuote(term))
}

// matches is how many of the index's rows an FTS5 query matches. Counting with MATCH reads a word
// as the index does.
func (s *Store) matches(ctx context.Context, x ftsIndex, query string) (n int, err error) {
	// G202: fixed names, and the query is bound.
	err = s.r.QueryRowContext(ctx, "SELECT count(*) FROM "+x.table+" WHERE "+x.table+" MATCH ?", //nolint:gosec
		query).Scan(&n)
	return n, err
}

func (s *Store) docHits(ctx context.Context, q string, args ...any) ([]KBDocHit, error) {
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KBDocHit
	for rows.Next() {
		var h KBDocHit
		var doc, promoted sql.NullInt64
		if err := rows.Scan(&doc, &promoted, &h.Distance); err != nil {
			return nil, err
		}
		h.Key = KBKey{Document: doc.Int64, Promoted: promoted.Int64}
		out = append(out, h)
	}
	return out, rows.Err()
}

// KBPiece is one chunk of a file or promoted memory, for putting its text back together.
type KBPiece struct {
	Rowid int64
	ID    string
	Text  string
	// Prefix and Overlap are ChunkText's; -1 when the chunk was indexed before they were kept.
	Prefix, Overlap int
	// Gap says chunks between the one before and this were left out.
	Gap bool
}

// How much of a file KBSourceOf reads, in chunks: one of more than wholeChunks is read around the
// chunks a search found, or without any, up to mostChunks from its start. A file can hold 50 MiB.
const (
	wholeChunks = 500
	mostChunks  = 5000
	nearChunks  = 20 // either side of a chunk found, and at the file's start: over twice what a result shows
)

// KBSource is a file or promoted memory with its chunks, in order.
type KBSource struct {
	DocumentID string // as KBHit's
	Filename   string // "" for a promoted memory
	Metadata   map[string]any
	Pieces     []KBPiece
}

// KBSourceOf is the datapack's file or promoted memory with its chunks, or ErrNotFound when it has
// none (it was deleted meanwhile). Of a long file it's the start and the chunks around near, the rowids
// of those a search found.
func (s *Store) KBSourceOf(ctx context.Context, datapack string, key KBKey, near []int64) (KBSource, error) {
	release, err := s.searchSlot(ctx)
	if err != nil {
		return KBSource{}, err
	}
	defer release()
	where, id := "c.document_rowid = ?", key.Document
	if key.Promoted != 0 {
		where, id = "c.promoted_rowid = ?", key.Promoted
	}
	args := []any{id, datapack}
	var chunks int
	if err = s.r.QueryRowContext(ctx, "SELECT count(*) FROM kb_chunks c WHERE "+where, id).Scan(&chunks); err != nil {
		return KBSource{}, err
	}
	if chunks > wholeChunks {
		found, merr := json.Marshal(near)
		if merr != nil {
			return KBSource{}, merr
		}
		start := nearChunks
		if len(near) == 0 {
			start = mostChunks
		}
		where += " AND c.chunk_index < ?"
		args = []any{id, start}
		if len(near) > 0 {
			where = strings.Replace(where, "c.chunk_index < ?", "(c.chunk_index < ? OR EXISTS (SELECT 1 FROM "+
				"kb_chunks f WHERE f.rowid IN (SELECT value FROM json_each(?)) AND "+
				"c.chunk_index BETWEEN f.chunk_index - ? AND f.chunk_index + ?))", 1)
			args = append(args, string(found), nearChunks, nearChunks)
		}
		args = append(args, datapack)
	}
	// G202: where is made of fixed conditions, and every value is bound.
	rows, err := s.r.QueryContext(ctx, "SELECT c.rowid, c.id, c.text, COALESCE(c.prefix_bytes, -1), "+ //nolint:gosec
		"COALESCE(c.overlap_bytes, -1), c.chunk_index, "+
		"COALESCE(d.id, p.conversation_id, ''), COALESCE(d.filename, ''), c.metadata FROM kb_chunks c"+kbHitJoins+
		" WHERE "+where+" AND c.datapack_id = ? ORDER BY c.chunk_index, c.rowid", args...)
	if err != nil {
		return KBSource{}, err
	}
	defer rows.Close()
	var out KBSource
	var meta string
	last := -1
	for rows.Next() {
		var p KBPiece
		var index int
		if err = rows.Scan(&p.Rowid, &p.ID, &p.Text, &p.Prefix, &p.Overlap, &index, &out.DocumentID, &out.Filename,
			&meta); err != nil {
			return KBSource{}, err
		}
		p.Gap, last = index > last+1 && last >= 0, index
		out.Pieces = append(out.Pieces, p)
	}
	if err = rows.Err(); err != nil {
		return KBSource{}, err
	}
	if len(out.Pieces) == 0 {
		return KBSource{}, ErrNotFound
	}
	return out, json.Unmarshal([]byte(meta), &out.Metadata)
}

// ftsIndex is a keyword index of the knowledge base: its FTS5 table, the columns a query's words are
// looked for in, and the count of its rows.
type ftsIndex struct {
	table, columns, count string
}

var (
	kbChunksIndex = ftsIndex{"kb_chunks_fts", "text", "SELECT count(*) FROM kb_chunks WHERE embedded = 1"}
	kbDocsIndex   = ftsIndex{"kb_docs_fts", "{title body}", "SELECT count(*) FROM kb_cards"}
)

// query is an FTS5 query for any of the terms within the datapack, each term quoted.
func (x ftsIndex) query(datapack string, terms []string) string {
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = ftsQuote(t)
	}
	return "datapack_id:" + ftsQuote(datapack) + " AND " + x.columns + ":(" + strings.Join(quoted, " OR ") + ")"
}

func kbSource(file bool) string {
	if file {
		return "file"
	}
	return "memory"
}
