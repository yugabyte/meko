package memory

import (
	"context"
	"math"
	"sort"
	"strings"
)

// Parent-document expansion, the A2e arm of the MEKO-1493 ablations, after Meko Cloud's
// hybrid_rrf_rerank_expand8 (yugabyte/meko-mcp-server PR 494): the reranker's order is blended with
// the fused order, the best documents are picked from the blended chunks, and each comes back as one
// result holding its whole text, put back together from its chunks. Cloud works out the chunks'
// order from their overlaps; here it's stored (chunk_index).
const (
	blendRRF    = 0.45 // the fused order's share of a chunk's blended score
	blendRerank = 0.55 // the reranker's
	blendK      = 20   // the rank constant of the blend
	siblingPart = 0.20 // how much a document's second and third chunks add to its best one's score
	expandDocs  = 8    // the most documents returned
	expandChars = 8000 // the most characters of one document
	expandHead  = 350  // how much of a longer document's start is kept above its window
	probeChars  = 80   // how much of a chunk finds it in the stitched text
	minOverlap  = 8    // the shortest repeated text two chunks are joined on
	maxOverlap  = 350  // the longest looked for
)

// SearchPlan is the queries an ablation arm adds to the question, written by the caller's model.
type SearchPlan struct {
	// Rewrites are other wordings of the question (B2): their candidates join the question's.
	Rewrites []string `json:"rewrites"`
	// Subquestions are its parts (B3): each is searched and reranked on its own, and its best
	// document is kept.
	Subquestions []string `json:"subquestions"`
}

const (
	rewritePool   = 15   // candidates each leg takes for a rewrite, where the question takes kbPool
	rewriteWeight = 0.65 // a rewrite's RRF weight, over the square root of how many there are
	subWeight     = 0.70 // a sub-question's share of a document's score
)

// expandSearch runs the A2e arm, with plan's queries when there are any (B2 and B3 on A2e).
func (s *Service) expandSearch(ctx context.Context, datapack, query string, limit int, plan SearchPlan) ([]KBResult, error) {
	legs := [][]string{append([]string{query}, plan.Rewrites...)}
	for _, q := range plan.Subquestions {
		legs = append(legs, []string{q})
	}
	ranked := make([][]docHits, len(legs))
	for i, qs := range legs {
		cands, err := s.expandCandidates(ctx, datapack, qs)
		if err != nil {
			return nil, err
		}
		if len(cands) > 0 {
			ranked[i] = rankDocs(blend(cands))
		}
	}
	return s.wholeDocs(ctx, datapack, chooseDocs(ranked, min(max(limit, 1), expandDocs)))
}

// expandCandidates is the fused candidates of queries[0] and its rewrites, each scored by the
// reranker against queries[0].
func (s *Service) expandCandidates(ctx context.Context, datapack string, queries []string) ([]KBResult, error) {
	vecs, err := s.eng.Embed(ctx, queries)
	if err != nil {
		return nil, s.contextEngineErr(err)
	}
	var lists []rankedList
	for i, q := range queries {
		pool, weight := kbPool, 1.0
		if i > 0 {
			pool, weight = rewritePool, rewriteWeight/math.Sqrt(float64(len(queries)-1))
		}
		semantic, err := s.st.SearchKBVectors(ctx, datapack, vecs[i], pool)
		if err != nil {
			return nil, err
		}
		keyword, err := s.st.SearchKBKeywords(ctx, datapack, q, vecs[i], pool)
		if err != nil {
			return nil, err
		}
		lists = append(lists, rankedList{fuse(semantic, keyword), weight})
	}
	cands := lists[0].results
	if len(lists) > 1 { // Cloud reranks the best 40 to 60, more with more rewrites
		cands = fuseWeighted(lists)
		cands = cands[:min(len(cands), 35+5*(len(lists)-1))]
	}
	if len(cands) == 0 {
		return nil, nil
	}
	texts := make([]string, len(cands))
	for i, c := range cands {
		texts[i] = c.ChunkText
	}
	scores, err := s.eng.Rerank(ctx, queries[0], texts)
	if err != nil {
		return nil, s.contextEngineErr(err)
	}
	for i := range cands {
		v := 1 / (1 + math.Exp(-scores[i]))
		cands[i].RerankScore = &v
	}
	return cands, nil
}

