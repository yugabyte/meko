import { describe, expect, it } from 'vitest';
import { checkOutcomes, checkReport, checkScore, checkWriteup, writeupCovers } from '../../src/server/review/schemas.js';
import { strategyFor } from '../../src/server/review/strategies.js';

const passes = strategyFor('sagittarius-3.0').passes;
const pass = (name: string) => passes.find((p) => p.name === name)!;

const finding = { file: './a.go', line: 3, severity: 'major', comment: ' bug ' };

describe("a pass's report", () => {
  it.each([
    [{ findings: [] }, 'report.summary: is required'],
    [{ summary: 'LGTM', findings: [{ ...finding, line: 0 }] }, 'report.findings[0].line: must be at least 1'],
    [{ summary: 'LGTM', findings: [{ ...finding, severity: 'nit' }] }, 'report.findings[0].severity: must be one of "blocker", "major", "minor"'],
    [{ summary: 'LGTM', findings: [{ ...finding, line: '3' }] }, 'report.findings[0].line: must be a whole number'],
  ])('refuses %j, naming %s', (input, error) => {
    expect(checkReport(pass('guide'), input)).toEqual({ error });
  });

  it('cleans paths and comments, and keeps only gotcha credits with an MG id and a quote, with the quote', () => {
    const out = checkReport(pass('diff'), {
      summary: ' LGTM ',
      findings: [{
        ...finding,
        gotchas: [{ id: 'MG-12', quote: 'Retries drop the lease.' }, { id: 'MG-0', quote: 'x' }, { id: 'MG-3', quote: ' ' }, { id: 'MG-12', quote: 'again' }],
      }],
    });
    expect(out).toEqual({
      summary: 'LGTM', findings: [{ file: 'a.go', line: 3, severity: 'major', comment: 'bug', gotchas: ['MG-12'], quotes: { 'MG-12': 'Retries drop the lease.' } }],
    });
  });

  it('needs the dependents ledger, and files every survivor not cleared with a citation', () => {
    expect(checkReport(pass('dependents'), { summary: 'LGTM', findings: [] })).toEqual({ error: 'report.state_ledger: is required' });
    const survivor = (over: Record<string, unknown>) => ({
      survivor: 's', where: 'w', evidence: 'e', used_next: 'u', reconciled_by: 'none found', reconciled: false,
      anchor_file: 'a.go', anchor_line: 7, finding: 'the pid file survives', severity: 'blocker', ...over,
    });
    const out = checkReport(pass('dependents'), {
      state_ledger: [{
        what: 'db', where: 'a.go:7', later_consumers: 'x', evidence: 'x', still_holds: false,
        survivors: [
          survivor({}),
          survivor({ reconciled: true, reconciled_by: 'it is reset at startup', finding: 'uncited clearance' }),
          survivor({ reconciled: true, reconciled_by: 'cleared in main.go:42', finding: 'cited clearance' }),
          survivor({ severity: 'blocker', finding: '' }),
        ],
      }],
      summary: 'LGTM',
      findings: [],
    });
    expect(out).toEqual({
      summary: 'LGTM',
      findings: [
        { file: 'a.go', line: 7, severity: 'blocker', comment: 'the pid file survives', gotchas: [] },
        { file: 'a.go', line: 7, severity: 'blocker', comment: 'uncited clearance', gotchas: [] },
      ],
    });
  });

  it('files a claim that does not hold, and takes one that holds at its word', () => {
    const claim = (over: Record<string, unknown>) => ({
      claim: 'c', where: 'w', asserts: 'a', checked: 'x', contradicted_by: 'b.go:3', holds: false,
      anchor_file: 'b.go', anchor_line: 2, finding: 'the comment says safe', severity: 'major', ...over,
    });
    const out = checkReport(pass('claims'), { claims: [claim({}), claim({ holds: true, finding: 'fine' })], summary: 'LGTM', findings: [] });
    expect(out).toEqual({ summary: 'LGTM', findings: [{ file: 'b.go', line: 2, severity: 'major', comment: 'the comment says safe', gotchas: [] }] });
  });
});

