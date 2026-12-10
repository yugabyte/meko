/**
 * The review's algorithm, as the agent-k reviewer runs it (`multi.go`, `score.go`, `validate.go`):
 * merging what the passes report into candidates, the refutation gate a scorer has to pass to drop
 * one, which candidates survive scoring, and which of those can be shown on the change's diff.
 * Then Kode's own last step: a round's write-up folded into the findings it kept (`applyWriteup`),
 * and those findings as the task is given them (`taskFindings`).
 */
import { MIN_SWEEPS, foldedInto, mergedIntoText, noCounts, SEVERITIES, type CodeReviewFinding, type GotchaCredit, type SeverityCounts } from '../../shared/codereview.js';
import { anchorsLine } from './diff.js';
import type { Candidate, Diff, Finding, PassReport, ScoreReport, Tier, Writeup } from './types.js';

/** The tier each scorer runs on: the cloud's scorers run on the small model. */
export const SCORER_TIER: Tier = 'small';

/**
 * The tier a round's write-up runs on: its text is the first account of the code a person reads,
 * and it decides which findings are one problem. It runs at the tier's own effort under every
 * strategy: a strategy's effort (`Pass.effort`) is for finding more, and the write-up finds nothing.
 */
export const WRITEUP_TIER: Tier = 'large';

/**
 * The most scorers started at once: a round can have dozens of candidates, so they run in batches
 * of this many, each batch once the one before has finished (a sweep's passes all start at once).
 */
export const SCORE_BATCH = 5;

/** How many times a review asks again for the steps left unreported, before it goes on without them. */
export const ASK_AGAIN = 1;

/**
 * The confidence an unverified candidate needs to survive (REVIEW_MIN_CONFIDENCE). Confirmed ones
 * survive whatever their confidence, and refuted ones go whatever theirs.
 */
export const MIN_CONFIDENCE = 50;

/** A finding's comment is cut here (`maxCommentBytes`): long ones are the model narrating, not reporting. */
export const MAX_COMMENT_BYTES = 4000;

/** How close a later sweep's finding may land to an earlier one and still be the same subject. */
export const NEAR_LINES = 3;

function rank(severity: string): number {
  const i = SEVERITIES.indexOf(severity as (typeof SEVERITIES)[number]);
  return i < 0 ? SEVERITIES.length : i;
}

/** Any of `cands` is in `f`'s file within NEAR_LINES of it. */
export function nearAny(cands: Candidate[], f: Finding): boolean {
  return cands.some((c) => c.finding.file === f.file && Math.abs(c.finding.line - f.line) <= NEAR_LINES);
}

/**
 * Merges one sweep's reports into the candidates the earlier sweeps produced, keyed by file and
 * line, and counts how many it added that are new: not on or near a line an earlier sweep raised.
 *
 * Two passes on one line is corroboration, so the pass is named rather than the finding dropped
 * (once, however many findings it landed there), the worse severity and the fuller comment are
 * kept, and gotcha credits union. A later sweep landing exactly on an earlier candidate's line adds
 * nothing to it, not even its pass name: that pass was shown the earlier finding, so naming it would
 * read to the scorer as an independent reviewer agreeing. A near one is its own candidate (it may be
 * a second bug a line away) but doesn't count as new.
 */
