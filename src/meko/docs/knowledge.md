# Meko backend: knowledge files

Knowledge files work on Meko as they do on Meko Cloud, on the MCP and REST API in [api.md](api.md)
and the context engine in [context-engine.md](context-engine.md), except for chunking: Meko
names the document in every chunk of text, JSON, XML, CSV and PDF files too, reads JSON as
records and finds a PDF's headings (the `.json` and `.pdf` rows below), where Meko Cloud chunks those files' text as it is:

- **Uploads** of PDF, TXT, Markdown, JSON, CSV, XML and HTML up to 50 MiB, through Cloud's
  presigned flow: `upload-url`, then a multipart POST of the file to the link it returns. The web UI,
  agents (`knowledgebase_upload_document`) and `meko-cli upload` use it. An agent on the same
  machine can instead pass a path to `knowledgebase_upload_file`, which Meko reads itself.
- **Ingestion** in Go: text extraction and chunking, then embedding in the context engine, into FTS5 and
  `vec0` indexes. It runs in the background and never holds up other requests. The same bytes
  uploaded twice to a datapack are stored once.
- **Search**: vector and keyword candidates merged, then reranked to 0–1 by a cross-encoder.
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
| **Every chunk names its document**: text, JSON, XML, CSV and PDF chunks get a `Document:` prefix too (JSON records a `Section:` and a line of their short fields, and a text file the byline of its opening block) | Without it only a file's first chunk says which document it is. On MultiHop-RAG (609 news articles, 100 questions) the same articles as Markdown with a one-line heading, against the TXT and JSON runs: context recall 0.85 against 0.76 and 0.72, the gold article first 0.80 against 0.69 and 0.68, answerable questions declined 14% against 38% and 39%. With JSON's titles and meta lines, the JSON run reached the Markdown run: context recall 0.83, the gold article first 0.80, declined 17%; with a title only, the TXT run moved little (recall 0.74, declined 37%), since the questions name the publication, which its files give on the line under the headline. With the opening block's meta line it reached the Markdown run too: recall 0.83, the gold article first 0.85, declined 19%. DocBench PDFs, with a title only, stayed within noise (recall 0.78 against 0.74; all 48 titles right) (Measured). The prefix takes room in each chunk, so a file makes about a quarter more chunks. Meko Cloud doesn't. |
| **A PDF's headings are found by how they look**: a line is one when it stands out from the prose right after it (larger, bold, in capitals, or numbered and in italics), not from the file's usual text; its own line stays in the chunk's text | A PDF marks no headings, only letters in a font at a place. Reports set their letter, notes and sidebars in different sizes, so one body size per file took whole paragraphs for headings. Tuned on 1,598 of DocLayNet's hand-labeled pages (196 reports, manuals, laws, patents, tenders and papers) and measured on 1,362 pages of 160 other documents: 90% of the lines taken for headings are ones, and 48% of the headings are found (papers 97% and 90%; financial reports 83% and 35%; patents, mostly scans, 87% and 18%). Text much smaller than the body's (a figure's) and a bold line whose sentence goes on below it are no headings. A numbered heading goes only under a number its own starts with, so "4.2" isn't put under "3" when "4" wasn't found, and a paper's authors, above its abstract, are no section. A wrong section misleads a search and a missed one only says less, so the rules lean to missing (Measured). Bookmarks and tags aren't read: in six government PDFs with bookmarks, 85% of those in the text were found by their looks already. Models that read a page's layout do better but need Python or Java |
| **Nothing in a PDF's table is a heading** (`pdftable.go`): tables are found by the lines drawn around their cells, by lines across the page broken at the same columns, and by rows of short cells whose edges line up | A table's bold labels ("Assets", "Minimum level") look like headings and would name the wrong section for the rows and the text after them. Leaving tables out took such labels on the tuning pages from 96 to 16; on the other documents 2.0% of the headings found are in what DocLayNet labels a table, a good part of them a note's real heading on a page labeled as one table. It costs some real headings beside or over a table (Measured) |
| **JSON read as records, within a value budget**: a file's values are decoded into a tree only up to 16 MiB and one value per 32 bytes of it (plus 1024); past either it's chunked as text. Records averaging under 400 characters share chunks, written out whole under one prefix, and a file whose records' chunks would pass the text cap is chunked as text | A decoded value costs about 100 bytes, so tiny values (`[{},{},...]`) would cost about 35 times the file. With the budget, chunking 16 MiB of JSON peaked at 170 MiB of heap (10.7 times) for records right at the budget and for an array of articles, against 100 MiB as text and 50 MiB for 16 MiB of plain text (Measured). A section per tiny record (`{"id": 1, "tag": "a"}`) would make a prefixed chunk per record, about 5 times the file, and the text cap would drop its last records. |
| **Markdown's headings found by goldmark, parsing blocks only, a 1 MiB window at a time** | A window's blocks are trusted up to the last one a parse can start at (a heading, paragraph, list, quote or HTML block whose first line holds a `>` or list marker for each quote and list item it opens), and the next window starts there. A code or HTML block still open at a window's end (goldmark takes in a line of text added after it) carries its opening line into the next window, which is all goldmark needs to read on as that block; a list or quote that fills a window restarts at one of its items, and a paragraph carries a line of plain text into the next window, which keeps goldmark inside it whatever its lines look like; otherwise the window doubles. Whole-file goldmark holds its syntax tree, 1.6 GB for a 50 MiB list and 6.2 GB with tables (Measured); windowed, finding headings took 112–270 MB on 50 MiB files of every shape tried (prose, lists, tables, one giant code block, comment or `<pre>`, one paragraph of lines that could each open another block, such as `<b>x</b>`, `2. x` or indented lines), against 128–1,730 MB for a line scanner that tracks only code fences (Measured). The exception: a code or HTML block whose first line is over 512 KiB isn't carried, so its window grows to hold it, about 1.1 GB for a 50 MiB file with a 600 KiB first line (Measured); files are at most 50 MiB, and such lines are made, not written. Chosen over a hand-written line scanner with CommonMark's fence and HTML block rules (every rule ours to keep current), and over md4c through cgo (its inline pass can't be skipped and took 3.7 GB on 50 MiB of `[`; a crash in it takes the server down). The fuzz test checks windowed against whole-file parsing; on 5,514 real Markdown files the headings were the same with 8-byte to 1 MiB windows. |
| **Where Markdown readers differ, CommonMark** | A heading right after a quote line (`> quote` then `## H`) is a heading, as CommonMark has it; Meko Cloud keeps it in the quote. Chunk ids are row ids, so a change to chunking breaks nothing, but a file indexed before it keeps its chunks until it's deleted and uploaded again: uploading the same bytes finds the document by its SHA-256 and queues it again only if it FAILED. |
| **Hybrid search on FTS5 and `vec0`**, a cross-encoder (ms-marco-MiniLM-L-6-v2) run locally, and the best 20 candidates by reciprocal-rank fusion reranked | The cross-encoder costs about 11 ms a pair (Measured): 40 candidates would take 440 ms. Without the reranker, results come back in fused order, untrimmed and without `rerank_score`, as Cloud's do. |
| **context_search keeps knowledge-base results within cosine distance 0.6** (`[knowledge_base] max_distance`), **and every keyword or hybrid match the reranker scored** | With MiniLM a paraphrase measured 0.37 to 0.51 from its chunk and unrelated chunks 0.87 to 0.99. The cutoff is for meaning alone: a name or an id matches on its words while its chunk's embedding sits far from a short query (a resume's name measured 0.65), so a match on the query's own words is kept, as Cloud keeps it. Only a reranked one: while the reranker is loading or down, a word match is any chunk sharing one of the query's words. |
| **Promoted memories are chunks too**, with a new UUID, the conversation as `document_id`, and `metadata_filters` `{source: "memory", agent_id, memory_id}`; promotion copies the memory's vector | As Cloud stores them. The memory is searchable at once. |
| **Counts as Cloud's**: `knowledge_chunk_count` is every chunk, promoted memories' too; `knowledge_base_file_count` is 1 when the datapack has a knowledge base, else 0 | Cloud counts knowledge-base sources there, not files. The REST metrics' `kb_*` fields have real file, chunk and byte counts. |
| **Conversation hits aren't reranked** | It would add the reranker's time to every `context_search`. |

