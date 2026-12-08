import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getPaths, type Paths } from '../../src/server/paths.js';
import { tempDir } from '../helpers.js';

// Stands in for a home under /net: paths under `from` have the local spelling `to` (claudePath).
const view = vi.hoisted(() => ({ from: '\0', to: '\0' }));
vi.mock('../../src/server/paths.js', async (orig) => {
  const real = await orig<typeof import('../../src/server/paths.js')>();
  return { ...real, claudePath: (p: string) => (p === view.from || p.startsWith(view.from + '/') ? view.to + p.slice(view.from.length) : p) };
});
const { mekoReviewPluginDir, mekoSkillPluginPath, mekoStepPluginDir, writeMekoSkillPlugin } = await import('../../src/server/mekoskill.js');

describe("Kode's hook-less copy of the Meko plugin's skill", () => {
  let root: string, paths: Paths, claudeDir: string;
  beforeEach(() => {
    root = tempDir('akl-mekoskill-');
    view.from = join(root, 'net-view');
    view.to = join(root, 'local');
    paths = getPaths(join(root, 'ak'));
    claudeDir = join(root, 'claude-config');
  });
  afterEach(() => rmSync(root, { recursive: true, force: true }));

  /** The user's Meko plugin at `dir`, with the skill, a reference and hooks, installed and enabled. */
  const install = (dir: string) => {
    mkdirSync(join(dir, 'skills', 'meko-mcp-tools', 'references'), { recursive: true });
    mkdirSync(join(dir, 'hooks'), { recursive: true });
    writeFileSync(join(dir, 'skills', 'meko-mcp-tools', 'SKILL.md'), '---\nname: meko-mcp-tools\n---\nUse Meko.\n');
    writeFileSync(join(dir, 'skills', 'meko-mcp-tools', 'references', 'tools-overview.md'), 'Overview.\n');
    writeFileSync(join(dir, 'hooks', 'hooks.json'), '{"hooks":{}}');
    mkdirSync(join(claudeDir, 'plugins'), { recursive: true });
    writeFileSync(join(claudeDir, 'plugins', 'installed_plugins.json'), JSON.stringify({ plugins: { 'meko-agent-skills@meko-agent-skills': [{ installPath: dir }] } }));
    writeFileSync(join(claudeDir, 'settings.json'), JSON.stringify({ enabledPlugins: { 'meko-agent-skills@meko-agent-skills': true } }));
    return dir;
  };

  it('copies the skill and its references alone into a plugin of its own, keeping it in step with the source', () => {
    const source = install(join(root, 'plugin'));
    const dest = writeMekoSkillPlugin(paths, source)!;
    expect(dest).toBe(mekoSkillPluginPath(paths));
    expect(JSON.parse(readFileSync(join(dest, '.claude-plugin', 'plugin.json'), 'utf8')).name).toBe('kode-meko-skill');
    expect(readFileSync(join(dest, 'skills', 'meko-mcp-tools', 'references', 'tools-overview.md'), 'utf8')).toBe('Overview.\n');
    // None of the plugin's hooks: loading it never captures a review's transcript.
    expect(existsSync(join(dest, 'hooks'))).toBe(false);
    // A newer skill replaces the copy's files, and a reference it dropped goes.
    writeFileSync(join(source, 'skills', 'meko-mcp-tools', 'SKILL.md'), 'v2\n');
    rmSync(join(source, 'skills', 'meko-mcp-tools', 'references', 'tools-overview.md'));
    writeMekoSkillPlugin(paths, source);
    expect(readFileSync(join(dest, 'skills', 'meko-mcp-tools', 'SKILL.md'), 'utf8')).toBe('v2\n');
    expect(existsSync(join(dest, 'skills', 'meko-mcp-tools', 'references', 'tools-overview.md'))).toBe(false);
    // No SKILL.md: no copy.
    expect(writeMekoSkillPlugin(paths, join(root, 'nothing'))).toBeNull();
  });

  it.each([
    { where: 'local', capture: true, loads: false },
    { where: 'local', capture: false, loads: true },
    { where: 'net', capture: true, loads: true },
    { where: 'net', capture: false, loads: true },
  ])("gives a review session the copy only when it won't load the user's install (recorded $where, capture $capture)", ({ where, capture, loads }) => {
    install(join(where === 'net' ? view.from : view.to, 'plugin'));
    expect(mekoReviewPluginDir(paths, capture, claudeDir)).toBe(loads ? mekoSkillPluginPath(paths) : null);
  });

  it("gives neither a step nor a review session the copy while the user's plugin is off", () => {
    install(join(root, 'plugin'));
    writeFileSync(join(claudeDir, 'settings.json'), JSON.stringify({ enabledPlugins: { 'meko-agent-skills@meko-agent-skills': false } }));
    expect(mekoStepPluginDir(paths, claudeDir)).toBeNull();
    expect(mekoReviewPluginDir(paths, false, claudeDir)).toBeNull();
    writeFileSync(join(claudeDir, 'settings.json'), JSON.stringify({ enabledPlugins: { 'meko-agent-skills@meko-agent-skills': true } }));
    expect(mekoStepPluginDir(paths, claudeDir)).toBe(mekoSkillPluginPath(paths));
  });
});
