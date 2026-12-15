import { execFileSync, spawnSync } from 'node:child_process';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

// The repo root's scripts/ci-scope.sh decides which components' jobs a PR runs in
// .github/workflows/ci.yml, and the CI gate job is the one CI check merging requires.
const SCOPE = fileURLToPath(new URL('../../../../../scripts/ci-scope.sh', import.meta.url));
const WORKFLOWS = fileURLToPath(new URL('../../../../../.github/workflows/', import.meta.url));
const TESTS = fileURLToPath(new URL('..', import.meta.url));
const ROOT = fileURLToPath(new URL('../../../../../', import.meta.url));
const RELEASE = fileURLToPath(new URL('../../scripts/package-release.sh', import.meta.url));

const scope = (input: string, ...args: string[]) => spawnSync('sh', [SCOPE, ...args], { input, encoding: 'utf8' });
const run = (...paths: string[]) => {
  const r = scope(paths.join('\n'));
  expect(r.status, r.stderr).toBe(0);
  return r.stdout;
};
const out = (agentk: boolean, meko: boolean, present = false, db-migrate = false) =>
  `agentk=${agentk}\nmeko=${meko}\npresent=${present}\ndb-migrate=${db-migrate}\n`;

describe('ci-scope.sh', () => {
  it.each([
    ['src/extensions/agentk/src/server/core.ts', true, false, false],
    ['scripts/check-title.sh', true, false, false],
    ['.github/workflows/pr-title.yml', true, false, false],
    ['src/meko/cmd/meko/main.go', false, true, false],
    ['src/meko/AGENTS.md', false, false, false],
    ['src/meko/internal/paths/testdata/a.md', false, true, false],
    ['src/extensions/present/src/server/cli.ts', false, false, true],
    ['src/extensions/present/AGENTS.md', false, false, false],
    ['src/extensions/present/test/fixtures/a.md', false, false, true],
    ['src/extensions/db-migrate/internal/mf/env.go', false, false, false, true],
    ['src/extensions/db-migrate/docs/architecture.md', false, false, false, false],
    ['src/extensions/db-migrate/internal/samples/subscriptions/README.md', false, false, false, true],
    ['src/extensions/db-migrate/demo/RUN.md', false, false, false, true],
    ['src/extensions/agentk/README.md', false, false, false],
    ['src/extensions/agentk/docs/design/releases.md', false, false, false],
    ['src/extensions/agentk/src/web/REVIEW.md', false, false, false],
    ['src/extensions/agentk/test/fixtures/a.md', true, false, false],
    ['src/extensions/agentk/src/workshops/agentk-101/repo/README.md', true, false, false],
    ['src/meko/internal/paths/testdata/resolve-cases.json', true, true, true, false],
    ['.github/workflows/ci.yml', true, true, true, true],
    ['scripts/ci-scope.sh', true, true, true, true],
    ['AGENTS.md', false, false, false],
    ['.claude/skills/commit/SKILL.md', false, false, false],
    ['assets/badges/meko-context.svg', false, false, false],
    ['.gitignore', true, true, true, true],
    // Old locations, now no component's: a path no rule claims runs them all.
    ['backend/go.mod', true, true, true, true],
    ['extensions/agentk/src/a.ts', true, true, true, true],
    ['docs/new.md', true, true, true, true],
    ['docs/README.md', true, true, true, true],
    ['scripts/README.md', true, false, false],
  ])('%s runs agentk=%s meko=%s present=%s db-migrate=%s', (path, agentk, meko, present, db-migrate = false) => {
    expect(run(path)).toBe(out(agentk, meko, present, db-migrate));
  });

  it('runs each component any path needs', () => {
    expect(run('AGENTS.md', 'src/meko/go.mod')).toBe(out(false, true));
    expect(run('src/meko/go.mod', 'src/extensions/agentk/src/a.ts')).toBe(out(true, true));
    expect(run('src/extensions/present/src/a.ts', 'src/meko/go.mod')).toBe(out(false, true, true));
    expect(run('README.md', '.claude/x', 'src/extensions/agentk/README.md', 'src/meko/REVIEW.md')).toBe(out(false, false));
  });

  it('runs nothing for no paths', () => {
    expect(run()).toBe(out(false, false));
    expect(scope('\n\n').stdout).toBe(out(false, false));
  });

  it('runs everything with --all', () => {
    expect(scope('', '--all').stdout).toBe(out(true, true, true, true));
  });

  it('exits 2 on bad usage', () => {
    expect(scope('', 'src/meko/go.mod').status).toBe(2);
    expect(scope('', '--all', 'x').status).toBe(2);
  });

  // A root file Kode's tests read must run them when it changes.
  it('runs Kode for every root file its tests read', () => {
    const files = readdirSync(TESTS, { recursive: true, encoding: 'utf8' }).filter((f) => f.endsWith('.ts'));
    const reads = new Set<string>();
    for (const f of files) {
      for (const m of readFileSync(join(TESTS, f), 'utf8').matchAll(/['`]\.\.\/\.\.\/\.\.\/\.\.\/\.\.\/([^'`$]*)/g)) {
        // A template like `.github/workflows/${name}` stands for any file in that folder.
        reads.add(m[1]!.endsWith('/') || m[1] === '' ? `${m[1]}any-file` : m[1]!);
      }
    }
    expect(reads).toContain('scripts/check-title.sh');
    expect(reads).toContain('.github/dependabot.yml');
    expect(reads).toContain('src/meko/internal/paths/testdata/resolve-cases.json');
    for (const path of reads) expect(run(path), path).toMatch(/^agentk=true$/m);
  });

  // Markdown a test reads or a release ships must run its component, though other Markdown doesn't.
  it('runs each component for the Markdown its tests glob or its release packs', () => {
    const packed = [...readFileSync(RELEASE, 'utf8').matchAll(/\$repo\/dist\/(\S+\.md)"/g)].map((m) => `src/extensions/agentk/src/${m[1]}`);
    expect(packed).toContain('src/extensions/agentk/src/tools/skill/SKILL.md');
    for (const path of packed) expect(run(path), path).toMatch(/^agentk=true$/m);
    const globbed: string[] = [];
    for (const f of execFileSync('git', ['ls-files', 'src/meko/*_test.go'], { cwd: ROOT, encoding: 'utf8' }).split('\n').filter(Boolean)) {
      for (const m of readFileSync(join(ROOT, f), 'utf8').matchAll(/Glob\("([^"]*\.md)"\)/g)) globbed.push(join(f, '..', m[1]!.replaceAll('*', 'any')));
    }
    expect(globbed).toContain('src/meko/docs/any.md');
    for (const path of globbed) expect(run(path), path).toMatch(/^meko=true$/m);
  });
});

describe('the CI workflow', () => {
  const ci = readFileSync(join(WORKFLOWS, 'ci.yml'), 'utf8');
  /** The jobs, by key, each with its lines. */
  const jobs = new Map(
    [...ci.slice(ci.indexOf('\njobs:\n')).matchAll(/^ {2}([\w-]+):\n((?: {4}.*\n|\s*\n|\s*#.*\n)*)/gm)].map((m) => [m[1]!, m[2]!]),
  );

  it('gates every job, and the gate always runs', () => {
    const gate = jobs.get('gate')!;
    expect(gate).toContain('    name: CI gate\n');
    expect(gate).toContain('    if: always()\n');
    const needs = /^ {4}needs: \[([^\]]*)\]$/m.exec(gate)![1]!.split(',').map((s) => s.trim());
    expect(needs.sort()).toEqual([...jobs.keys()].filter((k) => k !== 'gate').sort());
  });

  it('runs each component job on the answer the script gives for it', () => {
    const components = [...jobs.keys()].filter((k) => k !== 'changes' && k !== 'gate');
    expect(components.sort()).toEqual([...scope('', '--all').stdout.matchAll(/^(\w+)=/gm)].map((m) => m[1]).sort());
    for (const c of components) expect(jobs.get(c)).toMatch(new RegExp(`^ {4}if:.*needs\\.changes\\.outputs\\.${c}\\b`, 'm'));
  });

  // Run steps have no pipefail: a failed diff piped into the script would read as no changes,
  // skip every component and pass the gate.
  it('never pipes into the script', () => {
    expect(jobs.get('changes')).toContain('scripts/ci-scope.sh');
    expect(jobs.get('changes')).not.toMatch(/\|[^\n]*ci-scope\.sh/);
  });
});