export function mergeSweep(cands: Candidate[], reports: PassReport[], sweep: number): { candidates: Candidate[]; added: number } {
  const key = (file: string, line: number) => `${line}\0${file}`;
  const index = new Map<string, number>();
  cands.forEach((c, i) => index.set(key(c.finding.file, c.finding.line), i));
  const earlier = cands.length;
  const out: Candidate[] = cands.map((c) => ({ ...c, finding: { ...c.finding, gotchas: [...c.finding.gotchas], quotes: { ...c.finding.quotes } }, passes: [...c.passes] }));
  let added = 0;
  for (const r of reports) {
    for (const raw of r.findings) {
      const f: Finding = { ...raw, file: raw.file.trim().replace(/^(\.\/)+/, ''), gotchas: [...raw.gotchas], quotes: { ...raw.quotes } };
      const k = key(f.file, f.line);
      const i = index.get(k);
      if (i === undefined) {
        index.set(k, out.length);
        out.push({ finding: f, passes: [r.pass], sweep, score: 0, reason: '', verdict: null, refuted: false, scored: false });
        if (!nearAny(out.slice(0, earlier), f)) added++;
        continue;
      }
      const c = out[i];
      if (c.sweep < sweep) continue;
      if (!c.passes.includes(r.pass)) c.passes.push(r.pass);
      for (const id of f.gotchas) {
        if (!c.finding.gotchas.includes(id)) c.finding.gotchas.push(id);
        if (!c.finding.quotes?.[id] && f.quotes?.[id]) c.finding.quotes = { ...c.finding.quotes, [id]: f.quotes[id] };
      }
      if (rank(f.severity) < rank(c.finding.severity)) c.finding.severity = f.severity;
      if (f.comment.length > c.finding.comment.length) c.finding.comment = f.comment;
    }
  }
  return { candidates: out, added };
}

/**
 * A verdict may drop a finding only with a stated fact and a list of what was opened to find it.
 * "refuted" alone is a word the model can produce without doing anything; either part missing and
 * the verdict counts as unverified, which keeps the finding.
 */
export function refuted(verdict: string, refutation: string, read: string[]): boolean {
  return verdict === 'refuted' && refutation.trim() !== '' && read.length > 0;
}

/** Records a scorer's answer on its candidate. */
export function applyScore(c: Candidate, s: ScoreReport): void {
  c.score = s.confidence;
  c.reason = s.reason.trim();
  c.verdict = s.verdict;
  c.refuted = refuted(s.verdict, s.refutation, s.read);
  c.scored = true;
}

/**
 * The candidates that survive scoring, strongest first. Refuting drops a finding; one the scorer
 * confirmed is kept whatever its confidence; one it couldn't settle either way is kept at `min` or
 * above, the only place a confidence threshold does more good than harm. An unscored candidate is
 * kept: the process failing isn't evidence against the finding.
 */
export function keepScored(cands: Candidate[], min = MIN_CONFIDENCE): Candidate[] {
  const out = cands.filter((c) => {
    if (!c.scored) return true;
    if (c.refuted) return false;
    if (c.verdict === 'confirmed') return true;
    return c.score >= min;
  });
  // Array.prototype.sort is stable.
  return out.sort((a, b) => b.score - a.score);
}

/** Why `validate` didn't keep a candidate, in validate.go's words. */
export type WithheldReason = 'empty comment' | 'file is not changed by this change' | 'line is outside the diff' | 'over the comment limit';

/**
 * The candidates that can be shown on the change's diff, worst first, at most `maxFindings`: a
 * finding's file has to be one the change touches and its line inside a hunk, since the model's
 * output is derived from text the change's author controls and has to be checked rather than
 * trusted. The rest are withheld with the reason. Comments over MAX_COMMENT_BYTES are cut.
 */
export function validate(cands: Candidate[], diff: Diff, maxFindings = 100): { post: Candidate[]; withheld: { candidate: Candidate; reason: WithheldReason }[] } {
  const post: Candidate[] = [];
  const withheld: { candidate: Candidate; reason: WithheldReason }[] = [];
  const sorted = [...cands].sort((a, b) => rank(a.finding.severity) - rank(b.finding.severity));
  for (const c of sorted) {
    const comment = c.finding.comment.trim();
    const file = diff.files.find((f) => f.path === c.finding.file);
    let reason: WithheldReason | null = null;
    if (!comment) reason = 'empty comment';
    else if (!file) reason = 'file is not changed by this change';
    else if (!anchorsLine(file, c.finding.line)) reason = 'line is outside the diff';
    else if (maxFindings > 0 && post.length >= maxFindings) reason = 'over the comment limit';
    if (reason) {
      withheld.push({ candidate: c, reason });
      continue;
    }
    const cut = Buffer.byteLength(comment) > MAX_COMMENT_BYTES
      ? `${Buffer.from(comment).subarray(0, MAX_COMMENT_BYTES).toString('utf8').replace(/�+$/, '')}\n\n[truncated]`
      : comment;
    post.push({ ...c, finding: { ...c.finding, comment: cut } });
  }
  return { post, withheld };
}

