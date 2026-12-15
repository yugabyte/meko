#!/bin/sh
# Says which components' CI jobs a change needs, for .github/workflows/ci.yml:
#
#   git diff --name-only --no-renames <base> <head> > changed
#   scripts/ci-scope.sh < changed
#   scripts/ci-scope.sh --all
#
# Not through a pipe: without pipefail a failed diff would read as no changes.
# Reads changed paths, one per line, and prints `agentk=true|false`,
# `meko=true|false`, `present=true|false` and `db-migrate=true|false`, ready for $GITHUB_OUTPUT. --all
# prints all true (pushes to main check everything). A path no rule claims runs
# them all, so a new root file can't skip a component; root Markdown, .claude/ and
# assets/ run none. Nor does Markdown only people read: a component's README, CONTRIBUTING,
# AGENTS, CLAUDE and REVIEW files and its docs/. Markdown a test reads or a release
# ships runs its component like code: Meko's docs (src/meko/docs/docs_test.go checks
# them), test fixtures, Kode's session tools skill (src/tools/skill/SKILL.md),
# its bundled workshops (src/workshops/, whose demo repos' READMEs ship and are tested)
# and DB Migrate's samples (internal/samples/, embedded in its binary and tested).
# Kode's tests read root files under scripts/ and .github/, so those run Kode,
# and Meko's resolution cases (src/meko/internal/paths/testdata/resolve-cases.json),
# which Kode's and Present's tests read too, run all three
# (src/extensions/agentk/test/unit/ci-scope.test.ts checks that every such read, and
# every Markdown file a Meko test globs or Kode's release packs, is covered).
# Exits 2 on bad usage.
set -eu

# Markdown only people read: a README, CONTRIBUTING, AGENTS, CLAUDE or REVIEW file, or docs/.
# Asked only of paths in a component, so the same names elsewhere fall to the rules for them.
doc() {
  case $1 in
    */AGENTS.md | */CLAUDE.md | */CONTRIBUTING.md | */README.md | */REVIEW.md | */docs/*.md) return 0 ;;
  esac
  return 1
}

agentk=false
meko=false
present=false
# db-migrate's: a shell variable's name can't have a dash, so it prints as db-migrate= below.
db_migrate=false

if [ "${1:-}" = "--all" ] && [ $# -eq 1 ]; then
  agentk=true
  meko=true
  present=true
  db_migrate=true
elif [ $# -eq 0 ]; then
  while IFS= read -r path || [ -n "$path" ]; do
    case $path in
      '') ;;
      # The CI workflow and this script decide what runs: check every component.
      .github/workflows/ci.yml | scripts/ci-scope.sh) agentk=true meko=true present=true db_migrate=true ;;
      # Where Meko's data folder is: Meko's paths.Resolve, and Kode's and Present's mekoHome, are tested against it.
      src/meko/internal/paths/testdata/resolve-cases.json) agentk=true meko=true present=true ;;
      # Markdown a test reads: Meko's docs and test fixtures. These match before a component's docs.
      src/meko/docs/* | src/meko/*/test/* | src/meko/*/testdata/*) meko=true ;;
      src/extensions/agentk/test/* | src/extensions/agentk/src/workshops/*) agentk=true ;;
      src/extensions/present/test/*) present=true ;;
      src/extensions/db-migrate/internal/samples/*) db_migrate=true ;;
      # A component's docs check nothing; its other Markdown (such as a skill a release ships) runs it.
      src/extensions/present/*) doc "$path" || present=true ;;
      src/extensions/agentk/*) doc "$path" || agentk=true ;;
      scripts/* | .github/*) agentk=true ;;
      src/extensions/db-migrate/*) doc "$path" || db_migrate=true ;;
      src/meko/*) doc "$path" || meko=true ;;
      # Agents' skills, and the README badges in assets/ that others embed: no component tests or ships them.
      .claude/* | assets/*) ;;
      */*) agentk=true meko=true present=true db_migrate=true ;;
      *.md) ;;
      *) agentk=true meko=true present=true db_migrate=true ;;
    esac
  done
else
  echo "usage: $0 [--all] < paths" >&2
  exit 2
fi

printf 'agentk=%s\nmeko=%s\npresent=%s\ndb-migrate=%s\n' "$agentk" "$meko" "$present" "$db_migrate"
