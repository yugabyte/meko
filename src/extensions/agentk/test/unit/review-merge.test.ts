import { describe, expect, it } from 'vitest';
import type { CodeReviewFinding } from '../../src/shared/codereview.js';
import { applyScore, applyWriteup, countsOfFindings, keepScored, mergeNotes, mergeSweep, refuted, taskFindings, validate } from '../../src/server/review/merge.js';
import type { Candidate, Diff, FileChange, Finding, PassReport } from '../../src/server/review/types.js';

const f = (file: string, line: number, severity: Finding['severity'], comment: string, gotchas: string[] = []): Finding => ({ file, line, severity, comment, gotchas });
const report = (pass: string, findings: Finding[], summary = 'LGTM'): PassReport => ({ pass, round: 1, sweep: 1, summary, findings });
const cand = (over: Partial<Candidate> = {}): Candidate => ({
  finding: f('a.go', 3, 'major', 'bug'), passes: ['diff'], sweep: 1, score: 0, reason: '', verdict: null, refuted: false, scored: false, ...over,
});

describe('merging the passes', () => {
  it('keys on file and line: one candidate per line, corroborated, worst severity and fuller comment kept, gotchas and their quotes unioned', () => {
    const { candidates, added } = mergeSweep([], [
      report('guide', [{ ...f('./a.go', 3, 'minor', 'x', ['MG-1', 'MG-2']), quotes: { 'MG-1': 'one', 'MG-2': 'two' } }, f('a.go', 3, 'major', 'again from guide')]),
      report('diff', [{ ...f('a.go', 3, 'blocker', 'the longest comment of all', ['MG-2', 'MG-3']), quotes: { 'MG-2': 'two again', 'MG-3': 'three' } }]),
      report('claims', [f('b.go', 1, 'minor', 'other')]),
    ], 1);
    expect(added).toBe(2);
    expect(candidates).toHaveLength(2);
    expect(candidates[0]).toMatchObject({
      passes: ['guide', 'diff'],
      finding: {
        file: 'a.go', line: 3, severity: 'blocker', comment: 'the longest comment of all', gotchas: ['MG-1', 'MG-2', 'MG-3'],
        quotes: { 'MG-1': 'one', 'MG-2': 'two', 'MG-3': 'three' },
      },
    });
  });

  // TestMergeSweepDoesNotCountAnEchoAsNew
  it("doesn't let a later sweep's echo change an earlier candidate or count a near one as new", () => {
    const earlier = mergeSweep([], [report('diff', [f('a.go', 10, 'minor', 'x')])], 1).candidates;
    const { candidates, added } = mergeSweep(earlier, [report('claims', [
      f('a.go', 10, 'blocker', 'the same thing at greater length'),
      f('a.go', 12, 'major', 'near'),
      f('a.go', 50, 'major', 'far'),
      f('b.go', 10, 'major', 'other file'),
    ])], 2);
    expect(added).toBe(2);
    expect(candidates).toHaveLength(4);
    expect(candidates[0]).toMatchObject({ passes: ['diff'], finding: { severity: 'minor', comment: 'x' } });
    expect(candidates.map((c) => c.sweep)).toEqual([1, 2, 2, 2]);
  });
});

describe('scoring', () => {
  it.each([
    ['refuted', 'the guard at a.go:9', ['a.go:1-20'], true],
    ['refuted', '', ['a.go:1-20'], false],
    ['refuted', 'the guard at a.go:9', [], false],
    ['confirmed', 'x', ['a.go'], false],
  ])('%s with refutation %j and read %j drops it: %s', (verdict, refutation, read, want) => {
    expect(refuted(verdict, refutation, read)).toBe(want);
  });

  it('keeps confirmed, unverified at 50 or above and unscored candidates, drops refuted ones, strongest first', () => {
    const scored = (verdict: 'refuted' | 'confirmed' | 'unverified', confidence: number, comment: string) => {
      const c = cand({ finding: f('a.go', 1, 'major', comment) });
      applyScore(c, { read: ['a.go:1-9'], refutation: verdict === 'refuted' ? 'a.go:4 guards it' : '', verdict, confidence, reason: ' r ' });
      return c;
    };
    const kept = keepScored([
      scored('confirmed', 10, 'confirmed low'),
      scored('unverified', 49, 'unverified below'),
      scored('unverified', 50, 'unverified at'),
      scored('refuted', 90, 'refuted high'),
      cand({ finding: f('a.go', 1, 'minor', 'unscored') }),
      scored('confirmed', 80, 'confirmed high'),
    ]);
    expect(kept.map((c) => c.finding.comment)).toEqual(['confirmed high', 'unverified at', 'confirmed low', 'unscored']);
    expect(kept[0].reason).toBe('r');
  });
});