/**
 * Whether another sweep follows the one just merged (`sweep`, which added `added` new candidates):
 * while the depth allows and, from MinSweeps (min(2, depth)) on, the last sweep added something new.
 */
export function moreSweeps(depth: number, sweep: number, added: number): boolean {
  return sweep < depth && (sweep < Math.min(MIN_SWEEPS, depth) || added > 0);
}

/** A candidate's credits, with the quote each was given (`Finding.quotes`). */
export function findingCredits(f: Finding): GotchaCredit[] {
  return f.gotchas.map((id) => ({ id, quote: f.quotes?.[id] ?? '' }));
}

/**
 * A round's verdict on its candidates: the scorers' answers applied (`scores`, by candidate number
 * from 1), the ones that survive scoring (`keepScored`, when the strategy scores), then Validate.
 * Every candidate becomes a finding keyed `<round>:<number>`, kept or dropped with the reason. The
 * candidates are changed in place (their scores).
 */
export function judgeRound(o: { round: number; cands: Candidate[]; scores: Map<number, ScoreReport>; diff: Diff; scored: boolean }): CodeReviewFinding[] {
  const { round, cands, scores } = o;
  cands.forEach((c, i) => {
    const s = scores.get(i + 1);
    if (s) applyScore(c, s);
  });
  const kept = o.scored ? keepScored(cands, MIN_CONFIDENCE) : cands;
  // validate gives back copies of what it posts, and the candidates themselves for what it withholds.
  const { withheld } = validate(kept, o.diff);
  const out = new Set(withheld.map((w) => w.candidate));
  const post = kept.filter((c) => !out.has(c));
  const dropReason = new Map<Candidate, string>(withheld.map((w) => [w.candidate, w.reason]));
  for (const c of cands) {
    if (post.includes(c) || dropReason.has(c)) continue;
    dropReason.set(c, c.refuted ? 'refuted' : `confidence below ${MIN_CONFIDENCE}`);
  }
  return cands.map((c, i): CodeReviewFinding => {
    const s = scores.get(i + 1);
    return {
      key: `${round}:${i + 1}`, round, sweep: c.sweep, file: c.finding.file, line: c.finding.line, severity: c.finding.severity, comment: c.finding.comment,
      passes: c.passes, gotchas: c.finding.gotchas, credits: findingCredits(c.finding), verdict: c.verdict, confidence: c.scored ? c.score : null,
      reason: s ? (s.verdict === 'refuted' ? s.refutation : s.reason) : null, kept: post.includes(c), dropped: post.includes(c) ? null : dropReason.get(c) ?? null, outcome: null,
    };
  });
}

/**
 * The passes' summaries worth showing: "LGTM" is silence, and identical text from two passes is one
 * note (they overlap at the edges by design). One note reads as prose; several as a list.
 */
export function mergeNotes(reports: PassReport[]): string {
  const parts: string[] = [];
  const seen = new Set<string>();
  for (const r of reports) {
    const s = r.summary.trim();
    if (!s || s.replace(/^[. ]+|[. ]+$/g, '').toLowerCase() === 'lgtm') continue;
    const k = s.toLowerCase();
    if (seen.has(k)) continue;
    seen.add(k);
    parts.push(s.replaceAll('\n', ' '));
  }
  if (parts.length <= 1) return parts[0] ?? '';
  return parts.map((p) => `- ${p}`).join('\n');
}

