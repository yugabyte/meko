import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { DESCRIBE_INTERRUPTED, REVIEW_LEFT_CODE, type CodeReviewDetail, type CodeReviewFinding, type CodeReviewSummary } from '../../src/shared/codereview';
import type { Session } from '../../src/shared/types';
import { FindingRow } from '../../src/web/components/ReviewFindings.js';
import { canRunReview, findingGroups, findingsAutoOpen, findingsCountsText, findingsReviewing, latestWriteup, placeNames, reviewBadge, reviewNotes, stageChipText, withOverride } from '../../src/web/util.js';

describe('stageChipText', () => {
  const review = (state: CodeReviewSummary['state'], detail: string | null, onDemand = false) => ({ state, detail, onDemand }) as CodeReviewSummary;
  it.each([
    ['code', null, null, 'Code'],
    ['code', 'describing', null, 'Code Review'],
    ['code', 'sweeping', null, 'Code Review'],
    ['code', 'triage', null, 'Code Review'],
    ['code', 'fixing', null, 'Code Review'],
    ['code', 'failed', 'no review pass reported', 'Code Review'],
    ['code', 'cancelled', 'you cancelled it', 'Code Review'],
    // Cancelled by leaving Code: it doesn't hold the next Open PR, which starts a new review.
    ['code', 'cancelled', REVIEW_LEFT_CODE, 'Code'],
    ['code', 'done', null, 'Code'],
    ['review', 'done', null, 'Pull Request'],
    // One the user ran holds nothing: the task stays in Code with its Open PR.
    ['code', 'sweeping', 'on demand', 'Code'],
    ['code', 'failed', 'on demand', 'Code'],
  ] as const)('in %s with a %s review (%s) reads %s', (stage, state, detail, text) => {
    const onDemand = detail === 'on demand';
    expect(stageChipText({ stage, codeReview: state ? review(state, onDemand ? null : detail, onDemand) : null } as Session)).toBe(text);
  });
});

describe('canRunReview', () => {
  const s = (over: Partial<Session>) => ({ kind: 'task', stage: 'code', prNumber: null, codeReview: null, status: 'idle', busy: false, ...over }) as Session;
  const review = (state: CodeReviewSummary['state']) => ({ state, detail: null }) as CodeReviewSummary;
  it.each([
    ['a task in Code', s({}), { offered: true, ready: true, wait: null }],
    ['mid-turn', s({ status: 'working' }), { offered: true, ready: false, wait: "After Kode's turn" }],
    ['waiting on the user', s({ status: 'needs_input' }), { offered: true, ready: false, wait: 'Answer Kode in the terminal first' }],
    ['exited', s({ status: 'exited' }), { offered: true, ready: false, wait: 'Resume the session first' }],
    ['past a finished review', s({ codeReview: review('done') }), { offered: true, ready: true, wait: null }],
    ['while one runs', s({ codeReview: review('sweeping') }), { offered: false, ready: false, wait: null }],
    ['while its findings wait on you', s({ codeReview: review('triage') }), { offered: false, ready: false, wait: null }],
    ['while one waits for fixes', s({ codeReview: review('fixing') }), { offered: false, ready: false, wait: null }],
    ['in Pull Request with its PR', s({ stage: 'review', prNumber: 7 }), { offered: true, ready: true, wait: null }],
    ['in Pull Request before the PR is found', s({ stage: 'review' }), { offered: false, ready: false, wait: null }],
    ['in Design', s({ stage: 'design' }), { offered: false, ready: false, wait: null }],
    ['on a Review a PR session', s({ kind: 'review-pr', stage: 'reviewing-pr' }), { offered: false, ready: false, wait: null }],
  ] as const)('%s: %j', (_, session, want) => {
    expect(canRunReview(session)).toEqual(want);
  });
});

