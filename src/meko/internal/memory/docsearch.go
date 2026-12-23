package memory

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"

	"github.com/yugabyte/meko/src/meko/internal/contextengine"
	"github.com/yugabyte/meko/src/meko/internal/store"
)

// Search by document (docs/knowledge.md) ranks files and promoted memories by three
// views of each: its chunks, its card, and the words of its whole text. The numbers are the ones it
// was measured with; they work together, so change none without measuring again.
const (
	chunkVectors  = 200 // how deep the chunk searches go
	chunkKeywords = 100
	docPool       = 50 // files and memories taken from the card search, and from the whole-file one

	maxFiles    = 8 // results: files, and the promoted memories ranked among them
	maxMemories = 5

	// The candidates that choose the files: from each chunk search, few per file, for variety.
	widePool, widePerDoc, wideReranked = 36, 3, 56
	wideRerank                         = 0.70 // the reranker's share of a chunk's score, the merged order's the rest
	// The candidates that choose the passages of a long file: from each chunk search, as they come.
	deepPool   = 20
	deepRerank = 0.55

	blendK      = 20   // the rank constant of that blend
	siblingPart = 0.20 // how much a file's second and third chunks add to its best one's score
)

// KnowledgeChars is how many characters of files and promoted memories a search returns in all,
// knowledgebase_search's and context_search's alike.
const KnowledgeChars = 40000

// rankedDoc is a file or promoted memory with its candidate chunks, best first.
type rankedDoc struct {
	key   store.KBKey
	hits  []KBResult
	score float64
}

// searchDocuments is a datapack's files and promoted memories that best answer query: memories first,
// then at most limit files, each with as much of its text as fits in chars overall. With within set,
// only those context_search keeps at that distance.
func (s *Service) searchDocuments(ctx context.Context, datapack, query string, vec []float32, limit, chars int,
	within float64) ([]KBResult, error) {
	var semantic, keyword []store.KBHit
	var cards, words []store.KBDocHit
	if err := together(
		func() (err error) { semantic, err = s.st.SearchKBVectors(ctx, datapack, vec, chunkVectors); return },
		func() (err error) {
			keyword, err = s.st.SearchKBKeywords(ctx, datapack, query, vec, chunkKeywords)
			return
		},
		func() (err error) { cards, err = s.st.SearchKBCards(ctx, datapack, vec, docPool); return },
		func() (err error) { words, err = s.st.SearchKBDocuments(ctx, datapack, query, vec, docPool); return },
	); err != nil {
		return nil, err
	}
	wide := fuse(perDoc(semantic, widePool, widePerDoc), perDoc(keyword, widePool, widePerDoc))
	wide = wide[:min(len(wide), wideReranked)]
	deep := fuse(semantic[:min(len(semantic), deepPool)], keyword[:min(len(keyword), deepPool)])
	if err := s.rerankAll(ctx, query, wide, deep); err != nil {
		return nil, err
	}
	byChunks, byDeep := rankDocs(wide, wideRerank), rankDocs(deep, deepRerank)

	found := map[store.KBKey]*docFind{}
	at := func(k store.KBKey) *docFind {
		if found[k] == nil {
			found[k] = &docFind{key: k}
		}
		return found[k]
	}
	orders := make([][]store.KBKey, 3)
	files := 0
	for _, d := range byDeep {
		f := at(d.key)
		f.deep, f.hits = d.hits, d.hits
		if d.key.Document != 0 {
			files++
			f.deepBest = files <= maxFiles
		}
	}
	for _, d := range byChunks {
		at(d.key).hits = d.hits
		orders[0] = append(orders[0], d.key)
	}
	for _, c := range cards {
		at(c.Key).card, orders[1] = &c.Distance, append(orders[1], c.Key)
	}
	for _, w := range words {
		f := at(w.Key)
		f.word, orders[2] = true, append(orders[2], w.Key)
		if f.card == nil {
			f.card = &w.Distance
		} else {
			f.both = true
		}
	}
	ranking, first := mergeRanks(orders), bestFile(wide, deep)
	if within > 0 { // before choosing, so an irrelevant file takes no other's place
		ranking, first = onlyRelevant(ranking, first, func(k store.KBKey) bool { return found[k].relevant(within) })
	}
	var chosen []*docFind
	for _, k := range choose(ranking, first, min(max(limit, 1), maxFiles)) {
		chosen = append(chosen, found[k])
	}
	return s.passages(ctx, datapack, query, chosen, chars)
}

// docFind is how a search found a file or promoted memory.
type docFind struct {
	key      store.KBKey
	hits     []KBResult // its ranked chunks, best first
	deep     []KBResult // those among the deep candidates
	deepBest bool       // it's among the best files by them
	card     *float64   // its card's distance, when its card or its words found it
	word     bool       // its words did
	both     bool       // and its card
}