// rankedList is one query's fused results, each with its RRF score, and the query's weight.
type rankedList struct {
	results []KBResult
	weight  float64
}

// fuseWeighted merges several queries' fused results: a chunk adds up its RRF score in each list,
// times the list's weight. Ties keep the first list's order.
func fuseWeighted(lists []rankedList) []KBResult {
	at := map[string]int{}
	var out []KBResult
	for _, l := range lists {
		for _, r := range l.results {
			i, ok := at[r.ID]
			if !ok {
				i, at[r.ID] = len(out), len(out)
				score := r.fused
				r.fused = 0
				out = append(out, r)
				out[i].fused += l.weight * score
				continue
			}
			out[i].fused += l.weight * r.fused
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].fused > out[j].fused })
	return out
}

// docHits is a document's chunks among a query's candidates, best first, and the document's score.
type docHits struct {
	key   string
	hits  []scoredChunk
	score float64
}

// chooseDocs picks at most n documents from each query's ranking, the question's first: every
// query's best document is kept, and the rest go to the highest combined scores, a sub-question's
// counting subWeight. They come back by combined score, with every query's hits.
func chooseDocs(ranked [][]docHits, n int) []docHits {
	at := map[string]int{}
	var all []docHits
	for i, docs := range ranked {
		w := 1.0
		if i > 0 {
			w = subWeight
		}
		for _, d := range docs {
			j, ok := at[d.key]
			if !ok {
				j, at[d.key] = len(all), len(all)
				all = append(all, docHits{key: d.key})
			}
			all[j].hits = append(all[j].hits, d.hits...)
			all[j].score += w * d.score
		}
	}
	byScore := func(ds []docHits) {
		sort.SliceStable(ds, func(i, j int) bool {
			if ds[i].score != ds[j].score {
				return ds[i].score > ds[j].score
			}
			return *ds[i].hits[0].RerankScore > *ds[j].hits[0].RerankScore
		})
	}
	kept := map[string]bool{}
	for _, docs := range ranked {
		if len(docs) > 0 && len(kept) < n {
			kept[docs[0].key] = true
		}
	}
	byScore(all)
	for _, d := range all {
		if len(kept) >= n {
			break
		}
		kept[d.key] = true
	}
	var out []docHits
	for _, d := range all {
		if kept[d.key] {
			out = append(out, d)
		}
	}
	return out
}

// wholeDocs is each document as one result: its best hit, with the document's text for the chunk's.
func (s *Service) wholeDocs(ctx context.Context, datapack string, docs []docHits) ([]KBResult, error) {
	ids := make([]string, 0, len(docs))
	for _, d := range docs {
		if id := d.hits[0].DocumentID; id != "" {
			ids = append(ids, id)
		}
	}
	chunks, err := s.st.KBDocumentChunks(ctx, datapack, ids)
	if err != nil {
		return nil, err
	}
	out := make([]KBResult, len(docs))
	for i, d := range docs {
		out[i] = d.hits[0].KBResult
		if all := chunks[out[i].DocumentID]; len(all) > 1 {
			hits := make([]string, len(d.hits))
			for j, h := range d.hits {
				_, _, hits[j] = cutPrefix(h.ChunkText)
			}
			out[i].ChunkText = windowAround(stitch(all), hits, expandChars, expandHead)
		}
	}
	return out, nil
}

// scoredChunk is a candidate with its blended score.
type scoredChunk struct {
	KBResult
	score float64
}

