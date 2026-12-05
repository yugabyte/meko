/**
 * The meko-agent-skills plugin's skill for Meko's tools (`REVIEW_SKILL`), as a code review's passes
 * get it: a copy of the skill alone, in a plugin of Kode's own with no hooks, so loading it never
 * runs the Meko plugin's capture hooks (they'd send a review's transcript, which holds the diff, to
 * Meko). The skill's source is the user's installed, enabled plugin (`mekoSkillsPluginDir`).
 */
import { mkdirSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { mekoSkillsPluginDir } from './capture.js';
import { REVIEW_SKILL, claudeUserDir } from './claude.js';
import { claudePath, type Paths } from './paths.js';

/** The copy's plugin name, which namespaces the skill (`kode-meko-skill:meko-mcp-tools`). */
export const MEKO_SKILL_PLUGIN = 'kode-meko-skill';

/** Where the copy is kept: a plugin folder for `--plugin-dir`. */
export function mekoSkillPluginPath(paths: Paths): string {
  return join(paths.run, 'mod', 'meko-skill');
}

/** Every regular file under `dir`, by path relative to it (symlinks and other entries skipped). */
function filesIn(dir: string): string[] {
  const out: string[] = [];
  const walk = (d: string) => {
    for (const e of readdirSync(d, { withFileTypes: true })) {
      const p = join(d, e.name);
      if (e.isDirectory()) walk(p);
      else if (e.isFile()) out.push(relative(dir, p));
    }
  };
  walk(dir);
  return out;
}

/** Writes `data` to `file` when it differs, through a temp file renamed into place (a session never reads half a file). */
function writeIfChanged(file: string, data: Buffer): void {
  try {
    if (readFileSync(file).equals(data)) return;
  } catch {
    // missing: write it
  }
  mkdirSync(dirname(file), { recursive: true });
  const tmp = `${file}.${process.pid}.tmp`;
  writeFileSync(tmp, data);
  renameSync(tmp, file);
}

/**
 * Copies the skill's folder (its SKILL.md and references) from the plugin at `source` into Kode's
 * hook-less plugin (`mekoSkillPluginPath`), writing only files that differ (Claude Code reloads a
 * `--plugin-dir` plugin whose files change) and removing ones the skill no longer has. Returns the
 * plugin's folder, or null when the skill can't be read or written.
 */
export function writeMekoSkillPlugin(paths: Paths, source: string): string | null {
  const dest = mekoSkillPluginPath(paths);
  const from = join(source, 'skills', REVIEW_SKILL);
  const to = join(dest, 'skills', REVIEW_SKILL);
  try {
    const files = filesIn(from);
    if (!files.includes('SKILL.md')) return null;
    writeIfChanged(join(dest, '.claude-plugin', 'plugin.json'), Buffer.from(`${JSON.stringify({
      name: MEKO_SKILL_PLUGIN, version: '1.0.0', description: "The Meko plugin's skill for Meko's tools, without its hooks, for Kode's code review.",
      author: { name: 'Kode' },
    }, null, 2)}\n`));
    for (const f of files) writeIfChanged(join(to, f), readFileSync(join(from, f)));
    const keep = new Set(files);
    for (const f of filesIn(to)) if (!keep.has(f)) rmSync(join(to, f), { force: true });
    return dest;
  } catch {
    return null;
  }
}

/**
 * The plugin a `meko kode review` step loads for the skill (`reviewStepArgs`' `pluginDir`): the copy,
 * when the user's plugin is installed and enabled; else null.
 */
export function mekoStepPluginDir(paths: Paths, claudeDir: string = claudeUserDir()): string | null {
  const source = mekoSkillsPluginDir(claudeDir);
  return source ? writeMekoSkillPlugin(paths, source) : null;
}

/**
 * The plugin a task's code-review session loads so its subagents can preload the skill: the copy,
 * only when the session won't load the user's own install. It won't while transcript capture is off
 * (Kode's `--settings` turns the Meko plugin off in every session), nor when the install's recorded
 * path isn't this computer's local spelling (a home under /net), which Claude Code refuses as a
 * network drive. Otherwise null: the user's plugin loads, and a second copy of the skill isn't needed.
 */
export function mekoReviewPluginDir(paths: Paths, captureOn: boolean, claudeDir: string = claudeUserDir()): string | null {
  const source = mekoSkillsPluginDir(claudeDir);
  if (!source || (captureOn && claudePath(source) === source)) return null;
  return writeMekoSkillPlugin(paths, source);
}
