# Meko backend: knowledge files

Knowledge files work on Meko as they do on Meko Cloud, on the MCP and REST API in [api.md](api.md)
and the context engine in [context-engine.md](context-engine.md), except that search
ranks files, not chunks, and JSON is read as records (the `.json` row below), where Meko Cloud chunks
its text as it is:

- **Uploads** of PDF, TXT, Markdown, JSON, CSV, XML and HTML up to 50 MiB, through Cloud's
  presigned flow: `upload-url`, then a multipart POST of the file to the link it returns. The web UI,
  agents (`knowledgebase_upload_document`) and `meko-cli upload` use it. An agent on the same
  machine can instead pass a path to `knowledgebase_upload_file`, which Meko reads itself.
- **Ingestion** in Go: text extraction and chunking, then embedding in the context engine, into FTS5 and
  `vec0` indexes. It runs in the background and never holds up other requests. The same bytes
  uploaded twice to a datapack are stored once.
- **Search** by document: files ranked by their chunks (vectors and keywords, reranked by a cross-encoder),
  a card describing each, and all their words; the best 8 come back with their text. Meko Cloud's
  default returns chunks.
  `knowledgebase_search`, `knowledgebase_delete_document` and the three upload tools on MCP, and
  `context_search`'s `knowledge_base` bucket.
- **Promoted memories** are in the knowledge base, as in Cloud: searchable beside file chunks with
  their memory id and source `memory`, and counted.

Where Meko follows Cloud, the behavior is stated here and the code is written from scratch.

## Decisions