/** How many findings of each severity. */
export function countsOfFindings(findings: Pick<CodeReviewFinding, 'severity'>[]): SeverityCounts {
  const counts = noCounts();
  for (const f of findings) counts[f.severity]++;
  return counts;
}

/**
 * Folds a round's write-up into the findings it kept (`findings`: the round's, as `judgeRound` gave
 * them, changed in place). Each problem's first finding stands for it: it takes the write-up's
 * words, the worst severity of the problem's findings, and their gotcha credits. The others are
 * dropped as the same problem (`mergedInto`), so the counts, the task's prompt and the outcomes
 * have one finding for each problem; they keep their own text, which the panel shows under it and
 * the task still gets. The write-up decides the words and the grouping, and nothing else: a key it
 * names that isn't a kept finding of the round is skipped (`checkWriteup` refuses such a write-up).
 */
export function applyWriteup(findings: CodeReviewFinding[], writeup: Writeup): void {
  const kept = new Map(findings.filter((f) => f.kept).map((f) => [f.key, f]));
  for (const p of writeup.problems) {
    const [main, ...rest] = p.findings.map((k) => kept.get(k)).filter((f): f is CodeReviewFinding => !!f);
    if (!main) continue;
    main.title = p.title;
    main.happens = p.happens;
    main.fix = p.fix;
    main.unsure = p.unsure;
    for (const f of rest) {
      if (rank(f.severity) < rank(main.severity)) main.severity = f.severity;
      for (const c of f.credits) {
        if (main.gotchas.includes(c.id)) continue;
        main.gotchas.push(c.id);
        main.credits.push(c);
      }
      f.kept = false;
      f.dropped = mergedIntoText(main.key);
      f.mergedInto = main.key;
    }
  }
}

const oneLine = (s: string) => s.trim().replace(/\s*\n\s*/g, ' ');

/** `:12` for a line in `file`, else the whole place. */
const placeIn = (file: string, f: Pick<CodeReviewFinding, 'file' | 'line'>) => (f.file === file ? `:${f.line}` : `${f.file}:${f.line}`);

/**
 * A round's kept findings as the task is given them (`{{findings}}`), a line for each, by its key,
 * the worst first. One with a write-up leads with it, then names the other places of the same
 * problem, and keeps what the passes wrote under it: their comments hold the file and line
 * citations the task checks the finding against. The user's note follows the finding it's on.
 */
export function taskFindings(round: CodeReviewFinding[]): string {
  // Array.prototype.sort is stable: findings of one severity stay in the order they were raised.
  return round.filter((f) => f.kept).sort((a, b) => rank(a.severity) - rank(b.severity)).map((f) => {
    const gotchas = f.gotchas.length ? ` (Meko gotcha ${f.gotchas.join(', ')})` : '';
    const note = f.you?.note ? `\n  - The user's note: ${oneLine(f.you.note)}` : '';
    const head = `- [${f.key}] \`${f.file}:${f.line}\``;
    if (!f.title) return `${head} **${f.severity}**${gotchas}: ${f.comment.trim()}${note}`;
    const folded = foldedInto(round, f);
    const also = folded.length ? ` (also ${folded.map((x) => placeIn(f.file, x)).join(', ')})` : '';
    const unsure = f.unsure ? `\n  - Not checked: ${oneLine(f.unsure)}` : '';
    const passes = [f, ...folded].map((x) => `\n    - \`${x.file}:${x.line}\` (${x.passes.join(', ')}): ${oneLine(x.comment)}`).join('');
    return `${head}${also} **${f.severity}**${gotchas}: ${f.title}${/[.!?]$/.test(f.title) ? '' : '.'} ${oneLine(f.happens ?? '')} Fix: ${oneLine(f.fix ?? '')}${unsure}${note}\n  - From the review's passes:${passes}`;
  }).join('\n');
}
