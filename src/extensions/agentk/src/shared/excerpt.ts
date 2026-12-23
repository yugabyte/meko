/** Showing part of a long text: its start (`clip`), or around a search's words (`excerpt`). */

/** Cuts text to at most `max` characters, at a word when there is one near the end. */
export function clip(text: string, max: number): string {
  const t = text.replace(/\s+/g, ' ').trim();
  if (t.length <= max) return t;
  const cut = t.slice(0, max - 1);
  const space = cut.lastIndexOf(' ');
  return `${space > max * 0.6 ? cut.slice(0, space) : cut}…`;
}

/** Common words that say nothing about where in a text a task is answered. */
const EXCERPT_STOP = new Set(('the and for are was were how what when where which who why does did can could should would '
  + 'will has have had not this that these those with from into about our your their its you').split(' '));

/**
 * At most `max` characters of text, on one line, around where it holds the most of the query's words:
 * a knowledge-base item is a file's text, and what the search found can be far from its start.
 */
export function excerpt(text: string, query: string, max: number): string {
  const t = text.replace(/\s+/g, ' ').trim();
  if (t.length <= max) return t;
  const words = (s: string) => [...s.matchAll(/[\p{L}\p{N}]+/gu)].map((m) => ({ from: m.index, to: m.index + m[0].length, word: m[0].toLowerCase() }));
  const asked = new Set(words(query).map((w) => w.word).filter((w) => w.length > 2 && !EXCERPT_STOP.has(w)));
  const found = words(t).filter((w) => asked.has(w.word));
  const count = new Map<string, number>();
  for (const w of found) count.set(w.word, (count.get(w.word) ?? 0) + 1);
  let best = { score: 0, from: 0, to: 0 };
  found.forEach((first, i) => {
    const seen = new Set<string>();
    let score = 0;
    let to = first.to;
    for (let j = i; j < found.length && found[j].to - first.from <= max - 2; j++) {
      if (seen.has(found[j].word)) continue;
      seen.add(found[j].word);
      score += 1 / count.get(found[j].word)!; // the fewer places a word is in, the more it says
      to = found[j].to;
    }
    if (score > best.score + 1e-9) best = { score, from: first.from, to };
  });
  let start = Math.max(0, Math.floor((best.from + best.to - max) / 2));
  if (!best.score || start === 0) return clip(t, max);
  while (start < best.from && t[start - 1] !== ' ') start++; // at a word
  return `…${clip(t.slice(start), max - 1)}`;
}
