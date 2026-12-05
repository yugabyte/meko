/**
 * What a review reads, from a folder: the change from where it left its base to the working tree,
 * and everything around it the passes are told (`ReviewContext`). Both drivers build it here: a
 * task's review in its worktree (`runner.ts`) and `meko kode review` in the folder it runs in
 * (`headless.ts`), so they review the same change the same way.
 */
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { basename, join } from 'node:path';
import { isGotchasDatapack, parseMekoMd } from '../../shared/mekomd.js';
import { shortRemote } from '../../shared/datapacks.js';
import { git, readRemotes } from '../git.js';
import { claudePath } from '../paths.js';
import { readDiff } from './diff.js';
import { findGuides, findMekoMds } from './guides.js';
import { readCommits, readHistory } from './history.js';
import type { Diff, PriorRound, ReviewContext, ReviewDatapack, ReviewIssue } from './types.js';

/** The most of a linked GitHub issue's text written for the passes. */
export const ISSUE_MAX_BYTES = 64 * 1024;

/** Writes a linked GitHub issue's title and body into the run folder for the passes to read; returns its path. */
export function writeIssue(dir: string, repo: string, number: number, issue: { title: string; body: string }): string {
  const path = join(dir, 'issues', `${repo.replace('/', '-')}-${number}.md`);
  mkdirSync(join(dir, 'issues'), { recursive: true });
  writeFileSync(path, `# ${issue.title}\n\n${issue.body}`.slice(0, ISSUE_MAX_BYTES));
  return path;
}

/** The repo's GitHub `owner/name` from its origin, else its folder's name. */
export async function repoNameOf(repo: string): Promise<string> {
  const origin = (await readRemotes(repo).catch(() => null))?.origin;
  return origin ? shortRemote(origin).split('/').slice(-2).join('/') : basename(repo);
}

/** A ref that names a commit in `folder`, or null. */
export async function commitRef(folder: string, ref: string): Promise<string | null> {
  try {
    await git(folder, 'rev-parse', '--verify', '--quiet', `${ref}^{commit}`);
    return ref;
  } catch {
    return null;
  }
}

/**
 * Whether `base` names a branch (origin's, upstream's or local) or a commit here. The change itself
 * is read from the branch name, not one remote's ref: `diffBase` picks origin's or, in a fork,
 * upstream's copy, whichever the branch left last, as the Changes panel does.
 */
export async function baseIn(folder: string, base: string): Promise<boolean> {
  for (const ref of [`origin/${base}`, `upstream/${base}`, base]) {
    if (await commitRef(folder, ref)) return true;
  }
  return false;
}

/** The datapacks the MEKO.md files over the change list, each once, the gotchas ones marked. */
export function datapacksIn(folder: string, paths: string[]): ReviewDatapack[] {
  const seen = new Map<string, ReviewDatapack>();
  for (const rel of findMekoMds(folder, paths)) {
    let text: string;
    try {
      text = readFileSync(join(folder, rel), 'utf8');
    } catch {
      continue;
    }
    for (const d of parseMekoMd(text)) if (!seen.has(d.id)) seen.set(d.id, { ...d, gotchas: isGotchasDatapack(d.name) });
  }
  return [...seen.values()];
}

/** What the caller knows of a change beyond its folder: who wrote it, for what, and what came before. */
export interface ChangeAccount {
  /** The folder the passes read (a task's worktree, or the folder `meko kode review` runs in). */
  folder: string;
  /** The repo it's in, for its name (a task's repo, else the folder). */
  repo: string;
  /** The base branch (or a commit) the change is read against: a name, which `diffBase` resolves. */
  base: string;
  /** The review's run folder for this round: patches too large to inline go there. */
  dir: string;
  branch: string;
  title: string;
  /** The PR title and description the author wrote, or null. */
  prDescription: string | null;
  /** The task's first prompt, or ''. */
  description: string;
  design: string | null;
  /** Read only when the MEKO.md files may be trusted and there's a Meko to search. */
  meko: boolean;
  /**
   * The conversation_id the passes send on their Meko calls when there are datapacks, or null to give
   * them none: a task's review gives the same one every round (`reviewConversation`), `meko kode review`
   * a new one per run.
   */
  conversation: string | null;
  /** Read after the diff, with it in hand. */
  issues: () => Promise<ReviewIssue[]>;
  prior: PriorRound[];
}

/**
 * The conversation_id a task's review gives its passes: a UUID derived from the review's id, so every
 * round (each reads the change again) and every restart sends the same one. Null when the steps run
 * as turns of the review session (`reviewSteps: 'turns'`, Kiro) and its system prompt already gives
 * the session's own (`ownConversation`: the project has datapacks), which two ids would contradict.
 * Subagents need it: they see neither the session's system prompt nor its SessionStart context.
 */
export function reviewConversation(reviewId: string, steps: 'subagents' | 'turns', ownConversation: boolean): string | null {
  if (steps === 'turns' && ownConversation) return null;
  const h = createHash('sha256').update(`kode-review:${reviewId}`).digest('hex');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20, 32)}`;
}

/** What the passes read: the diff from the merge-base to the working tree, and everything around it. */
export async function readChange(a: ChangeAccount): Promise<{ ctx: ReviewContext; diff: Diff }> {
  const wt = a.folder;
  const diff = await readDiff(wt, a.base, a.dir);
  // The passes read each patch too large to inline by its path: as Claude is told every path.
  for (const f of diff.files) if (f.patchPath) f.patchPath = claudePath(f.patchPath);
  const mergeBase = diff.mergeBase.sha;
  const head = (await git(wt, 'rev-parse', 'HEAD')).trim();
  const dirty = !!(await git(wt, 'status', '--porcelain')).trim();
  const paths = diff.files.map((f) => f.path);
  const datapacks = a.meko ? datapacksIn(wt, paths) : [];
  return {
    diff,
    ctx: {
      repo: await repoNameOf(a.repo),
      branch: a.branch,
      baseRef: diff.mergeBase.ref,
      baseSha: mergeBase,
      headSha: head,
      dirty,
      title: a.title,
      prDescription: a.prDescription,
      description: a.description,
      design: a.design,
      commits: await readCommits(wt, mergeBase),
      guides: findGuides(wt, paths),
      history: await readHistory(wt, mergeBase, diff),
      issues: await a.issues(),
      datapacks,
      ...(datapacks.length && a.conversation ? { mekoConversation: a.conversation } : {}),
      prior: a.prior,
      // As Claude is told every path: Claude Code asks before reading through /net.
      worktree: claudePath(wt),
      runDir: claudePath(a.dir),
    },
  };
}