describe("a scorer's verdict and the task's outcomes", () => {
  it.each([
    [{ read: [], refutation: '', verdict: 'maybe', confidence: 50, reason: '' }, 'score.verdict: must be one of "refuted", "confirmed", "unverified"'],
    [{ read: [], refutation: '', verdict: 'confirmed', confidence: 101, reason: '' }, 'score.confidence: must be at most 100'],
    [{ refutation: '', verdict: 'confirmed', confidence: 1, reason: '' }, 'score.read: is required'],
  ])('refuses %j', (input, error) => {
    expect(checkScore(input)).toEqual({ error });
  });

  it('reads outcomes, and refuses an empty list', () => {
    expect(checkOutcomes({ outcomes: [{ key: ' 1:0 ', status: 'declined', note: ' not reachable ' }] })).toEqual([
      { key: '1:0', status: 'declined', note: 'not reachable' },
    ]);
    expect(checkOutcomes({ outcomes: [] })).toEqual({ error: 'input.outcomes: needs at least 1 item' });
  });
});

describe("a round's write-up", () => {
  const problem = (over: Record<string, unknown> = {}) => ({ title: 'The loop skips the first item', happens: 'The count is one short.', fix: 'Start at zero.', unsure: '', findings: ['1:1', '1:2'], ...over });
  const writeup = (over: Record<string, unknown> = {}) => ({
    change: { what: ' It counts from one now. ', where: [{ file: './src/a.ts', line: 2, does: ' The loop. ' }, { file: 'src/caller.ts', line: 9, does: 'Where it is called.' }] },
    problems: [problem()], notes: ' ', ...over,
  });
  const check = (input: unknown) => checkWriteup(input, ['1:1', '1:2'], ['src/a.ts']);

  // A write-up can't drop a finding or add one, and a field over its length is written again, shorter.
  it.each([
    [writeup({ problems: [problem({ findings: ['1:1'] })] }), 'report.problems: 1:2 is in no entry, and every finding goes in exactly one'],
    [writeup({ problems: [problem(), problem({ findings: ['1:2'] })] }), 'report.problems[1].findings: 1:2 is already in problems[0], and every finding goes in exactly one entry'],
    [writeup({ problems: [problem({ findings: ['1:1', '1:2', '1:9'] })] }), 'report.problems[0].findings: "1:9" isn\'t one of the findings (1:1, 1:2)'],
    [writeup({ problems: [problem({ title: 'x'.repeat(121) })] }), 'report.problems[0].title: must be at most 120 characters, and is 121. Say it shorter'],
    [writeup({ problems: [problem({ title: 'Two\nlines' })] }), 'report.problems[0].title: must be one line'],
    [writeup({ problems: [problem({ fix: ' ' })] }), 'report.problems[0].fix: must not be empty'],
    [writeup({ problems: [] }), 'report.problems: needs at least 1 item'],
    [writeup({ change: { what: 'x', where: Array(7).fill({ file: 'a', line: 1, does: 'd' }) } }), 'report.change.where: takes at most 6 items, and has 7'],
    [writeup({ notes: undefined }), 'report.notes: is required'],
  ])('refuses %j, naming %s', (input, error) => {
    expect(check(input)).toEqual({ error });
  });

  it('reads a good one: keys bare, text trimmed, a place marked when the change touches its file', () => {
    const out = check(writeup({ problems: [problem({ findings: ['[1:2]', ' 1:1 '] })] }));
    expect(out).toEqual({
      what: 'It counts from one now.',
      where: [{ file: 'src/a.ts', line: 2, does: 'The loop.', changed: true }, { file: 'src/caller.ts', line: 9, does: 'Where it is called.', changed: false }],
      problems: [{ title: 'The loop skips the first item', happens: 'The count is one short.', fix: 'Start at zero.', unsure: '', findings: ['1:2', '1:1'] }],
      notes: '',
    });
    if ('error' in out) throw new Error(out.error);
    // A round scored again may keep other findings: a write-up for the old ones isn't its own.
    expect(writeupCovers(out, ['1:1', '1:2'])).toBe(true);
    expect(writeupCovers(out, ['1:1'])).toBe(false);
    expect(writeupCovers(out, ['1:1', '1:3'])).toBe(false);
  });
});

describe('a strategy id', () => {
  it('resolves an unknown one to the default', () => {
    expect(strategyFor('nope').id).toBe('sagittarius-3.0');
  });

  it("gives Sagittarius 3.0 xHigh the passes of Sagittarius 3.0, apart from their effort", () => {
    expect(strategyFor('sagittarius-3.0-xhigh').passes.map(({ effort: _, ...p }) => p)).toEqual(passes);
  });
});