// relevant says whether context_search keeps it: its nearest chunk or card is within the distance, or
// a reranked chunk of it holds the query's words (see keptKB).
func (f *docFind) relevant(within float64) bool {
	if f.card != nil && *f.card <= within {
		return true
	}
	return len(keptKB(f.hits, within)) > 0 || len(keptKB(f.deep, within)) > 0
}

// allHits is f's ranked chunks from both lists, each once, the deep ones first.
func (f *docFind) allHits() []KBResult {
	all := slices.Clone(f.deep)
	for _, h := range f.hits {
		if !slices.ContainsFunc(all, func(d KBResult) bool { return d.rowid == h.rowid }) {
			all = append(all, h)
		}
	}
	return all
}

// result is f's result, but for its text: its best chunk's, or without one its card's.
func (f *docFind) result(src store.KBSource) KBResult {
	if len(f.hits) > 0 {
		return f.hits[0]
	}
	r := KBResult{ID: src.Pieces[0].ID, DocumentID: src.DocumentID, MetadataFilters: src.Metadata, MatchType: "semantic"}
	if f.card != nil {
		r.Distance = *f.card
	}
	switch {
	case f.both:
		r.MatchType = "hybrid"
	case f.word:
		r.MatchType = "keyword"
	}
	return r
}

// passages gives each file and memory its text, in order, until chars run out. Memories come first, so
// beside files they get at most half of it.
func (s *Service) passages(ctx context.Context, datapack, query string, docs []*docFind, chars int) (
	[]KBResult, error) {
	out := []KBResult{}
	var terms map[string]float64
	forMemories := chars
	if len(docs) > 0 && docs[len(docs)-1].key.Promoted == 0 {
		forMemories = chars / 2
	}
	for _, f := range docs {
		if chars <= passageLeast {
			break
		}
		room := chars
		if f.key.Promoted != 0 {
			if room = min(room, forMemories); room <= passageLeast {
				continue
			}
		}
		var near []int64
		for _, h := range f.allHits() {
			near = append(near, h.rowid)
		}
		src, err := s.st.KBSourceOf(ctx, datapack, f.key, near)
		if errors.Is(err, store.ErrNotFound) {
			continue // deleted meanwhile
		}
		if err != nil {
			return nil, err
		}
		r, doc, size := f.result(src), rebuild(src.Pieces), min(passageChars, room)
		spans := func(hits []KBResult) []span {
			at := map[int64]span{}
			for i, p := range src.Pieces {
				at[p.Rowid] = doc.at[i]
			}
			var ss []span
			for _, h := range hits {
				if sp, ok := at[h.rowid]; ok {
					ss = append(ss, sp)
				}
			}
			return ss
		}
		// A file of records (a table, a JSON list) can hold the one asked for anywhere, and its first chunk
		// often scores best, as only that has a table's column names: one passage around it would leave the
		// record out.
		hits, end, all := f.hits, recordEnd(src.Filename, doc.text), aroundAll
		if end != "" {
			hits = f.allHits()
			all = func(text []rune, hits []span, size int) string { return aroundRecords(text, hits, size, end) }
		}
		switch {
		case len(doc.text) <= size:
			r.ChunkText = string(doc.text)
		case f.deepBest && end == "":
			r.ChunkText = aroundOne(doc.text, spans(f.deep), size)
		case len(hits) > 0:
			r.ChunkText = all(doc.text, spans(hits), size)
		default:
			if terms == nil {
				if terms, err = s.st.KBTermWeights(ctx, datapack, query); err != nil {
					return nil, err
				}
			}
			best := densest(doc.text, terms)
			for i, at := range doc.at { // its chunk is the first the passage reaches into
				if at.to > best.from {
					r.ID = src.Pieces[i].ID
					break
				}
			}
			r.ChunkText = all(doc.text, []span{best}, size)
		}
		used := len([]rune(r.ChunkText))
		chars -= used
		if f.key.Promoted != 0 {
			forMemories -= used
		}
		out = append(out, r)
	}
	return out, nil
}