describe('findingGroups', () => {
  const f = (key: string, round: number, sweep: number, kept = true, pending?: boolean, dismissed?: boolean) =>
    ({ key, round, sweep, kept, pending, ...(dismissed ? { you: { dismissed, note: '' } } : {}) }) as CodeReviewFinding;

  it('is one unnamed group for a one-round, one-sweep review', () => {
    expect(findingGroups([f('a', 1, 1), f('b', 1, 1)])).toEqual([
      { key: '1:1', label: 'Findings', findings: [f('a', 1, 1), f('b', 1, 1)], dismissed: [], dropped: [] },
    ]);
  });

  it('groups by round, then sweep, naming only what had more than one', () => {
    const groups = findingGroups([f('c', 2, 1), f('a', 1, 2), f('b', 1, 1)]);
    expect(groups.map((g) => [g.label, g.findings.map((x) => x.key)])).toEqual([
      ['Round 1, sweep 1', ['b']],
      ['Round 1, sweep 2', ['a']],
      ['Round 2, sweep 1', ['c']],
    ]);
  });

  it("keeps each group's kept findings and the running round's pending ones apart from the ones the user dismissed and the ones the review dropped, in the order they came", () => {
    const groups = findingGroups([
      f('a', 1, 1, false), f('b', 1, 1), f('c', 1, 1, false), f('d', 1, 1), f('e', 2, 1, false), f('h', 2, 1, true, false, true), f('i', 2, 1),
      // Dismissed and sent: the review's record of it.
      { ...f('j', 2, 1, false), dropped: 'dismissed by you' },
      f('f', 3, 1, false, true), f('g', 3, 1, false, true),
    ]);
    expect(groups.map((g) => [g.label, g.findings.map((x) => x.key), g.dismissed.map((x) => x.key), g.dropped.map((x) => x.key)])).toEqual([
      ['Round 1', ['b', 'd'], [], ['a', 'c']],
      ['Round 2', ['i'], ['h', 'j'], ['e']],
      ['Round 3', ['f', 'g'], [], []],
    ]);
  });

  it('puts the worst first, and leaves out a finding the write-up folded into another, which shows under that one', () => {
    const sev = (key: string, severity: CodeReviewFinding['severity'], over: Partial<CodeReviewFinding> = {}) => ({ ...f(key, 1, 1), severity, ...over });
    // The only finding of sweep 2 was folded: no group, and no sweep to name.
    const groups = findingGroups([sev('a', 'minor'), sev('b', 'blocker'), sev('c', 'minor'), sev('d', 'major'), { ...sev('e', 'major', { mergedInto: 'b' }), kept: false, sweep: 2 }]);
    expect(groups.map((g) => [g.label, g.findings.map((x) => x.key), g.dropped])).toEqual([['Findings', ['b', 'd', 'a', 'c'], []]]);
  });
});

describe("the panel's notes and places", () => {
  const writeup = (round: number, notes: string) => ({ round, what: `Round ${round}.`, where: [], notes });

  it("shows a round's write-up notes in place of its passes' summaries, which it keeps aside, and leads with the last write-up, marked when a later round has none", () => {
    const detail = {
      review: { round: 3 },
      notes: [{ round: 1, text: 'No blocking issues.' }, { round: 2, text: 'The migration has no down step.' }, { round: 3, text: ' ' }, { round: 3, text: 'Meko was down.' }],
      writeups: [writeup(1, ''), writeup(3, 'Round 1 left the lock in place.')],
    };
    expect(reviewNotes(detail)).toEqual({
      shown: [{ round: 2, text: 'The migration has no down step.' }, { round: 3, text: 'Round 1 left the lock in place.' }],
      passes: [{ round: 1, text: 'No blocking issues.' }, { round: 3, text: 'Meko was down.' }],
    });
    expect(latestWriteup(detail)).toMatchObject({ what: 'Round 3.', earlier: false });
    expect(latestWriteup({ ...detail, review: { round: 4 } })).toMatchObject({ what: 'Round 3.', earlier: true });
    expect(latestWriteup({ review: { round: 1 }, writeups: [] })).toBeNull();
  });

  it('names a file by as little of its path as tells it from the others', () => {
    expect([...placeNames(['src/server/a/list.ts', 'src/web/a/list.ts', 'src/web/b/list.ts', 'src/web/util.ts', 'README.md', 'src/web/util.ts'])]).toEqual([
      ['src/server/a/list.ts', 'server/a/list.ts'], ['src/web/a/list.ts', 'web/a/list.ts'], ['src/web/b/list.ts', 'b/list.ts'], ['src/web/util.ts', 'util.ts'], ['README.md', 'README.md'],
    ]);
  });
});