| Decision | Why |
|---|---|
| **The presigned flow, plus a local path.** `upload-url` gives a link on Meko itself (`/api/v1/knowledge-uploads/<ticket>`), which takes the multipart POST the way S3 does. There's no `POST .../knowledge-bases/upload`. | It's the only upload flow Cloud has, so clients need one flow for both. Kode's drop-a-file upload uses it; `TestKodeUpload` (`internal/rest`) replays its calls against Meko. `knowledgebase_upload_file` is Meko's own: an agent on this machine would otherwise read a file, hash it and base64 it through its own context. It runs the same checks and storing as the link, refuses a call with no token (it reads as the server's user), and stats before it opens, so a FIFO can't hang it. |
| **Files live in `knowledgebase-files/<datapack>/<sha256>`** beside `meko.db` (folders 0700, files 0600); `kb_documents` keeps their metadata, unique per datapack and SHA-256 | Chosen over BLOBs in `meko.db`. A file is written to a temporary name and renamed into place before its row commits, and deleted after its row is; a datapack's folder goes with it; `serve` sweeps files no row names at start. The bytes count toward the storage limit ([design.md](design.md#the-storage-limit)): an upload link holds the file's size until it's stored, and a link past the limit is refused. A datapack's export carries them. |
| **The upload and download links carry a one-time ticket**: 256 random bits, kept in memory for 5 minutes, good once; an upload ticket is bound to its datapack, key, exact size and SHA-256 | A browser form post, a new download tab and an agent posting to `knowledgebase_upload_document`'s link can't send a Bearer token, as S3's presigned URLs need none. These two routes take no token, as `/healthz` and the web UI's files ([web-ui.md](web-ui.md)) don't; the Host and Origin checks still apply. A restart voids the tickets, as their 5 minutes would. |
| **Ingestion in Go, the document's status as the queue**: an indexer goroutine claims the oldest QUEUED file, extracts and chunks it outside any transaction, and stores its chunks unembedded, 500 per transaction; the embedder sweep that embeds conversation turns embeds them, turns first | Nothing holds the writer for long, and a large file never holds up conversation search. Chunk rowids are `AUTOINCREMENT`, as conversation chunks' are, so a vector embedded for a chunk deleted meanwhile can't land on another. |
| **Two embedding queues in the context engine**: the sweeps' batches (`/v1/embed` with `background: true`) wait while a search's query is queued | A query waits for at most the one batch being embedded. |
| **Chunks sized to the embedder's window**: 1000 characters overlapping by 100, Markdown and HTML cut at their headings with a `Document:` / `Section:` prefix | all-MiniLM-L6-v2 reads 256 tokens, about 1000 characters, so a longer chunk's tail wouldn't be embedded. Text before the first heading is kept. |
| **Text, JSON, XML, CSV and PDF chunks have no prefix**: a file's title and facts are on its card, and a JSON file's, which its other text doesn't hold, are once at the top of its text | With document search, a `Document:` prefix on every chunk changes the score by -0.3 ± 1.3 points (5,160 company documents as TXT and as JSON, 100 questions, one run each: TXT +1.2 ± 1.2, JSON -1.8 ± 2.4) and makes 6% and 32% more chunks (Measured), since a file's card says it for all its chunks. It helps chunk search, where only a file's first chunk says which document it is. On MultiHop-RAG (609 news articles, 100 questions) the same articles as Markdown with a one-line heading, against the TXT and JSON runs: context recall 0.85 against 0.76 and 0.72, the gold article first 0.80 against 0.69 and 0.68, answerable questions declined 14% against 38% and 39%. With JSON's titles and meta lines, the JSON run reached the Markdown run: context recall 0.83, the gold article first 0.80, declined 17%; with a title only, the TXT run moved little (recall 0.74, declined 37%), since the questions name the publication, which its files give on the line under the headline. With the opening block's meta line it reached the Markdown run too: recall 0.83, the gold article first 0.85, declined 19%. DocBench PDFs, with a title only, stayed within noise (recall 0.78 against 0.74; all 48 titles right) (Measured). Without the prefix, the same news articles as XML files and as rows of CSV files get 87% and 92% of questions right, against 63% and 62% with chunk search (84 questions, one run each, Measured). |
| **A PDF's chunks don't name its headings** | A PDF marks no headings, so they'd be guessed from how lines look (size, bold, capitals, numbers). Doing so scores no better on DocBench (48 papers, 84 answerable questions, one run each): accuracy 0.596 against 0.572 with the title only, a difference of 0.024 with a standard error of 0.032 (13 questions better, 14 worse), context recall 0.747 against 0.753, and 17% more chunks. Papers are where it did best: on 160 other DocLayNet documents it found 90% of papers' headings but 35% of financial reports' and 18% of patents', and 10% of the lines it took for headings weren't ones (Measured). Not worth about 1,000 lines of rules and some wrong sections |
| **JSON read as records, within a value budget**: a file's values are decoded into a tree only up to 16 MiB and one value per 32 bytes of it (plus 1024); past either it's chunked as text. Records averaging under 400 characters share chunks, written out whole, and a file whose records' chunks would pass the text cap is chunked as text | A decoded value costs about 100 bytes, so tiny values (`[{},{},...]`) would cost about 35 times the file. With the budget, chunking 16 MiB of JSON peaked at 170 MiB of heap (10.7 times) for records right at the budget and for an array of articles, against 100 MiB as text and 50 MiB for 16 MiB of plain text (Measured). A section per tiny record (`{"id": 1, "tag": "a"}`) would make a chunk per record. |
| **Markdown's headings found by goldmark, parsing blocks only, a 1 MiB window at a time** | A window's blocks are trusted up to the last one a parse can start at (a heading, paragraph, list, quote or HTML block whose first line holds a `>` or list marker for each quote and list item it opens), and the next window starts there. A code or HTML block still open at a window's end (goldmark takes in a line of text added after it) carries its opening line into the next window, which is all goldmark needs to read on as that block; a list or quote that fills a window restarts at one of its items, and a paragraph carries a line of plain text into the next window, which keeps goldmark inside it whatever its lines look like; otherwise the window doubles. Whole-file goldmark holds its syntax tree, 1.6 GB for a 50 MiB list and 6.2 GB with tables (Measured); windowed, finding headings took 112–270 MB on 50 MiB files of every shape tried (prose, lists, tables, one giant code block, comment or `<pre>`, one paragraph of lines that could each open another block, such as `<b>x</b>`, `2. x` or indented lines), against 128–1,730 MB for a line scanner that tracks only code fences (Measured). The exception: a code or HTML block whose first line is over 512 KiB isn't carried, so its window grows to hold it, about 1.1 GB for a 50 MiB file with a 600 KiB first line (Measured); files are at most 50 MiB, and such lines are made, not written. Chosen over a hand-written line scanner with CommonMark's fence and HTML block rules (every rule ours to keep current), and over md4c through cgo (its inline pass can't be skipped and took 3.7 GB on 50 MiB of `[`; a crash in it takes the server down). The fuzz test checks windowed against whole-file parsing; on 5,514 real Markdown files the headings were the same with 8-byte to 1 MiB windows. |
| **Where Markdown readers differ, CommonMark** | A heading right after a quote line (`> quote` then `## H`) is a heading, as CommonMark has it; Meko Cloud keeps it in the quote. Chunk ids are row ids, so a change to chunking breaks nothing, but a file indexed before it keeps its chunks until it's deleted and uploaded again: uploading the same bytes finds the document by its SHA-256 and queues it again only if it FAILED. |
| **Search ranks documents, by three views of each**, with no planner or larger reranker | A chunk from the middle of a file often doesn't say what the file is, and among millions of chunks many look like the question. A file that's fair by its chunks, its card and its words beats one that's high in a single list. On a benchmark of 510,000 company documents (100 questions, one run each, the same answer prompt) it scored 81.3 against 71.6 for returning the whole documents of the best chunks; it trails chunk search by 3 to 4 points on DocBench's long PDFs and a small set of Markdown docs (Measured, on a prototype of this search). A planner would call a paid model with the question, and a larger reranker is too slow without a GPU |
| **Two lists of candidate chunks** | At most 3 chunks of a file in the first gives variety for choosing files, but in a long file they may miss the answer. The second has no such limit, so it says better where in a file the question is discussed: 6.6 ± 3.4 points on DocBench (Measured) |
| **Whole files' words, not the cards'** | Indexing only card text found 8.4 ± 2.9 points fewer of the needed documents (Measured). Only the index is kept, not the text, and of at most a file's first 4 MiB of text, so one file can't hold the database's writer long |
| **A word's rarity counted within the datapack** | FTS5's `bm25()` counts it over the whole index, so what one datapack holds would change how another's files rank. On 769 support pages beside other datapacks, whole-file words alone found 71% of the needed files that way and 73% with it (Measured). So each word is ranked by a query of its own. That also lets a word in half or more of the files, which `bm25()` weighs at nothing, count a little. `bm25()` also goes on counting deleted files, since an index that keeps no text can't take them out of its totals, so its weight is worked out from the totals it uses, not from the files there are. It takes about 4 s for 500,000 files, where one query for every word takes 0.7 s, and adds nothing you'd notice under 1,000 (Measured) |
| **Whole files' words aren't stemmed; chunks' are** | A stem in a whole file matches too much. On EnterpriseRAG-Bench's 510,613 files (80 questions with a needed file), search returned 73.4% of the needed files with stems and 78.0% without; five sets of 48 to 769 files gained 1.0 ± 0.6 points together (Measured). The chunk search still finds a word's other forms |
| **`context_search` and `knowledgebase_search` say how to answer from their results**, and the web UI's written answers follow the same rules | They're the rules of the answer prompt search was measured with: keep every fact that answers the question, exactly, combine all the results, prefer the latest. With the same search it scored about 10 points above a short prompt (80.4 against 70.3 on 100 questions over 510,000 documents; Measured, on the prototype). Agents have prompts of their own, so what the descriptions gain them isn't measured |
| **The file with the best-scored chunk always comes back, first of the files** | A file that answers best by a chunk can still rank low by its card and words, or come up after the text has run out: of 65 questions on 265 Markdown pages, 5 lost the page they needed, and chunk search had put 4 of those first. With this rule 1 did, and no other test set found fewer of its files on average (2 to 3 points more on 609 news articles, none more on 510,000 documents; Measured) |
| **40,000 characters in all, for `context_search` too** | 120,000 scored no better than 40,000 (80.4 against 81.8; Measured). 20,000 for `context_search`, which agents call often, holds only 3 or 4 files, and 40,000 scores higher on EnterpriseRAG-Bench (75.0 to 80.7, +5.7 ± 3.0) and gets more of MultiHop-RAG's questions right (TXT 79.8% to 88.1%, +8.3 ± 3.5; JSON 82.1% to 86.9%, +4.8 ± 2.9; one run each, Measured), for about 3,900 more tokens a call |
| **A promoted memory has a card and words of its own** | With chunks alone it would be in one of the three rankings, and files would push it out. It's never grouped by its `document_id`, which is its conversation and shared by others |
| **Reranking on the machine**: ms-marco-MiniLM-L-6-v2, about 60 candidates | It costs about 11 ms a pair (Measured). |
| **`context_search` keeps knowledge-base results within cosine distance 0.6** (`[knowledge_base] max_distance`), **and past it every keyword or hybrid match with a rerank score of at least 0.001** | With MiniLM a paraphrase measured 0.37 to 0.51 from its chunk and unrelated chunks 0.87 to 0.99. The cutoff is for meaning alone: a name or an id matches on its words while its chunk's embedding sits far from a short query (a resume's name measured 0.65), so a match on the query's own words is kept, as Cloud keeps it. Only a reranked one: while the reranker is loading or down, a word match is any chunk sharing one of the query's words. The minimum score is ours, not Cloud's: without it, 29 of 32 off-topic searches returned files, and with it 1 did. The cost: of 83 files needed on 465 other questions and found past the cutoff, 4 score lower (estimated from saved results). |
| **Promoted memories are chunks too**, with a new UUID, the conversation as `document_id`, and `metadata_filters` `{source: "memory", agent_id, memory_id}`; promotion copies the memory's vector to the chunk and the card | As Cloud stores them. The memory is searchable at once. |
| **Counts as Cloud's**: `knowledge_chunk_count` is every chunk, promoted memories' too; `knowledge_base_file_count` is 1 when the datapack has a knowledge base, else 0 | Cloud counts knowledge-base sources there, not files. The REST metrics' `kb_*` fields have real file, chunk and byte counts. |
| **Conversation hits aren't reranked** | It would add the reranker's time to every `context_search`. |