// together runs fs at the same time and returns the first error.
func together(fs ...func() error) error {
	errs := make([]error, len(fs))
	var wg sync.WaitGroup
	for i, f := range fs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = f()
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// perDoc is the first pool of hits with at most limit of any one file or memory.
func perDoc(hits []store.KBHit, pool, limit int) []store.KBHit {
	var out []store.KBHit
	n := map[store.KBKey]int{}
	for _, h := range hits {
		if len(out) == pool {
			break
		}
		if n[h.Key]++; n[h.Key] <= limit {
			out = append(out, h)
		}
	}
	return out
}

// rerankAll scores every chunk of the lists against query, each once. When the reranker can't run,
// they're left without scores.
func (s *Service) rerankAll(ctx context.Context, query string, lists ...[]KBResult) error {
	at := map[int64]int{}
	var texts []string
	for _, l := range lists {
		for _, c := range l {
			if _, ok := at[c.rowid]; !ok && len(texts) < contextengine.MaxRerank {
				at[c.rowid] = len(texts)
				texts = append(texts, c.ChunkText)
			}
		}
	}
	if len(texts) == 0 {
		return nil
	}
	scores, err := s.rerank(ctx, query, texts)
	if err != nil || scores == nil {
		return err
	}
	for _, l := range lists {
		for i := range l {
			if j, ok := at[l[i].rowid]; ok {
				l[i].RerankScore = &scores[j]
			}
		}
	}
	return nil
}

// rankDocs groups candidate chunks, in merged order, by file or memory, best first. A chunk's score
// blends its places in the merged order and in the reranked one, whose share is rerank; a file's is its
// best chunk's plus a little for its second and third. Without rerank scores the merged order stands.
func rankDocs(cands []KBResult, rerank float64) []rankedDoc {
	score := func(r KBResult) float64 {
		if r.RerankScore == nil {
			return -1
		}
		return *r.RerankScore
	}
	byRerank := make([]int, len(cands))
	for i := range byRerank {
		byRerank[i] = i
	}
	sort.SliceStable(byRerank, func(i, j int) bool { return score(cands[byRerank[i]]) > score(cands[byRerank[j]]) })
	blended := make([]float64, len(cands))
	order := make([]int, len(cands))
	for place, i := range byRerank {
		blended[i] = (1-rerank)/float64(blendK+i+1) + rerank/float64(blendK+place+1)
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return blended[order[i]] > blended[order[j]] })
	at := map[store.KBKey]int{}
	var docs []rankedDoc
	for _, i := range order {
		c := cands[i]
		d, ok := at[c.key]
		if !ok {
			d, at[c.key] = len(docs), len(docs)
			docs = append(docs, rankedDoc{key: c.key})
		}
		switch len(docs[d].hits) {
		case 0:
			docs[d].score = blended[i]
		case 1, 2:
			docs[d].score += siblingPart * blended[i]
		}
		docs[d].hits = append(docs[d].hits, c)
	}
	sort.SliceStable(docs, func(i, j int) bool {
		if docs[i].score != docs[j].score {
			return docs[i].score > docs[j].score
		}
		return score(docs[i].hits[0]) > score(docs[j].hits[0])
	})
	return docs
}

// mergeRanks merges rankings by reciprocal-rank fusion, all counting the same. Ties keep the order
// they were first seen in.
func mergeRanks(orders [][]store.KBKey) []store.KBKey {
	score := map[store.KBKey]float64{}
	var out []store.KBKey
	for _, o := range orders {
		for i, k := range o {
			if _, ok := score[k]; !ok {
				out = append(out, k)
			}
			score[k] += 1 / float64(rrfK+i+1)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return score[out[i]] > score[out[j]] })
	return out
}

// bestFile is the file with the chunk the reranker scored highest; none without rerank scores.
func bestFile(lists ...[]KBResult) store.KBKey {
	var best store.KBKey
	top := -1.0
	for _, l := range lists {
		for _, r := range l {
			if r.key.Document != 0 && r.RerankScore != nil && *r.RerankScore > top {
				best, top = r.key, *r.RerankScore
			}
		}
	}
	return best
}

// onlyRelevant is a ranking without what isn't relevant, and first, or none when it isn't.
func onlyRelevant(ranking []store.KBKey, first store.KBKey, relevant func(store.KBKey) bool) (
	[]store.KBKey, store.KBKey) {
	if first.Document != 0 && !relevant(first) {
		first = store.KBKey{}
	}
	return slices.DeleteFunc(ranking, func(k store.KBKey) bool { return !relevant(k) }), first
}

// choose goes down a ranking until it has files files, and returns the promoted memories it passed, at
// most maxMemories, then those files: a memory takes no file's place, and none ranked below the last
// file comes back. first, if there is one, leads the files whatever its rank, in the last one's place
// when it wasn't among them: a file can answer best by a chunk and still be low by its card and words.
func choose(ranking []store.KBKey, first store.KBKey, files int) []store.KBKey {
	var ms, fs []store.KBKey
	for _, k := range ranking {
		if len(fs) == files {
			break
		}
		if k.Promoted == 0 {
			fs = append(fs, k)
		} else if len(ms) < maxMemories {
			ms = append(ms, k)
		}
	}
	if first.Document != 0 {
		fs = slices.DeleteFunc(fs, func(k store.KBKey) bool { return k == first })
		fs = append([]store.KBKey{first}, fs[:min(len(fs), files-1)]...)
	}
	return append(ms, fs...)
}
