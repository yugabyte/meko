-- Search by document: each finished file and each promoted memory has a card (a short description,
-- embedded as one vector) and its words indexed whole, beside its chunks.
-- Migrations are append-only: never edit one that has shipped.

-- A file's card is its title, facts and first 600 characters; a promoted memory's is its whole text.
-- embedded is 0 until its vector is in kb_cards_vec (vectors.go). A file is COMPLETED only once its
-- card and its chunks are embedded. AUTOINCREMENT: a rowid is never reused, so a vector embedded for
-- a card deleted meanwhile can't land on another.
CREATE TABLE kb_cards (
  rowid          INTEGER PRIMARY KEY AUTOINCREMENT,
  datapack_id    TEXT NOT NULL REFERENCES datapacks(id) ON DELETE CASCADE,
  document_rowid INTEGER UNIQUE REFERENCES kb_documents(rowid) ON DELETE CASCADE,
  promoted_rowid INTEGER UNIQUE REFERENCES promoted_memories(rowid) ON DELETE CASCADE,
  text           TEXT NOT NULL,
  embedded       INTEGER NOT NULL DEFAULT 0,
  CHECK ((document_rowid IS NULL) != (promoted_rowid IS NULL))
) STRICT;
CREATE INDEX kb_cards_pending ON kb_cards(rowid) WHERE embedded = 0;
CREATE INDEX kb_cards_datapack ON kb_cards(datapack_id);

-- Keyword search over whole files, keyed by the card's rowid. title is a file's title and facts, body
-- its text; a promoted memory has no title. Only the index is kept, not the text. Its words aren't
-- stemmed, unlike kb_chunks_fts's: whole files hold so many words that stems match too many of them.
CREATE VIRTUAL TABLE kb_docs_fts USING fts5(
  datapack_id, title, body, content='', contentless_delete=1, tokenize='unicode61'
);
CREATE TRIGGER kb_docs_fts_ad AFTER DELETE ON kb_cards BEGIN
  DELETE FROM kb_docs_fts WHERE rowid = old.rowid;
END;

-- How many of a chunk's first bytes are the lines naming its document, and how many after them repeat
-- the end of the chunk before, for putting a file's text back together. NULL: indexed before this.
ALTER TABLE kb_chunks ADD COLUMN prefix_bytes INTEGER;
ALTER TABLE kb_chunks ADD COLUMN overlap_bytes INTEGER;

-- Memories promoted before this get their cards now, for the embedder sweep to embed. Files indexed
-- before this get theirs from the indexer, which reads them again.
INSERT INTO kb_cards(datapack_id, promoted_rowid, text)
SELECT datapack_id, rowid, text FROM promoted_memories;
INSERT INTO kb_docs_fts(rowid, datapack_id, title, body)
SELECT rowid, datapack_id, '', text FROM kb_cards;