describe('validating against the diff', () => {
  const file = (path: string, anchors: number[]): FileChange => ({
    path, oldPath: null, status: 'modified', additions: 1, deletions: 0, patch: '', withheld: '', anchors, baseRanges: [], symbols: [],
    patchPath: null, deleted: false,
  });
  const diff: Diff = { files: [file('a.go', [10, 11, 12]), file('b.go', [1])], patch: '', inline: true, mergeBase: { ref: 'origin/main', sha: 'x' } };

  // TestValidateDropsFindingsGitHubWouldReject, TestValidateCapKeepsWorstFirst
  it('withholds what has no place on the diff, worst first up to the cap', () => {
    const { post, withheld } = validate([
      cand({ finding: f('a.go', 10, 'minor', 'minor one') }),
      cand({ finding: f('a.go', 11, 'blocker', 'blocker one') }),
      cand({ finding: f('a.go', 12, 'major', '  ') }),
      cand({ finding: f('c.go', 1, 'major', 'not changed') }),
      cand({ finding: f('a.go', 99, 'major', 'outside') }),
      cand({ finding: f('b.go', 1, 'major', 'major one') }),
    ], diff, 2);
    expect(post.map((c) => c.finding.comment)).toEqual(['blocker one', 'major one']);
    expect(withheld.map((w) => [w.candidate.finding.comment.trim(), w.reason])).toEqual([
      ['', 'empty comment'],
      ['not changed', 'file is not changed by this change'],
      ['outside', 'line is outside the diff'],
      ['minor one', 'over the comment limit'],
    ]);
  });

  it('cuts a comment over the limit', () => {
    const { post } = validate([cand({ finding: f('b.go', 1, 'major', 'x'.repeat(5000)) })], diff);
    expect(post[0].finding.comment).toBe(`${'x'.repeat(4000)}\n\n[truncated]`);
  });
});

describe("the passes' notes", () => {
  it.each([
    [['LGTM', 'lgtm.', ''], ''],
    [['LGTM', 'The migration has no down step.'], 'The migration has no down step.'],
    [['One\nline.', 'one\nline.', 'Two.'], '- One line.\n- Two.'],
  ])('%j merge to %j', (summaries, want) => {
    expect(mergeNotes(summaries.map((s, i) => report(`p${i}`, [], s)))).toBe(want);
  });
});

describe("a round's write-up", () => {
  const finding = (key: string, line: number, severity: CodeReviewFinding['severity'], over: Partial<CodeReviewFinding> = {}): CodeReviewFinding => ({
    key, round: 1, sweep: 1, file: 'src/p.ts', line, severity, comment: `What ${key} says.`, passes: ['diff'], gotchas: [], credits: [], verdict: 'confirmed', confidence: 75,
    reason: null, kept: true, dropped: null, outcome: null, ...over,
  });

  it('makes one finding of each problem, with the worst severity and every credit, and gives the task what the passes wrote under it', () => {
    const findings = [
      finding('1:1', 191, 'minor', { passes: ['guide'] }),
      finding('1:2', 195, 'major', { passes: ['claims'], gotchas: ['MG-2'], credits: [{ id: 'MG-2', quote: 'q' }], comment: 'Two\n  lines.' }),
      finding('1:3', 218, 'minor', { you: { dismissed: false, note: 'Keep the\nlonger name.' } }),
      finding('1:4', 9, 'blocker', { kept: false, dropped: 'refuted' }),
      finding('1:5', 4, 'minor', { file: 'src/q.ts' }),
    ];
    applyWriteup(findings, {
      what: '', where: [], notes: '',
      problems: [
        // A refuted finding, or a key the round doesn't have, isn't one the write-up can bring in.
        { title: 'The loop skips the first item', happens: 'The count is one short.', fix: 'Start at zero.', unsure: 'What the caller passes.', findings: ['1:1', '1:2', '1:4', '9:9', '1:5'] },
        { title: 'The total is named twice.', happens: 'A reader takes them for two.', fix: 'Keep one name.', unsure: '', findings: ['1:3'] },
      ],
    });
    expect(findings[0]).toMatchObject({
      kept: true, severity: 'major', title: 'The loop skips the first item', happens: 'The count is one short.', fix: 'Start at zero.', unsure: 'What the caller passes.',
      gotchas: ['MG-2'], credits: [{ id: 'MG-2', quote: 'q' }], passes: ['guide'],
    });
    expect(findings[1]).toMatchObject({ kept: false, dropped: 'the same problem as 1:1', mergedInto: '1:1', severity: 'major' });
    expect(findings[3]).toMatchObject({ kept: false, dropped: 'refuted' });
    expect(findings[3].mergedInto).toBeUndefined();
    expect(countsOfFindings(findings.filter((f) => f.kept))).toEqual({ blocker: 0, major: 1, minor: 1 });
    expect(taskFindings(findings)).toBe([
      '- [1:1] `src/p.ts:191` (also :195, src/q.ts:4) **major** (Meko gotcha MG-2): The loop skips the first item. The count is one short. Fix: Start at zero.',
      '  - Not checked: What the caller passes.',
      "  - From the review's passes:",
      '    - `src/p.ts:191` (guide): What 1:1 says.',
      '    - `src/p.ts:195` (claims): Two lines.',
      '    - `src/q.ts:4` (diff): What 1:5 says.',
      '- [1:3] `src/p.ts:218` **minor**: The total is named twice. A reader takes them for two. Fix: Keep one name.',
      "  - The user's note: Keep the longer name.",
      "  - From the review's passes:",
      '    - `src/p.ts:218` (diff): What 1:3 says.',
    ].join('\n'));
  });

  it('leaves a round without one as the passes wrote it, the worst first', () => {
    const findings = [
      finding('1:1', 7, 'minor'), finding('1:2', 2, 'blocker', { gotchas: ['MG-3'], you: { dismissed: false, note: 'Check the caller.' } }), finding('1:3', 4, 'minor', { kept: false, dropped: 'refuted' }),
    ];
    expect(taskFindings(findings)).toBe("- [1:2] `src/p.ts:2` **blocker** (Meko gotcha MG-3): What 1:2 says.\n  - The user's note: Check the caller.\n- [1:1] `src/p.ts:7` **minor**: What 1:1 says.");
  });
});