## Flow

```mermaid
flowchart LR
  caller["the web UI, an agent, or meko-cli upload"] -->|"upload-url"| rest["internal/rest"]
  caller -->|"POST the file to the ticket link"| sink["upload sink"]
  sink -->|"exact size and SHA-256, dedupe"| docs[("kb_documents and knowledgebase-files/")]
  idx["indexer"] -->|"claim the oldest QUEUED"| docs
  idx -->|"extract and chunk in Go"| chunks[("kb_chunks, unembedded")]
  sweep["embedder sweep"] -->|"background batches"| emb["context engine: embedder worker"]
  sweep -->|"vectors, then FTS rows"| chunks
  search["knowledgebase_search, context_search"] -->|"KNN and FTS5"| chunks
  search -->|"query and chunk pairs"| rr["context engine: cross-encoder worker"]
```

A file is `QUEUED` when its bytes arrive, `PROCESSING` once the indexer takes it, and `COMPLETED`
in the transaction that stores its last chunk's vector, or `FAILED` with a reason (no text, a file
it can't read, a deadline of 2 minutes plus 1 a 10 MB, its bytes gone, or an error of Meko's own,
which is logged). Meko never sets Cloud's `NOT_STARTED` or `RETRY`. A file stays `PROCESSING` while
the context engine is down, since only embedding needs it. At start, `serve` puts `PROCESSING` files
back in the queue without their chunks. A `FAILED` file asked an upload link for again is queued
again; if its bytes are gone, the reply is a link to send them to (not `already_uploaded`), and
they're queued once they arrive. `meko-cli upload` waits for a file already uploaded as for a new one.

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
- `kb_chunks_vec` is a `vec0` table the store makes with the other vector tables, at the context
  engine's next hello on an older database.
