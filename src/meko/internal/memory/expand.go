package memory

import (
	"context"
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

// expandSearch blends, picks the documents and returns each stitched. cands are in fused order,
// each with its RerankScore.
func (s *Service) expandSearch(ctx context.Context, datapack string, cands []KBResult, limit int) ([]KBResult, error) {
	docs := pickDocs(blend(cands), min(max(limit, 1), expandDocs))
	ids := make([]string, 0, len(docs))
	for _, d := range docs {
		if d[0].DocumentID != "" {
			ids = append(ids, d[0].DocumentID)
		}
	}
	chunks, err := s.st.KBDocumentChunks(ctx, datapack, ids)
	if err != nil {
		return nil, err
	}
	out := make([]KBResult, len(docs))
	for i, d := range docs {
		out[i] = d[0].KBResult
		if all := chunks[d[0].DocumentID]; len(all) > 1 {
			hits := make([]string, len(d))
			for j, h := range d {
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

// pickDocs groups blended chunks by document and keeps the best n documents, best first: a
// document scores its best chunk plus a little for its second and third.
func pickDocs(chunks []scoredChunk, n int) [][]scoredChunk {
	at := map[string]int{}
	var docs [][]scoredChunk
	for _, c := range chunks {
		key := c.DocumentID
		if key == "" {
			key = c.ID
		}
		i, ok := at[key]
		if !ok {
			i, at[key] = len(docs), len(docs)
			docs = append(docs, nil)
		}
		docs[i] = append(docs[i], c)
	}
	score := func(d []scoredChunk) float64 {
		v := d[0].score
		for _, c := range d[1:min(len(d), 3)] {
			v += siblingPart * c.score
		}
		return v
	}
	sort.SliceStable(docs, func(i, j int) bool {
		a, b := score(docs[i]), score(docs[j])
		if a != b {
			return a > b
		}
		return *docs[i][0].RerankScore > *docs[j][0].RerankScore
	})
	return docs[:min(len(docs), n)]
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