## Flow

```mermaid
flowchart LR
  caller["the web UI, an agent, or meko-cli upload"] -->|"upload-url"| rest["internal/rest"]
  caller -->|"POST the file to the ticket link"| sink["upload sink"]
  sink -->|"exact size and SHA-256, dedupe"| docs[("kb_documents and knowledgebase-files/")]
  idx["indexer"] -->|"claim the oldest QUEUED"| docs
  idx -->|"extract and chunk in Go"| chunks[("kb_chunks and kb_cards, unembedded")]
  sweep["embedder sweep"] -->|"background batches"| emb["context engine: embedder worker"]
  sweep -->|"vectors, then FTS rows"| chunks
  search["knowledgebase_search, context_search"] -->|"KNN and FTS5, over chunks and whole files"| chunks
  search -->|"query and chunk pairs"| rr["context engine: cross-encoder worker"]
```

A file is `QUEUED` when its bytes arrive, `PROCESSING` once the indexer takes it, and `COMPLETED`
in the transaction that stores the last vector of its card and chunks, or `FAILED` with a reason (no text, a file
it can't read, a deadline of 2 minutes plus 1 a 10 MB, its bytes gone, or an error of Meko's own,
which is logged). Meko never sets Cloud's `NOT_STARTED` or `RETRY`. A file stays `PROCESSING` while
the context engine is down, since only embedding needs it. At start, `serve` puts `PROCESSING` files
back in the queue without their chunks and card. A `FAILED` file asked an upload link for again is queued
again; if its bytes are gone, the reply is a link to send them to (not `already_uploaded`), and
they're queued once they arrive. `meko-cli upload` waits for a file already uploaded as for a new one.