describe('findings panel while the review runs', () => {
  const review = (state: CodeReviewSummary['state'], detail: string | null = null) => ({ state, detail }) as CodeReviewSummary;

  it.each([
    ['preparing', null, true],
    ['sweeping', null, true],
    ['scoring', null, true],
    // The task writes its PR description, before round 1.
    ['describing', null, true],
    // Past an interrupted description turn, it waits on the user's Review now.
    ['describing', DESCRIBE_INTERRUPTED, false],
    // The round's findings are final while they wait on the user, and while the task fixes them.
    ['triage', null, false],
    ['fixing', null, false],
    ['done', null, false],
    ['failed', 'no review pass reported', false],
    ['cancelled', 'you cancelled it', false],
  ] as const)('reads Reviewing in %s (%s): %s', (state, detail, reviewing) => {
    expect(findingsReviewing(review(state, detail))).toBe(reviewing);
  });

  it.each([
    [null, null, null],
    ['sweeping', 0, null],
    ['done', 0, 'no findings'],
    ['fixing', 2, '2 major'],
  ] as const)('heads a %s review with %s major findings with counts %s', (state, major, text) => {
    const detail = major === null ? null : ({ review: { counts: { blocker: 0, major, minor: 0 } } }) as CodeReviewDetail;
    expect(findingsCountsText(state ? review(state) : null, detail)).toBe(text);
  });
});

describe('withOverride', () => {
  it.each([
    [{}, 'strategy', 'sirius-1.0', { strategy: 'sirius-1.0' }],
    [{ strategy: 'off', rounds: 2 }, 'strategy', '', { rounds: 2 }],
    [{ depth: 3 }, 'depth', '1', { depth: 1 }],
    [{ rounds: null, depth: 2 }, 'rounds', '0', { rounds: 0, depth: 2 }],
    [{}, 'strategy', 'nope', {}],
    [{ depth: 2 }, 'check', 'no', { depth: 2, check: false }],
    [{ check: false }, 'check', '', {}],
  ] as const)('%j with %s set to %j is %j', (value, key, raw, out) => {
    expect(withOverride(value, key, raw)).toEqual(out);
  });
});

describe('findingsAutoOpen', () => {
  const task = (over: Partial<CodeReviewSummary> | null, kind: Session['kind'] = 'plan') =>
    ({ kind, codeReview: over && { id: 'r1', state: 'sweeping', detail: null, passesDone: 0, scoresDone: 0, ...over } }) as Session;
  // Open while the review runs (the panel reads Reviewing) and while its findings wait to be sent.
  it.each([
    ['describing', null, 'r1:running'],
    ['preparing', null, 'r1:running'],
    ['sweeping', null, 'r1:running'],
    ['scoring', null, 'r1:running'],
    ['triage', null, 'r1:triage'],
    // Past an interrupted description turn it waits on Review now, not on the findings.
    ['describing', DESCRIBE_INTERRUPTED, null],
    // The findings went to the task; then it's over.
    ['fixing', null, null],
    ['done', null, null],
    ['failed', 'no review pass reported', null],
    ['cancelled', 'you cancelled it', null],
  ] as const)('in %s (%s) is %s', (state, detail, key) => {
    expect(findingsAutoOpen(task({ state, detail }))).toBe(key);
  });

  it('keeps its key through the progress steps, and changes it with the phase and the review', () => {
    const running = findingsAutoOpen(task({ state: 'sweeping' }));
    expect(findingsAutoOpen(task({ state: 'sweeping', passesDone: 3 }))).toBe(running);
    expect(findingsAutoOpen(task({ state: 'scoring', passesDone: 5, scoresDone: 2 }))).toBe(running);
    expect(findingsAutoOpen(task({ state: 'triage' }))).not.toBe(running);
    expect(findingsAutoOpen(task({ id: 'r2', state: 'sweeping' }))).not.toBe(running);
  });

  it('is null with no review, no session, and on the review\'s own session', () => {
    expect(findingsAutoOpen(task(null))).toBeNull();
    expect(findingsAutoOpen(null)).toBeNull();
    expect(findingsAutoOpen(task({ state: 'sweeping' }, 'code-review'))).toBeNull();
  });
});