// blend orders the candidates by their ranks in the fused and the reranked orders together.
func blend(cands []KBResult) []scoredChunk {
	out := make([]scoredChunk, len(cands))
	for i, c := range cands {
		out[i] = scoredChunk{c, blendRRF / float64(blendK+i+1)}
	}
	sort.SliceStable(out, func(i, j int) bool { return *out[i].RerankScore > *out[j].RerankScore })
	for i := range out {
		out[i].score += blendRerank / float64(blendK+i+1)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	return out
}

// rankDocs groups blended chunks by document, best document first: one scores its best chunk plus a
// little for its second and third.
func rankDocs(chunks []scoredChunk) []docHits {
	at := map[string]int{}
	var docs []docHits
	for _, c := range chunks {
		key := c.DocumentID
		if key == "" {
			key = c.ID
		}
		i, ok := at[key]
		if !ok {
			i, at[key] = len(docs), len(docs)
			docs = append(docs, docHits{key: key})
		}
		switch len(docs[i].hits) {
		case 0:
			docs[i].score = c.score
		case 1, 2:
			docs[i].score += siblingPart * c.score
		}
		docs[i].hits = append(docs[i].hits, c)
	}
	sort.SliceStable(docs, func(i, j int) bool {
		if docs[i].score != docs[j].score {
			return docs[i].score > docs[j].score
		}
		return *docs[i].hits[0].RerankScore > *docs[j].hits[0].RerankScore
	})
	return docs
}

// cutPrefix splits a chunk into the "Document:" and "Section:" lines sectionChunks puts before its
// text, and the text. A chunk without them is all text.
func cutPrefix(chunk string) (doc, section, body string) {
	head, rest, ok := strings.Cut(chunk, "\n\n")
	if !ok {
		return "", "", chunk
	}
	for i, line := range strings.Split(head, "\n") {
		switch {
		case i == 0 && strings.HasPrefix(line, "Document: "):
			doc = line
		case section == "" && strings.HasPrefix(line, "Section: "):
			section = line
		default:
			return "", "", chunk
		}
	}
	return doc, section, rest
}

// stitch puts a document's chunks, in order, back together: text two neighbours repeat is kept
// once, and the prefix lines appear once, a section's when it starts.
func stitch(chunks []string) string {
	var b strings.Builder
	var lastDoc, lastSection, prev string
	for i, c := range chunks {
		doc, section, body := cutPrefix(c)
		fresh := i == 0 || doc != lastDoc || section != lastSection
		if fresh {
			if i > 0 {
				b.WriteString("\n\n")
			}
			if doc != "" && doc != lastDoc {
				b.WriteString(doc + "\n")
			}
			if section != "" {
				b.WriteString(section + "\n")
			}
			if doc != "" || section != "" {
				b.WriteString("\n")
			}
			b.WriteString(body)
		} else if n := overlap(prev, body); n > 0 {
			b.WriteString(body[n:])
		} else {
			b.WriteString("\n" + body)
		}
		lastDoc, lastSection, prev = doc, section, body
	}
	return b.String()
}

// overlap is the length in bytes of the longest end of a that b starts with, 0 when it's shorter
// than minOverlap.
func overlap(a, b string) int {
	for n := min(len(a), len(b), maxOverlap); n >= minOverlap; n-- {
		if a[len(a)-n:] == b[:n] {
			return n
		}
	}
	return 0
}

// windowAround is text when it has at most size characters; otherwise its first head characters
// and a window of the rest, centred on the hits: on the first, and as many others as fit with it.
func windowAround(text string, hits []string, size, head int) string {
	r := []rune(text)
	if len(r) <= size {
		return text
	}
	lo, hi := -1, -1
	for _, h := range hits {
		hr := []rune(h)
		at := strings.Index(text, string(hr[:min(len(hr), probeChars)]))
		if len(hr) == 0 || at < 0 {
			continue
		}
		start := len([]rune(text[:at]))
		end := min(len(r), start+len(hr))
		if lo < 0 {
			lo, hi = start, end
		} else if l, g := min(lo, start), max(hi, end); g-l <= size-head-20 {
			lo, hi = l, g
		}
	}
	if lo < 0 {
		return string(r[:size])
	}
	room := size
	if lo > head {
		room -= head + 6
	}
	start := max(0, (lo+hi)/2-room/2)
	end := min(len(r), start+room)
	start = max(0, end-room)
	if start > 0 { // start on a whole line when one starts nearby
		for i := start; i < min(start+120, end); i++ {
			if r[i] == '\n' {
				start = i + 1
				break
			}
		}
	}
	if start <= head {
		return string(r[:size])
	}
	return strings.TrimRight(string(r[:head]), " \n\t") + "\n...\n" + string(r[start:end])
}