A file indexed before there were cards gets its own from the indexer while no new file is queued
or waits for its chunks to be embedded (`AddMissingCards`): it reads the stored file again, or when it can't, the file's name and chunks. Its
chunks stay as they are, and it's found by them meanwhile. At most 128 cards wait for the embedder at
once, so a new file waits behind those at most.

## Storage (`0006_knowledge.sql`)

- `kb_documents`: a file's id (the `document_id` callers see), datapack, key
  (`<user>/<datapack>/<sha256>/<sanitized name>`, Cloud's), filename, MIME type, SHA-256, size,
  status, error, chunk count once chunked, uploader, and times. Unique per datapack and SHA-256.
- `kb_bases`: the datapacks with a knowledge base (a file stored, or `create` called).
- `kb_chunks`: a file's chunk or a promoted memory's (exactly one of `document_rowid` and
  `promoted_rowid`, each cascading), its text, `metadata` (Cloud's `metadata_filters`) and
  `embedded`. `kb_chunks_fts` (contentless FTS5, Porter-stemmed, the datapack a column so its
  filter runs inside MATCH) gets a chunk's terms when its vector lands in `kb_chunks_vec`, so a
  chunk is findable both ways at once.
  `prefix_bytes` and `overlap_bytes` say how its text was cut, for putting a file back together (NULL
  when it was indexed before `0017_kb_cards.sql`: told by the text's looks).
- `kb_cards` (`0017_kb_cards.sql`): a file's card (its title, facts and first 600 characters) or a
  promoted memory's (its whole text), and `embedded`. `kb_docs_fts`, keyed by the card, indexes the title
  and facts, and the whole text, unstemmed. Deleting a card takes its words and vector along.
- `kb_chunks_vec` and `kb_cards_vec` are `vec0` tables the store makes with the other vector tables, at the
  start after the update that adds them.
- `promoted_memories.promoted_to_kb_at`: when a promoted memory's chunk became searchable.

## Ingestion (`internal/knowledge`)

| Type | Text | Chunks |
|---|---|---|
| `.txt`, `.text`, `.xml` | UTF-8 as it is, BOM dropped, CRLF and lone CR line ends read as LF | Recursive: paragraphs, lines, words, characters; 1000 / 100. The title, for its card: a text file's first line that isn't blank when it's at most 200 characters, else (and for XML) the file's name. A text file whose opening block (its lines up to the first blank line) has 2 to 4 lines of at most 200 characters, with a blank line after it, also gets the rest of that block, URLs left out, as its meta line, as JSON's (`TechCrunch · Alice · 2023-10-31`) |
| `.json` | Read in field order (`encoding/json`'s tokens) up to 16 MiB and 64 levels deep. Records are the top-level object, the objects of a top-level array, or the objects of a top-level object's one array of objects when that array holds most of its text (`{"source": …, "articles": [...]}`). A record's long strings (over 100 characters, or holding a line break) are its text with their escapes decoded, nested values `path: value` lines, and its short fields (strings of at most 100 characters, numbers, booleans) its meta line, while they fit in 200 characters; a record of short fields only has them as its text. A wrapper's short fields go on each record's meta line after the record's own, while there's room. Escaped line ends (`\r\n`, `\r`) are line breaks. Records averaging under 400 characters are packed instead, each written out whole, a blank line apart, under the wrapper's short fields. A file that doesn't parse, isn't objects, has no text in its records (`{"results": []}`), or passes the limits (16 MiB, 64 levels, one value per 32 bytes plus 1024, the text cap) is chunked as plain text is, with the file's name as its title | As plain text, with no prefix. The title and fields read above aren't in the records' text, so they're put back once: the title, or the file's name, at the top of the file, and at the top of each record its own title, where a file has several, and its meta line (`source: The Daily; published_at: 2023-10-02`). The title is a wrapper's title field (`title`, `name`, `headline` or `subject`); else, for a file of one record (a top-level object, an array of one, or a wrapper of one), that record's; else the file's name. A file of several records has a section per record, named by its title field (none without one), except packed records, which share one section. A wrapper's other fields, its short ones included, are a section of their own before the records |
| `.csv` | Its lines | Packed to 1000 characters, 100 overlapping; the header isn't repeated. The title, for its card, is the file's name |
| `.md` | Front matter's title (a leading `---` block only when its lines read as YAML: comments, and `key: value` lines each followed by list items or indented lines, a key with spaces such as `Date Created:` counting once the block has one without); top-level ATX and setext headings as CommonMark reads them, found by `yuin/goldmark` parsing blocks only, a 1 MiB window at a time: none inside code, HTML blocks, quotes or list items. One exception: link definitions aren't read, so link definitions at the start of a paragraph under a setext underline are a heading or part of its text (`[a]: /url` then `---` is a heading `[a]: /url`, where CommonMark has a definition and a rule). A lone `</pre>`, `</script>` or `</style>` line is text, so a heading right after it counts, where commonmark.js starts an HTML block. A section holding only rules (a leading `---` that isn't front matter) makes no chunk | A section per heading, prefixed `Document: <title>` and `Section: h1 > h2` |
| `.html`, `.htm` | `golang.org/x/net/html`, without `script`, `style`, `noscript`, `template`, `svg` or `head` (but its title); block elements become line breaks | Sections at `h1`–`h6`, as for Markdown |
| `.pdf` | `ledongthuc/pdf` parses the file; Meko interprets each page's content streams itself (the library's `Page.Content()` joins a page's streams with nothing between them, which can glue two operators and panic, never opens Form XObjects, and decodes a line break after every `TJ`, which a 2-byte font turns into U+FFFD): each stream on its own, Form XObjects entered with their matrix and resources up to 10 deep, and a page or form that still fails to parse skipped (a PDF none of whose pages parse is invalid). Drawing a stream again could make the work grow far past the file's size (a form drawing itself ten times runs 10^10 times at that depth, and pages can share one content stream), so a budget bounds it: a stream's first run is free, however dense (a plot of millions of lines), and the operators of streams drawn again may number at most 16 per byte of the file plus about a million; the text cap's bytes of text; and the deadline, checked every 1024 operators. Once one is spent the reading stops at the next operator, inside the stream too (the library's interpreter can't be stopped otherwise, so a stream that inflates to gigabytes would run past the deadline), and keeps what it has. Operands, and the few PostScript words the library runs itself (`pop`, `def`, `begin`, `end`), never reach Meko, so a stream of nothing but those is read to its end. At most 1024 graphics states are saved at once (`q`), so a stream of `q`s can't fill memory; a PDF stopped by the budget before any text is invalid ("draws too much to read"), not one with no text. Each page's text in drawing order, a line break where the next piece is more than half the font size above or below, and spaces decided a line at a time by most of its pieces: from the gaps when most letters have widths; with none and most steps zero (a word's letters drawn at its start), at every step forward and the PDF's own spaces; with none and letters spread out (design tools often leave widths 0), from the PDF's own spaces plus any jump past three times the line's usual step (a column gap). A spread-out line with no spaces drawn gets only its column gaps, since a word break can't be told from a wide letter's step. Then ligatures (U+FB00–FB06) are written as their letters, and a word a line breaks with a hyphen (a lowercase letter, `-`, a line break, a lowercase letter) is joined, keeping the hyphen when the word is a compound: the text writes those two parts with a hyphen inside a line elsewhere, or the word has another hyphen on either side of the break (`state-of-` and `the-art`). Each break is decided on its own, so the words match a question's | Recursive 1000 / 100. The title, for its card, is the Info dictionary's `/Title` unless it's a placeholder (`Untitled`, `(anonymous)`, `Microsoft Word - …`, a file name), else the largest text of the first page with text when it's at least 1.2 times the size of most of its letters (a title over two lines is joined), else the file's name |

Every type is checked against its first 3 KB before it's stored, as Cloud checks it: a PDF
signature, UTF-8 with no NUL bytes for the rest, and a fitting first character for JSON, XML and
HTML. A file's chunks hold at most 4 times its size in text (or 1 MiB, for a small file whose
section prefixes outweigh its text), and a title or heading in a prefix is cut to 200 characters (a
JSON record's meta line too),
so a hostile file (a PDF that expands, Markdown with a huge heading over many tiny sections) can't
fill the indexer's memory or the database. A parser that panics fails the file, except a PDF's page or form, which is skipped (the `.pdf` row). Markdown's heading
finder turns a line's quote and list markers past the 32nd into text before parsing (goldmark's time
grows with the square of a line's nesting: 512 KiB of `>` took a minute, and 50 MiB takes 0.4 s with
the cap), and stops between windows once the file's deadline has passed.

## Search

A search ranks files and promoted memories, not chunks, and returns each one's text
(`internal/memory/docsearch.go`, `passages.go`). A promoted memory is ranked as a short file is.

1. Embed the query, ahead of the sweeps' batches.
2. At the same time, search four ways, each in one of the store's search slots: the nearest 200 chunks
   by cosine, the best 100 by keyword, and 50 files and memories each by their cards and by the words
   of their whole text (BM25, a word in the title and facts counting 2.5 times). Keywords are the query's
   words less stop words, OR'd, and Porter-stemmed for chunks but not for whole files, which have a
   shorter list of stop words too. BM25 weighs words in half or more of the rows at nothing, so the chunk
   search drops them once its index holds 1000; the whole-file one still counts them a little.
3. Make two lists of candidate chunks, each merged by reciprocal-rank fusion (RRF): a *wide* one (36 from
   each chunk search, at most 3 of one file, the best 56) and a *deep* one (the first 20 from each).
4. The cross-encoder scores each candidate once, about 60 in all; `rerank_score` is the sigmoid of its
   logit. A chunk's score blends its places in the merged and reranked orders (30/70 wide, 45/55
   deep), and a file's is its best chunk's plus a fifth of its second's and third's.
5. Merge three rankings of files by RRF, counting the same: by the wide list, by cards, by words. Go down
   it until `limit` files, 8 at most, are chosen; the promoted memories passed on the way come back too,
   5 at most, ahead of the files. The file whose candidate chunk the cross-encoder scored highest leads
   the files whatever its rank, taking the last one's place if it wasn't among them.
6. Give each its text, up to 8,000 characters, until the search's room is spent (40,000
   characters): all of it when it fits, else its first 350 and
   passages, with `...` between. A file among the deep list's best 8 gets one passage around its deep
   chunks; another, passages around its wide ones; a CSV, whose rows stand alone, passages around both, cut at whole rows and below its whole first row (a row with over 1,000 characters past a passage's edge is cut at a line break in it, or like prose); one found with no candidate chunk, the 1,000
   characters richest in the query's words, widened to fit. With files to return too, memories
   get half the room at most. Of a file over 500 chunks, only its start and the 20 chunks either side
   of each candidate are read, or its first 5,000 chunks when it has none.

Text is put back together from the stored chunks: the prefix lines appear where they change, and the
overlap once. A result's `id`, `distance`, `match_type` and `rerank_score` are its best chunk's; found
with no candidate chunk, it has its first or densest chunk's id, its card's distance and no
`rerank_score`. Scores may not descend, since the order is the merged one. Without the reranker, chunks
keep their merged order.

`context_search` keeps a file or memory whose card or a candidate chunk is within cosine distance 0.6,
or with a keyword or hybrid match the reranker scored at least 0.001 (an unranked or lower-scored word
match is any chunk sharing one of the query's words, so it isn't kept).

**`[knowledge_base] search = "chunks"`** searches as Meko Cloud's default does, and returns chunks (the
tools' descriptions still speak of files, and `limit` only widens the search): the
nearest `max(20, limit)` by cosine and as many by keyword, merged by RRF, the best `max(20, limit)`
reranked, kept while each scores at least 0.3 of the one before and of the best, and at least one.

## Context engine

- **The cross-encoder**: `Xenova/ms-marco-MiniLM-L-6-v2`, the ONNX build of ms-marco-MiniLM-L-6-v2, q8 (23 MB),
  pinned to commit `a09144355adeed5f58c8ed011d209bf8ee5a1fec`, in a worker thread of its own
  (`rerankworker.ts`). It loads after the embedder, retrying with the same backoff, and the context engine
  is ready without it: `/v1/rerank` answers 503 `RERANKER_NOT_READY` until it's in, and `/healthz`
  and `meko status --verbose` say how it is. A worker that dies after loading is replaced by the next rerank
  that finds it (`revive`, at most once every 30 s); meanwhile results are unranked, and Go logs it
  at debug level.
- **Tests** get a word-overlap reranker with the hashing embedder.
- **The embedder's two queues**: `WorkerEmbedder` sends the worker one batch at a time, interactive
  ones first (`Lanes`).
- CI caches both models (the `meko` job's cache key names both commits).

## Interfaces

MCP tools, REST routes and the CLI commands are in [api.md](api.md).

## Measured

On an 8-core Linux x64 machine, with the real models (`make bench`, `TestKnowledgeBudget`):

| What | Result |
|---|---|
| Indexing a 10 MB text file | 15,025 chunks; chunked in 0.9 s; embedded in 5 min 47 s, about 43 chunks a second (a 50 MiB file: about 30 minutes) |
| Search by chunks (`search = "chunks"`) with 10 MB of files | p50 433 ms, p95 735 ms |
| Search by chunks with 50 MB (61,629 chunks) | p50 688 ms, p95 907 ms |
| of which: vector scan (20 nearest) | p50 82 ms |
| of which: keyword search (20) | p50 100 ms, p95 151 ms |
| of which: reranking 20 generated chunks | p50 548 ms, p95 693 ms |
| `context_search` (memory, knowledge base, conversations) at 50 MB | p50 1.19 s, p95 1.70 s |
| the same while a 5 MB file indexes | p50 1.87 s, p95 2.38 s |

The 40 MB beyond the first 10 were loaded straight into the store with random vectors (loading
them through the model would take half an hour and time the same searches). Reranking dominates,
and `context_search` runs it beside memory search's own embedding, both on the same cores (each
ONNX session uses all of them). This misses a 500 ms p95 target; the levers are capping each worker's
ONNX threads and reranking fewer candidates.

Those searches rank chunks. Document search takes 2 to 3 times as long, most likely because it reranks more
chunks a question. On a 15-core Mac, the same benchmark (p50):

| What | By chunks | By document |
|---|---|---|
| `knowledgebase_search` with 10 MB of files | 103 ms | 232 ms |
| `knowledgebase_search` with 50 MB | 153 ms | 439 ms |
| `knowledgebase_search` over 609 news articles | 204 ms | 564 ms |
| `context_search` at 50 MB | 158 ms | 378 ms |
| the same while a 5 MB file indexes | 202 ms | 536 ms |

The reranker costs about 11 ms per pair of a query and a 1000-character chunk, whatever the
batch size (4, 8, 16 or 40): 10 pairs took about 180 ms, 20 about 260 ms, 40 about 440 ms. It
loads in about 1.4 s. It scores a paraphrase that shares no words with the text
as unrelated: "how do I revert a broken deployment?" got a logit of −11 against a chunk about rolling
back a bad release, which "how do I undo a bad release?" got 0.999 against.

## Tests

In `make test` on Linux and macOS:

- **knowledge**: each type's extraction (PDFs made in the test: several content streams on a page, Form XObjects nested and self-drawing, a form that draws itself ten times stopped by the budget, a dense figure read whole on a page and in a form, a dense form drawing itself and pages sharing a dense stream stopped, a stream inflating far past the file stopped at the deadline, a malformed form or page, a 2-byte font, a line drawn in several `TJ`s; and `testdata/writers`, the same text from several PDF writers and a scanned page), chunk sizes and overlap, section
  prefixes, the type check's refusals, the text cap, a canceled extraction, the files folder
  (modes, the size limit, the sweep). Markdown's headings on CommonMark's fence, HTML block and
  setext cases with 1 MiB and 8-byte windows, front matter, lone CRs, the nesting cap, hostile
  shapes' time staying linear (512 KiB against 64 KiB), and a fuzz test of windowed against
  whole-file parsing whose seeds run here (`make fuzz` fuzzes for 5 minutes).
- **store**: dedupe, claim order, requeueing, chunks findable only once embedded, completion with
  the last vector, cascades, the promotion copy, the migration's chunks for earlier promotions,
  stats, the activity feed, dropping common terms.
- **context engine**: `/v1/rerank`, a query overtaking background batches, the reranker's loader retrying.
- **service**: upload links (single use, refused bytes), indexing with the context engine down and back,
  vanished bytes, the sweep, deletes taking bytes along, fusion and trimming; with the real models,
  the end-to-end check (below).
- **mcp**, **rest**, **server**, **cli**: every tool's and route's shapes and errors, the ticket
  routes taking no token and a body past 1 MB, `meko-cli upload` and `upload_status`, and Kode's
  upload calls replayed as it makes them (`TestKodeUpload`).

The end-to-end check, with the real models (`TestKnowledgeSearchWithTheModels`): a file uploaded through
an upload link is found by a paraphrased question through `knowledgebase_search` and
`context_search`, a promoted memory is found the same way, the same file twice is stored once, and
no file text reaches the context engine's log.