describe('reviewBadge', () => {
  const task = (over: Partial<CodeReviewSummary>) =>
    ({ codeReview: { state: 'done', counts: { blocker: 0, major: 0, minor: 0 }, addressed: false, detail: null, ...over } }) as Session;
  // Which reviews are settled is reviewSettled's table (codereview.test.ts); this is the badge's side of it.
  it('is the review until it settles, then null, as with no review', () => {
    const shown = task({ counts: { blocker: 1, major: 2, minor: 0 } });
    expect(reviewBadge(shown)).toBe(shown.codeReview);
    expect(reviewBadge(task({}))).toBeNull();
    expect(reviewBadge({ codeReview: null } as Session)).toBeNull();
  });
});

describe("a finding's row", () => {
  const finding = {
    key: '1:0', round: 1, sweep: 1, file: 'src/a.ts', line: 42, severity: 'major', comment: 'Off by one.', passes: ['bugs'],
    gotchas: [], credits: [], verdict: null, confidence: null, reason: null, kept: true, dropped: null, outcome: null,
  } as unknown as CodeReviewFinding;
  const render = (onOpen?: () => void) => renderToStaticMarkup(createElement(FindingRow, { f: finding, onOpen, draft: null, onDraft: () => {} }));

  it('leads a written-up finding with its title, places, what happens and the fix, and keeps how the review got there closed', () => {
    const main = { ...finding, title: 'The loop skips the first item', happens: 'The count is one short.', fix: 'Start at zero.', unsure: 'What the caller passes.', verdict: 'confirmed', confidence: 75, reason: 'The loop starts at one.' } as CodeReviewFinding;
    const folded = [{ ...finding, key: '1:1', line: 50, kept: false, mergedInto: '1:0', comment: 'The same, at the caller.', passes: ['dependents'] } as CodeReviewFinding];
    const html = renderToStaticMarkup(createElement(FindingRow, { f: main, folded, name: () => 'a.ts', onOpen: () => {}, draft: null, onDraft: () => {} }));
    const closed = html.indexOf('<details');
    for (const first of ['<span class="rv-title">The loop skips the first item</span>', 'title="Show src/a.ts:42 in Changes">a.ts:42</button>', '>:50</button>', 'The count is one short.', '<b>Fix:</b> Start at zero.', 'Not checked: What the caller passes.']) {
      expect(html.indexOf(first)).toBeGreaterThan(-1);
      expect(html.indexOf(first)).toBeLessThan(closed);
    }
    for (const later of ['Off by one.', 'The same, at the caller.', 'Raised by dependents', 'confirmed (75)', 'The loop starts at one.']) expect(html.indexOf(later)).toBeGreaterThan(closed);
    // Kept is the usual case: only another status is named.
    expect(html).not.toContain('rv-kept');
  });

  it("shows a finding the review dropped with why, and one without a write-up with its pass's comment", () => {
    const dropped = renderToStaticMarkup(createElement(FindingRow, { f: { ...finding, kept: false, dropped: 'refuted', verdict: 'refuted', confidence: 10, reason: 'The guard is at a.ts:9.' } as CodeReviewFinding, draft: null, onDraft: () => {} }));
    expect(dropped).toContain('<span class="rv-kept">dropped: refuted</span>');
    expect(dropped).toContain('The guard is at a.ts:9.');
    expect(dropped).not.toContain('<details');
    const plain = render();
    expect(plain.indexOf('Off by one.')).toBeLessThan(plain.indexOf('<details'));
    expect(plain.indexOf('Raised by bugs')).toBeGreaterThan(plain.indexOf('<details'));
  });

  it('is a button that shows the line in Changes when the panel can open them, and plain text otherwise', () => {
    expect(render(() => {})).toContain('<button class="link-btn mono rv-where" title="Show this line in Changes">src/a.ts:42</button>');
    const plain = render();
    expect(plain).toContain('<span class="mono rv-where">src/a.ts:42</span>');
    expect(plain).not.toContain('<button');
  });
});