- `promoted_memories.promoted_to_kb_at`: when a promoted memory's chunk became searchable.

## Ingestion (`internal/knowledge`)

| Type | Text | Chunks |
|---|---|---|
| `.txt`, `.text`, `.xml` | UTF-8 as it is, BOM dropped, CRLF and lone CR line ends read as LF | Recursive: paragraphs, lines, words, characters; 1000 / 100, less the prefix. Prefixed `Document: <title>`: a text file's first line that isn't blank when it's at most 200 characters, else (and for XML) the file's name. A text file whose opening block (its lines up to the first blank line) has 2 to 4 lines of at most 200 characters, with a blank line after it, also gets the rest of that block, URLs left out, as a meta line under the title, as JSON's (`TechCrunch · Alice · 2023-10-31`) |
| `.json` | Read in field order (`encoding/json`'s tokens) up to 16 MiB and 64 levels deep. Records are the top-level object, the objects of a top-level array, or the objects of a top-level object's one array of objects when that array holds most of its text (`{"source": …, "articles": [...]}`). A record's long strings (over 100 characters, or holding a line break) are its text with their escapes decoded, nested values `path: value` lines, and its short fields (strings of at most 100 characters, numbers, booleans) its meta line, while they fit in 200 characters; a record of short fields only has them as its text. A wrapper's short fields go on each record's meta line after the record's own, while there's room. Escaped line ends (`\r\n`, `\r`) are line breaks. Records averaging under 400 characters are packed instead, each written out whole, a blank line apart, under one prefix with the wrapper's short fields. A file that doesn't parse, isn't objects, has no text in its records (`{"results": []}`), or passes the limits (16 MiB, 64 levels, one value per 32 bytes plus 1024, the text cap) is chunked as plain text is, with the file's name as its title | As for Markdown, a prefix on every chunk: `Document: <title>`, then `Section: <record's title>` where a file has several records, then the meta line (`source: The Daily; published_at: 2023-10-02`). The title is a wrapper's title field (`title`, `name`, `headline` or `subject`); else, for a file of one record (a top-level object, an array of one, or a wrapper of one), that record's; else the file's name. A file of several records has a section per record, named by its title field (none without one), except packed records, which share one section with no `Section:` line. A wrapper's other fields, its short ones included, are a section of their own before the records |
| `.csv` | Its lines | Packed to 1000 characters less the prefix, 100 overlapping, each prefixed `Document: <file name>`; the header isn't repeated |
| `.md` | Front matter's title (a leading `---` block only when its lines read as YAML: comments, and `key: value` lines each followed by list items or indented lines, a key with spaces such as `Date Created:` counting once the block has one without); top-level ATX and setext headings as CommonMark reads them, found by `yuin/goldmark` parsing blocks only, a 1 MiB window at a time: none inside code, HTML blocks, quotes or list items. One exception: link definitions aren't read, so link definitions at the start of a paragraph under a setext underline are a heading or part of its text (`[a]: /url` then `---` is a heading `[a]: /url`, where CommonMark has a definition and a rule). A lone `</pre>`, `</script>` or `</style>` line is text, so a heading right after it counts, where commonmark.js starts an HTML block. A section holding only rules (a leading `---` that isn't front matter) makes no chunk | A section per heading, prefixed `Document: <title>` and `Section: h1 > h2` |
| `.html`, `.htm` | `golang.org/x/net/html`, without `script`, `style`, `noscript`, `template`, `svg` or `head` (but its title); block elements become line breaks | Sections at `h1`–`h6`, as for Markdown |
| `.pdf` | `ledongthuc/pdf` parses the file; Meko interprets each page's content streams itself (the library's `Page.Content()` joins a page's streams with nothing between them, which can glue two operators and panic, never opens Form XObjects, and decodes a line break after every `TJ`, which a 2-byte font turns into U+FFFD): each stream on its own, Form XObjects entered with their matrix and resources up to 10 deep, and a page or form that still fails to parse skipped (a PDF none of whose pages parse is invalid). Drawing a stream again could make the work grow far past the file's size (a form drawing itself ten times runs 10^10 times at that depth, and pages can share one content stream), so a budget bounds it: a stream's first run is free, however dense (a plot of millions of lines), and the operators of streams drawn again may number at most 16 per byte of the file plus about a million; the text cap's bytes of text; and the deadline, checked every 1024 operators. Once one is spent the reading stops at the next operator, inside the stream too (the library's interpreter can't be stopped otherwise, so a stream that inflates to gigabytes would run past the deadline), and keeps what it has. Operands, and the few PostScript words the library runs itself (`pop`, `def`, `begin`, `end`), never reach Meko, so a stream of nothing but those is read to its end. At most 1024 graphics states are saved at once (`q`), so a stream of `q`s can't fill memory; a PDF stopped by the budget before any text is invalid ("draws too much to read"), not one with no text. Each page's text in drawing order, a line break where the next piece is more than half the font size above or below, and spaces decided a line at a time by most of its pieces: from the gaps when most letters have widths; with none and most steps zero (a word's letters drawn at its start), at every step forward and the PDF's own spaces; with none and letters spread out (design tools often leave widths 0), from the PDF's own spaces plus any jump past three times the line's usual step (a column gap). A spread-out line with no spaces drawn gets only its column gaps, since a word break can't be told from a wide letter's step. Then ligatures (U+FB00–FB06) are written as their letters, and a word a line breaks with a hyphen (a lowercase letter, `-`, a line break, a lowercase letter) is joined, keeping the hyphen when the word is a compound: the text writes those two parts with a hyphen inside a line elsewhere, or the word has another hyphen on either side of the break (`state-of-` and `the-art`). Each break is decided on its own, so the words match a question's | Recursive 1000 / 100, less the prefix: `Document: <title>`, the Info dictionary's `/Title` unless it's a placeholder (`Untitled`, `(anonymous)`, `Microsoft Word - …`, a file name), else the largest text of the first page with text when it's at least 1.2 times the size of most of its letters (a title over two lines is joined), else the file's name. Then `Section: <heading> > <heading>` where the file has headings (`pdfheadings.go`): one to three lines in one style that stand out from the prose within two lines after them, with their text under them and not beside them, less captions, anything in a table, bold words in a paragraph, contents entries, list items, addresses, names and lines that repeat at one height across pages. A heading is under the one before it when its number is deeper (`3.1` under `3`), else when it's smaller or less marked. The document's title, and an unnumbered line that over half of the text would be under (a cover's date), are in no path. A file with no headings, with over 262,144 lines, or whose chunks would pass the text cap gets the title only |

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

1. Embed the query, ahead of the sweeps' batches.
2. Take the nearest `max(20, limit)` chunks by cosine, and as many keyword hits: the query's words
   less stop words, OR'd, Porter-stemmed by FTS5; once the knowledge base holds 1000 chunks, words
   in half or more of them are dropped, as BM25 weighs them at nothing. Each keyword hit gets its
   distance too.
3. Merge: `semantic`, `keyword`, or `hybrid` (found both ways), ordered by reciprocal-rank fusion,
   which adds a hybrid's two ranks' shares, so it usually comes first (with a pool past about 60, a
   hybrid ranked low in both lists can fall below one list's best).
4. The cross-encoder scores the best `max(20, limit)`; `rerank_score` is the sigmoid of its logit.
5. Keep results while each scores at least 0.3 of the one before and of the best, and at least one.

As in Cloud, `limit` widens the pool but doesn't cap the reply. `context_search` then keeps the
results within cosine distance 0.6, and past it any keyword or hybrid match the reranker scored
(an unranked word match is any chunk sharing one of the query's words, so it isn't kept). Each search scan takes one of the store's search slots.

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
| `knowledgebase_search` with 10 MB of files | p50 433 ms, p95 735 ms |
| `knowledgebase_search` with 50 MB (61,629 chunks) | p50 688 ms, p95 907 ms |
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

The reranker costs about 11 ms per pair of a query and a 1000-character chunk, whatever the
batch size (4, 8, 16 or 40): 10 pairs took about 180 ms, 20 about 260 ms, 40 about 440 ms. It
loads in about 1.4 s. It scores a paraphrase that shares no words with the text
as unrelated: "how do I revert a broken deployment?" got a logit of −11 against a chunk about rolling
back a bad release, which "how do I undo a bad release?" got 0.999 against.

## Tests

In `make test` on Linux and macOS:

- **knowledge**: each type's extraction (PDFs made in the test: several content streams on a page, Form XObjects nested and self-drawing, a form that draws itself ten times stopped by the budget, a dense figure read whole on a page and in a form, a dense form drawing itself and pages sharing a dense stream stopped, a stream inflating far past the file stopped at the deadline, a malformed form or page, a 2-byte font, a line drawn in several `TJ`s; headings by number, size, capitals and italics, the lines that stand out but aren't ones, and tables with and without drawn lines; and `testdata/writers`, the same text from several PDF writers and a scanned page), chunk sizes and overlap, section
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
