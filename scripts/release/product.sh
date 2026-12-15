# Sourced by the release scripts in this folder. The repo releases three products from one
# history, each with its own tags, versions and notes:
#
#   agentk  Kode (src/extensions/agentk): tags kode-v<version>; agentk-v<version> before Meko
#           called it Kode, and v<version> before releases were tagged by product (installed
#           AgentKs from before read only those, so the newest v… release, which reads both,
#           stays: prune-releases.sh never deletes it)
#   meko    Meko (src/meko): tags meko-v<version>
#   present
#           Present (src/extensions/present): tags present-v<version>, whose tarballs Meko
#           installs and updates (meko extension install, meko extension update)
#   db-migrate
#           DB Migrate (src/extensions/db-migrate): tags db-migrate-v<version>, whose tarballs Meko
#           installs and updates too
#
# Takes `--product agentk|meko|present|db-migrate` (default agentk) out of the script's arguments and sets:
#
#   product       agentk, meko, present or db-migrate
#   tag_prefix    the prefix of the product's new tags: tag = <tag_prefix><version>
#   tag_prefixes  every prefix the product's tags have used, newest scheme first
#   major         the major version of the product's new releases: 1 for Kode and Meko (their
#                 releases were 0.… before), 0 for Present and DB Migrate. Versions are
#                 <major>.<UTC date>.<n>
#   scope         an extended regex for the `(<component>[/<area>])` of the subjects that may
#                 release the product, and
#   exclude       one for those that don't, even though scope matches them. Meko takes the
#                 subjects that name meko, alone or in a list (feat(agentk,meko): ...),
#                 Present those that name present, and DB Migrate those that name db-migrate.
#                 Kode takes every subject but those that name only meko, present (or
#                 presenter, Present's component before it was present) or db-migrate: agentk,
#                 repo, lists naming agentk or repo, and old subjects with no
#                 component or with the free-form one subjects had before 2026-10-20. So a
#                 subject naming agentk and meko releases both
#
# and newest_tag, which prints the product's newest tag (by version, across its prefixes).

product=agentk
_args=''
while [ $# -gt 0 ]; do
  case $1 in
    --product) [ $# -ge 2 ] || { echo "--product needs a value: agentk, meko, present or db-migrate" >&2; exit 2; }; product=$2; shift 2 ;;
    --product=*) product=${1#--product=}; shift ;;
    *) _args="$_args '$(printf '%s' "$1" | sed "s/'/'\\\\''/g")'"; shift ;;
  esac
done
eval "set -- $_args"
unset _args

case $product in
  agentk)
    tag_prefix=kode-v
    tag_prefixes='kode-v agentk-v v'
    major=1
    scope='(\([^)]*\))?'
    exclude='\((meko|present|presenter|db-migrate)(/[^,)]*)?(,(meko|present|presenter|db-migrate)(/[^,)]*)?)*\)'
    ;;
  meko)
    tag_prefix=meko-v
    tag_prefixes='meko-v'
    major=1
    scope='\(([^,)]*,)*meko(/[^,)]*)?(,[^)]*)?\)'
    exclude=''
    ;;
  present)
    tag_prefix=present-v
    tag_prefixes='present-v'
    major=0
    scope='\(([^,)]*,)*present(/[^,)]*)?(,[^)]*)?\)'
    exclude=''
    ;;
  db-migrate)
    tag_prefix=db-migrate-v
    tag_prefixes='db-migrate-v'
    major=0
    scope='\(([^,)]*,)*db-migrate(/[^,)]*)?(,[^)]*)?\)'
    exclude=''
    ;;
  *) echo "unknown product: $product (agentk, meko, present or db-migrate)" >&2; exit 2 ;;
esac

# The product's newest tag of the form <prefix><major>.<date>.<n>[-<pre>], of any major, or nothing.
# A higher major sorts above any lower one, and a release above its own prereleases.
newest_tag() {
  for _p in $tag_prefixes; do
    git tag -l "${_p}[0-9]*" | sed -n "s/^\\(${_p}\\)\\([0-9][0-9]*\\.[0-9][0-9]*\\.[0-9][0-9]*\\)\\(-.*\\)\\{0,1\\}\$/\\2 \\3 &/p"
  done | awk '
    {
      split($1, v, ".")
      pre = (NF == 3) ? $2 : ""
      tag = $NF
      if (best == "" || v[1] + 0 > b[1] + 0 ||
          (v[1] + 0 == b[1] + 0 && (v[2] + 0 > b[2] + 0 ||
          (v[2] + 0 == b[2] + 0 && (v[3] + 0 > b[3] + 0 ||
          (v[3] + 0 == b[3] + 0 && bpre != "" && (pre == "" || pre > bpre))))))) {
        best = tag; bpre = pre; b[1] = v[1]; b[2] = v[2]; b[3] = v[3]
      }
    }
    END { if (best != "") print best }'
}
