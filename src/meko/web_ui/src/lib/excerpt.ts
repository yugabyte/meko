// Common words that say nothing about where in a text a question is answered.
const STOP = new Set(
  (
    "the and for are was were how what when where which who why does did can could should would will has have had " +
    "not this that these those with from into about our your their its you"
  ).split(" "),
);

const words = (s: string) =>
  [...s.matchAll(/[\p{L}\p{N}]+/gu)].map((m) => ({ from: m.index, to: m.index + m[0].length, word: m[0].toLowerCase() }));

/**
 * About max characters of a long text, on one line so a limit on lines can't hide the match, around where it holds the most of the query's words, with "…"
 * where some is left out: a search result can be a file's text, and what was found far from its start.
 */
export function excerpt(text: string, query: string, max: number): string {
  const line = text.replace(/\s+/g, " ").trim();
  if (line.length <= max) return line;
  const asked = new Set(words(query).map((w) => w.word).filter((w) => w.length > 2 && !STOP.has(w)));
  const found = words(line).filter((w) => asked.has(w.word));
  const count = new Map<string, number>();
  for (const w of found) count.set(w.word, (count.get(w.word) ?? 0) + 1);
  let best = { score: 0, from: 0, to: 0 };
  found.forEach((first, i) => {
    const seen = new Set<string>();
    let score = 0;
    let to = first.to;
    for (let j = i; j < found.length && found[j].to - first.from <= max; j++) {
      if (seen.has(found[j].word)) continue;
      seen.add(found[j].word);
      score += 1 / count.get(found[j].word)!; // the fewer places a word is in, the more it says
      to = found[j].to;
    }
    if (score > best.score + 1e-9) best = { score, from: first.from, to };
  });
  let start = Math.max(0, Math.floor((best.from + best.to - max) / 2));
  while (start > 0 && start < best.from && line[start - 1] !== " ") start++; // at a word
  const end = Math.min(line.length, start + max);
  return (start > 0 ? "…" : "") + line.slice(start, end).trim() + (end < line.length ? "…" : "");
}
