#!/bin/sh
# init.sh: creates or resumes the ARB work branch arb/<slug> in a clone under
# the instance workspace (ARB design §13 step 3, §15 decision 6).
#
# stdin (one JSON object):
#   workspace   absolute instance workspace ({{workspace}})
#   repo_url    https://, ssh://, git@host:path or file:// clone URL
#   slug        branch label; lowered and reduced to [a-z0-9-]
#   target      the branch the work PRs into: main or an epic branch
#
# stdout (one JSON object):
#   {work_dir, src_dir, branch, target, slug, base_sha, head_sha, resumed,
#    reused_worktree, merged_target, workspace, repo_url, run_id}
# This output is TRUSTED by later nodes (trust.sh): gates.sh and
# finalize-pr.sh read it by the key their --init-key argument names. run_id is
# the git blob id of the workspace path.
#
# work_dir is <workspace>/work, a worktree of the clone at <workspace>/src.
#   - work_dir already a worktree of branch arb/<slug> from the same repo_url:
#     reused as is (local commits and edits kept). It has been in a doer's
#     hands, so NO git command fetches in it (its remotes, transport and
#     credential config could run code with the operator's credentials):
#     its HEAD and the target are fetched into the trusted repo instead
#     (trust.sh: <trusted root>/repos/<run_id>), and base_sha and head_sha
#     come from there.
#   - else the clone is made fresh; if origin has arb/<slug> it is checked out
#     (resumed), otherwise arb/<slug> is cut from origin/<target>.
# A resumed branch (both resume paths) that lacks the target's tip is merged
# with it (decision 0201), so the doer and gates work on the merged tree. The
# target is the fresh clone's origin/<target>, or on reuse the trusted fetch's.
# A branch that already holds the tip is left as it is.
#   - Git decides the merge (merge-tree, ort, no strategy option) in a private
#     scratch repository holding only the two histories: no config, attributes,
#     index or hooks of the work tree, and attributes from the empty tree. A
#     conflict is reported (target and paths) and nothing is touched.
#   - Git's checkout --no-overwrite-ignore publishes exactly that commit, from a
#     clean git directory bound to the work tree and its index, so untracked and
#     ignored files are compared byte for byte and never overwritten. Staged
#     changes refuse it; unrelated unstaged edits are kept.
#   - The branch ref moves last, compare-and-swap on the old head. A failure
#     or a HUP, INT or TERM, restores the index and the affected paths and
#     leaves the old head. A restore that fails or cannot be verified is said
#     so on stderr; if the branch may still be at the merge, the merge's index
#     and files stay with it.
# On both paths, when <trusted root>/git-identity.json ({name, email}, written
# by the owner) is a valid regular file, user.name and user.email are set in
# the clone's local config, which the worktree shares. Otherwise they are left
# alone; this never fails init.
# base_sha is always the merge-base of the branch and the target (§3): after a
# merge that is the merged target tip. head_sha is the head after init, and
# merged_target is true only when this invocation made a merge commit.
#
# Exit 2: bad input (nothing printed), or a trusted root inside the
# workspace. Exit 1: git failure, target missing on origin, no merge-base,
# a merge conflict or an unsafe setting. Git output goes to stderr.
# shellcheck disable=SC2153,SC2034 # TREPO, INIT_* and ARB_* are shared with trust.sh
set -eu

die() { echo "init: $*" >&2; exit 2; }
fail() { echo "init: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

WS="$(get workspace)"
REPO_URL="$(get repo_url)"
SLUG_IN="$(get slug)"
TARGET="$(get target)"

[ -n "$WS" ] || die "workspace not set"
case "$WS" in /*) ;; *) die "workspace must be absolute: $WS" ;; esac
[ -n "$REPO_URL" ] || die "repo_url not set"
[ -n "$SLUG_IN" ] || die "slug not set"
[ -n "$TARGET" ] || die "target not set"

# SECURITY: repo_url reaches `git clone`. A leading "-" is an option and ext::
# runs commands; allow only these transports and pass the URL after "--".
case "$REPO_URL" in
  -*) die "repo_url must not begin with '-'" ;;
  https://*|ssh://*|file://*|git@*:*) ;;
  *) die "repo_url is not an allowed git URL (https://, ssh://, git@host:path, file://)" ;;
esac

# check_ref <name> <value>: no leading '-', and a valid branch name.
check_ref() {
  case "$2" in -*) die "$1 must not begin with '-': $2" ;; esac
  git check-ref-format "refs/heads/$2" >/dev/null 2>&1 || die "$1 is not a valid branch name: $2"
}
check_ref target "$TARGET"

SLUG="$(printf '%s' "$SLUG_IN" | tr '[:upper:]' '[:lower:]' | tr -cs 'a-z0-9' '-' | sed 's/^-*//; s/-*$//')"
[ -n "$SLUG" ] || die "slug has no usable characters: $SLUG_IN"
BRANCH="arb/$SLUG"
check_ref branch "$BRANCH"
[ "$BRANCH" != "$TARGET" ] || die "target must not be the work branch itself: $TARGET"

# gx: git that never runs a hook or fsmonitor from a repo's own config. A
# reused worktree has been in a doer's hands since the last run.
gx() { git -c core.hooksPath=/dev/null -c core.fsmonitor=false "$@"; }

SRC="$WS/src"
WORK="$WS/work"
REUSED=false
RESUMED=false
MERGED=false

reusable() {
  [ -d "$WORK" ] || return 1
  [ "$(gx -C "$WORK" rev-parse --show-toplevel 2>/dev/null)" = "$WORK" ] || return 1
  [ "$(gx -C "$WORK" symbolic-ref --short -q HEAD 2>/dev/null)" = "$BRANCH" ] || return 1
  [ "$(gx -C "$WORK" remote get-url origin 2>/dev/null)" = "$REPO_URL" ] || return 1
}

# run_id names this run's trusted state (trust.sh): stable for the workspace,
# so a re-run of init in the same instance keeps its gate evidence.
RUN_ID="$(printf '%s' "$WS" | git hash-object --stdin)"

if reusable; then
  REUSED=true
  RESUMED=true
  arb_trusted_root || die "$ARB_ERR"
  WS_N="${WS%/}"
  case "$TR/" in "$WS_N"/*) die "the trusted root is inside the workspace" ;; esac
  case "$WS_N/" in "$TR"/*) die "the workspace is inside the trusted root" ;; esac
  INIT_RUN="$RUN_ID"; INIT_WORK="$WORK"; INIT_REPO="$REPO_URL"; INIT_TARGET="$TARGET"
  arb_sync || fail "$ARB_ERR"
  arb_fetch_target || fail "target '$TARGET' not found on origin ($ARB_ERR)"
  TARGET_SHA="$(tg rev-parse --verify -q 'refs/arb/target^{commit}')" || fail "target '$TARGET' is not a commit"
  BASE_SHA="$(tg merge-base "$ARB_HEAD" "$TARGET_SHA")" || fail "no merge-base between $BRANCH and $TARGET"
  HEAD_SHA="$ARB_HEAD"
else
  # Per-instance scratch: anything here that is not the branch's worktree is
  # a leftover from a failed attempt (the work itself lives on the remote).
  rm -rf "$SRC" "$WORK"
  mkdir -p "$WS"
  gx clone --quiet --no-checkout -- "$REPO_URL" "$SRC" 1>&2 || fail "clone failed: $REPO_URL"
  gx -C "$SRC" rev-parse --verify -q "refs/remotes/origin/$TARGET" >/dev/null ||
    fail "target '$TARGET' not found on origin"
  if gx -C "$SRC" rev-parse --verify -q "refs/remotes/origin/$BRANCH" >/dev/null; then
    RESUMED=true
    gx -C "$SRC" worktree add --quiet --no-track -b "$BRANCH" "$WORK" "refs/remotes/origin/$BRANCH" 1>&2
    gx -C "$WORK" branch --quiet --set-upstream-to="origin/$BRANCH" 1>&2
  else
    gx -C "$SRC" worktree add --quiet --no-track -b "$BRANCH" "$WORK" "refs/remotes/origin/$TARGET" 1>&2
  fi
  # A fresh clone: nothing in it has been in a doer's hands yet.
  TARGET_SHA="$(gx -C "$SRC" rev-parse --verify -q "refs/remotes/origin/$TARGET^{commit}")" ||
    fail "target '$TARGET' is not a commit"
  BASE_SHA="$(gx -C "$WORK" merge-base HEAD "$TARGET_SHA")" ||
    fail "no merge-base between $BRANCH and origin/$TARGET"
  HEAD_SHA="$(gx -C "$WORK" rev-parse HEAD)"
fi

# set_identity: the clone-local commit identity from the trusted root (decision
# 0194). Optional: every failure leaves init's result unchanged, and the
# identity is never printed. jq judges the decoded strings, before shell
# extraction could drop a trailing newline or a NUL.
physical() { (cd -P -- "$1" 2>/dev/null && pwd -P); }

# own_clone <physical workspace>: true when $SRC/.git is a real directory in the
# workspace, its config is not a symlink, and both the work tree and $SRC use it
# as their shared git directory. A reused workspace may hold anything, so $SRC is
# inspected only once the work tree is known to share it.
own_clone() {
  [ ! -L "$SRC" ] && [ ! -L "$SRC/.git" ] && [ ! -L "$SRC/.git/config" ] || return 1
  for _d in "$WORK" "$SRC"; do
    _c="$(gx -C "$_d" rev-parse --path-format=absolute --git-common-dir 2>/dev/null)" || return 1
    [ "$(physical "$_c")" = "$1/src/.git" ] || return 1
  done
}

set_identity() {
  arb_trusted_root || return 0
  # Compared as physical paths: symlinks and ".." must not hide an overlap.
  _ws="$(physical "$WS")" || return 0
  _tr="$(physical "$TR")" || return 0
  [ "$_ws" != / ] && [ "$_tr" != / ] || return 0
  case "$_tr/" in "$_ws"/*) return 0 ;; esac
  case "$_ws/" in "$_tr"/*) return 0 ;; esac
  _f="$_tr/git-identity.json"
  [ -f "$_f" ] && [ ! -L "$_f" ] || return 0
  _id="$(jq -cs 'def ok: type == "string" and length > 0 and (explode | all(. != 0 and . != 10));
      if length == 1 and (.[0] | type == "object" and (.name | ok) and (.email | ok)
          and (.email | [explode[] | select(. == 64)] | length) == 1)
      then .[0] else empty end' "$_f" 2>/dev/null)" || return 0
  [ -n "$_id" ] || return 0
  own_clone "$_ws" || return 0
  _name="$(printf '%s' "$_id" | jq -r .name 2>/dev/null)" || return 0
  _email="$(printf '%s' "$_id" | jq -r .email 2>/dev/null)" || return 0
  gx -C "$SRC" config --local --replace-all -- user.name "$_name" >/dev/null 2>&1 || return 0
  gx -C "$SRC" config --local --replace-all -- user.email "$_email" >/dev/null 2>&1 || return 0
  ID_SET=true ID_NAME="$_name" ID_EMAIL="$_email"
}
# neutral <command>...: run with no inherited git environment (bar the commit
# identity), no system or global config or attributes, no lazy fetch, no
# transport, no replace object and no graft.
neutral() (
  for _v in $(env | sed -n 's/^\(GIT_[A-Za-z0-9_]*\)=.*/\1/p'); do
    case "$_v" in GIT_AUTHOR_*|GIT_COMMITTER_*) ;; *) unset "$_v" ;; esac
  done
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_ATTR_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
    GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL='' GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null
  export GIT_CONFIG_NOSYSTEM GIT_CONFIG_GLOBAL GIT_ATTR_NOSYSTEM GIT_TERMINAL_PROMPT \
    GIT_NO_LAZY_FETCH GIT_ALLOW_PROTOCOL GIT_NO_REPLACE_OBJECTS GIT_GRAFT_FILE
  exec "$@"
)

# ng <env assignment or git argument>...: neutral git with the pinned settings.
# Leading NAME=value arguments are added to its environment.
ng() {
  # shellcheck disable=SC2016
  neutral sh -c '
    n=0
    for a; do case "$a" in GIT_*=*) export "${a?}"; n=$((n + 1)) ;; *) break ;; esac; done
    shift "$n"
    exec git --no-pager -c core.hooksPath=/dev/null -c core.fsmonitor=false \
      -c core.attributesFile=/dev/null -c core.excludesFile=/dev/null -c core.commitGraph=false \
      -c core.splitIndex=false -c core.untrackedCache=false -c core.logAllRefUpdates=false \
      -c maintenance.auto=false -c gc.auto=0 -c submodule.recurse=false -c fetch.recurseSubmodules=false \
      -c rerere.enabled=false -c rerere.autoupdate=false -c merge.autostash=false -c commit.gpgSign=false \
      -c merge.renames=true -c merge.directoryRenames=conflict -c merge.renormalize=false \
      -c advice.detachedHead=false -c advice.graftFileDeprecated=false "$@"' ng "$@"
}

# sg: git in the scratch repository, which decides the merge. Attributes come
# from the empty tree. vg: the clean view that writes to the real object store
# and refs. wg: the scratch repository bound to the real work tree and index.
sg() { ng GIT_DIR="$SG" GIT_ATTR_SOURCE="$EMPTY" "$@"; }
vg() { ng GIT_DIR="$SCR/view" GIT_OBJECT_DIRECTORY="$CD/objects" "$@"; }
wg() { ng GIT_DIR="$SG" GIT_WORK_TREE="$WORK" GIT_INDEX_FILE="$GD/index" GIT_ATTR_SOURCE="$EMPTY" -C "$WORK" "$@"; }
# from: git in the repository that holds the pinned commits (the trusted repo
# on reuse, else the fresh clone).
from() { if [ "$REUSED" = true ]; then tg "$@"; else ng -C "$SRC" "$@"; fi; }

# bind_metadata: sets GD (the work tree's git directory) and CD (the common
# one), and refuses anything that would send a write outside the workspace.
bind_metadata() {
  GD="$(gx -C "$WORK" rev-parse --path-format=absolute --git-dir)" || fail "cannot inspect the git directory"
  CD="$(gx -C "$WORK" rev-parse --path-format=absolute --git-common-dir)" || fail "cannot inspect the git directory"
  [ "$(gx -C "$WORK" rev-parse --show-ref-format)" = files ] || fail "unsupported ref storage; not merging"
  _pws="$(physical "$WS")" || fail "cannot resolve the workspace"
  _pcd="$(physical "$CD")" || fail "cannot resolve the git directory"
  _pgd="$(physical "$GD")" || fail "cannot resolve the git directory"
  case "$_pcd/" in "${_pws%/}"/?*) ;; *) fail "the git directory is outside the workspace; not merging" ;; esac
  case "$_pgd/" in "$_pcd"/*) ;; *) fail "the work tree's git directory is not under the common one; not merging" ;; esac
  CD="$_pcd"; GD="$_pgd"
  for _p in "$CD/objects" "$CD/objects/pack" "$CD/refs" "$CD/packed-refs" "$GD/index"; do
    [ ! -L "$_p" ] || fail "'$_p' is a symbolic link; not merging"
  done
  _links="$(find "$CD/refs" -type l | head -n 1)" || fail "cannot inspect the refs"
  [ -z "$_links" ] || fail "the refs hold a symbolic link; not merging"
}

# copy_pack <from command> <to command> <revision lines>: a checked pack copy.
copy_pack() {
  printf '%s\n' "$3" | "$1" pack-objects --quiet --revs --stdout > "$SCR/pack" || fail "cannot pack the target's objects"
  "$2" index-pack --stdin < "$SCR/pack" >/dev/null || fail "cannot import the target's objects"
}

# scratch_repo: SG, a private repository with an empty template and no
# checkout, holding the two pinned histories; and the clean view.
scratch_repo() {
  _fmt="$(from rev-parse --show-object-format)" || fail "cannot read the object format"
  mkdir "$SCR/template" || fail "cannot create the scratch repository"
  ng init -q --template="$SCR/template" --object-format="$_fmt" "$SCR/merge" 1>&2 ||
    fail "cannot create the scratch repository"
  ng init -q --bare --template="$SCR/template" --object-format="$_fmt" "$SCR/view" 1>&2 ||
    fail "cannot create the scratch repository"
  SG="$SCR/merge/.git"
  EMPTY="$(ng GIT_DIR="$SG" mktree </dev/null)" || fail "cannot create the empty tree"
  copy_pack from sg "$PRE_HEAD
$TARGET_SHA"
  sg cat-file -e "$PRE_HEAD^{commit}" && sg cat-file -e "$TARGET_SHA^{commit}" ||
    fail "the pinned commits are incomplete"
  [ "$(sg merge-base "$PRE_HEAD" "$TARGET_SHA")" = "$BASE_SHA" ] || fail "unexpected merge-base with $TARGET"
  # The view's refs are the real ones, so locks and old values are checked there.
  rm -rf "$SCR/view/refs" && ln -s "$CD/refs" "$SCR/view/refs" &&
    ln -s "$CD/packed-refs" "$SCR/view/packed-refs" || fail "cannot bind the refs"
}

# merge_commit: sets TREE and MERGE from git's own verdict in the scratch repo.
# The identity is the trusted one when init set it, else the one git would
# otherwise use, read as data.
merge_commit() {
  _rc=0
  sg merge-tree --write-tree --name-only "$PRE_HEAD" "$TARGET_SHA" > "$SCR/merge.out" || _rc=$?
  if [ "$_rc" -eq 1 ]; then
    fail "merge conflict with target '$TARGET' in:
$(tail -n +2 "$SCR/merge.out")"
  fi
  [ "$_rc" -eq 0 ] || fail "merging target '$TARGET' failed; the branch is left at $PRE_HEAD"
  TREE="$(head -n 1 "$SCR/merge.out")"
  set --
  for _k in user.name user.email author.name author.email committer.name committer.email; do
    if [ "$ID_SET" = true ]; then
      case "$_k" in *.name) _v="$ID_NAME" ;; *) _v="$ID_EMAIL" ;; esac
    else
      _v="$(gx -C "$WORK" config --get "$_k" 2>/dev/null)" || continue
    fi
    set -- "$@" -c "$_k=$_v"
  done
  MERGE="$(sg "$@" commit-tree --no-gpg-sign "$TREE" -p "$PRE_HEAD" -p "$TARGET_SHA" \
    -m "Merge remote-tracking branch 'origin/$TARGET' into $BRANCH")" ||
    fail "merging target '$TARGET' failed; no merge commit could be made"
}

# The paths below are NUL-delimited from git to xargs: none is ever decoded.

# BACKUP <dir> <path>...: saves what the work tree holds at each path, or at
# the first of its parents that is not a directory, without following links.
# shellcheck disable=SC2016
BACKUP='b="$1"; shift
for p; do
  case "/$p/" in */../*|*/./*|*//*|*/.[gG][iI][tT]/*) echo "init: unsafe path in the merge" >&2; exit 255 ;; esac
  pre= rest="$p"
  while :; do
    pre="${pre:+$pre/}${rest%%/*}"
    [ ! -L "./$pre" ] && [ -d "./$pre" ] || break
    mode="$(stat -c %a "./$pre" 2>/dev/null || stat -f %Lp "./$pre")" || exit 255
    printf "%s\0%s\0" "$mode" "$pre" >> "$b/modes"
    [ "$pre" != "$p" ] || break
    rest="${rest#*/}"
  done
  slot="$(mktemp -d "$b/slot.XXXXXX")" || exit 255
  if [ -e "./$pre" ] || [ -L "./$pre" ]; then cp -a "./$pre" "$slot/o" || exit 255; fi
  printf "%s\0%s\0" "$slot" "$pre" >> "$b/roots"
done'
# REMOVE and RESTORE <slot> <path>...: every changed path is removed, then put
# back. A path still identical to its saved copy is left alone, and one that
# fails does not stop the others: the status reports it.
# Neither goes through a symbolic link: a path below one is not removed through
# it, and each destination is removed before its copy, so a root saved twice (a
# link above several changed paths) is never copied into its own referent.
# intact <copy> <path>: same type, mode, target or bytes, all the way down.
# shellcheck disable=SC2016
LINKED='linked() {
  a="$1"
  while :; do
    case "$a" in */*) a="${a%/*}" ;; *) return 1 ;; esac
    [ ! -L "./$a" ] || return 0
  done
}
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }
intact() (
  if [ -L "$1" ] || [ -L "$2" ]; then
    [ -L "$1" ] && [ -L "$2" ] && [ "$(readlink "$1")" = "$(readlink "$2")" ]
    exit
  fi
  [ -e "$1" ] && [ -e "$2" ] && [ "$(mode "$1")" = "$(mode "$2")" ] || exit 1
  if [ -d "$1" ]; then
    [ -d "$2" ] || exit 1
    for e in "$1"/* "$1"/.[!.]* "$1"/..?*; do
      [ ! -e "$e" ] && [ ! -L "$e" ] || intact "$e" "$2/${e##*/}" || exit 1
    done
    for e in "$2"/* "$2"/.[!.]* "$2"/..?*; do
      [ ! -e "$e" ] && [ ! -L "$e" ] || [ -e "$1/${e##*/}" ] || [ -L "$1/${e##*/}" ] || exit 1
    done
  elif [ -f "$1" ]; then
    [ -f "$2" ] && cmp -s "$1" "$2"
  else
    { [ -p "$1" ] && [ -p "$2" ]; } || { [ -S "$1" ] && [ -S "$2" ]; }
  fi
)
'
# shellcheck disable=SC2016
REMOVE="$LINKED"'rc=0
while [ $# -gt 0 ]; do
  o="$1/o" p="$2"; shift 2
  linked "$p" || intact "$o" "./$p" || rm -rf "./$p" || rc=1
done
exit "$rc"'
# shellcheck disable=SC2016
RESTORE="$LINKED"'rc=0
while [ $# -gt 0 ]; do
  o="$1/o" p="$2"; shift 2
  [ -e "$o" ] || [ -L "$o" ] || continue
  if linked "$p"; then rc=1; continue; fi
  ! intact "$o" "./$p" || continue
  case "$p" in */*) mkdir -p "./${p%/*}" || { rc=1; continue; } ;; esac
  rm -rf "./$p" || rc=1
  if [ -d "$o" ] && [ ! -L "$o" ]; then
    mkdir -p "./$p" && cp -af "$o/." "./$p/" || rc=1
  else
    cp -af "$o" "./$p" || rc=1
  fi
done
exit "$rc"'
# shellcheck disable=SC2016
CHMOD='rc=0; while [ $# -gt 0 ]; do [ ! -d "./$2" ] || chmod "$1" "./$2" || rc=1; shift 2; done; exit "$rc"'
# PRESENT <meta> <path>...: index-info lines for the old entries of the changed
# paths that exist in the work tree.
# shellcheck disable=SC2016
PRESENT='while [ $# -gt 0 ]; do
  p="$2"
  set -f; IFS=" "; set -- $1 "$@"; unset IFS; set +f
  mode="${1#:}" sha="$3"; shift 7
  [ "$mode" != 000000 ] && [ "$mode" != 160000 ] || continue
  if [ -e "./$p" ] || [ -L "./$p" ]; then printf "%s %s 0\t%s\0" "$mode" "$sha" "$p"; fi
done'

# in_work <command>...: run it in the work tree.
in_work() ( cd "$WORK" && "$@" )

# restore: puts the index and the affected paths back as they were. Every
# step is tried, whatever the others did.
restore() {
  _bad=0
  cp -p "$SCR/index" "$GD/index" || _bad=1
  if [ -s "$SCR/roots" ]; then
    in_work xargs -0 -n 2 sh -c "$REMOVE" sh < "$SCR/roots" || _bad=1
    in_work xargs -0 -n 2 sh -c "$RESTORE" sh < "$SCR/roots" || _bad=1
  fi
  [ ! -s "$SCR/modes" ] || in_work xargs -0 -n 2 sh -c "$CHMOD" sh < "$SCR/modes" || _bad=1
  return "$_bad"
}

# take_back: moves the branch back from MERGE (compare-and-swap, tried whatever
# an inspection might say), then restores. It succeeds only when the branch is
# then read at PRE_HEAD; else WHY says what is left. When the swap failed and
# the ref is unreadable or still at MERGE, the merge's files stay with it.
take_back() {
  _swapped=true
  vg update-ref --no-deref "refs/heads/$BRANCH" "$PRE_HEAD" "$MERGE" 2>/dev/null || _swapped=false
  _at="$(gx -C "$WORK" rev-parse --verify -q "refs/heads/$BRANCH")" || _at=
  if [ "$_swapped" = false ] && { [ -z "$_at" ] || [ "$_at" = "$MERGE" ]; }; then
    WHY="$BRANCH could NOT be restored to $PRE_HEAD; the work tree and index were left as they are"
    return 1
  fi
  restore || { WHY="the work tree and index could NOT be restored"; return 1; }
  [ "$_at" = "$PRE_HEAD" ] ||
    { WHY="the work tree and index were restored, but $BRANCH could NOT be verified at $PRE_HEAD"; return 1; }
}

# undo <reason>: takes the merge back, then fails.
undo() {
  take_back || fail "merging target '$TARGET' failed: $1; $WHY"
  PENDING=false
  fail "merging target '$TARGET' failed: $1; the branch is left at $PRE_HEAD"
}

# recover: run on exit. A signal (or set -e) that ends init between the first
# write and the verified result takes the merge back.
recover() {
  [ "$PENDING" = true ] || return 0
  take_back || echo "init: $WHY" >&2
}

# on_branch: the work tree's HEAD is still the work branch, a plain ref.
on_branch() {
  [ "$(gx -C "$WORK" symbolic-ref -q HEAD)" = "refs/heads/$BRANCH" ] &&
    ! gx -C "$WORK" symbolic-ref -q "refs/heads/$BRANCH" >/dev/null
}

# publish: moves the work tree, the index and then the branch ref to MERGE.
publish() {
  on_branch && [ "$(gx -C "$WORK" rev-parse "refs/heads/$BRANCH")" = "$PRE_HEAD" ] ||
    fail "merging target '$TARGET' failed: $BRANCH moved during init"
  _rc=0
  wg diff-index --cached --quiet "$PRE_HEAD" -- || _rc=$?
  if [ "$_rc" -eq 1 ]; then
    wg diff-index --cached --name-status "$PRE_HEAD" -- >&2 || true
    fail "merging target '$TARGET' failed: the index has staged changes"
  fi
  [ "$_rc" -eq 0 ] || fail "merging target '$TARGET' failed: cannot inspect the index"
  sg diff-tree -r -z --no-renames --name-only "$PRE_HEAD" "$MERGE" > "$SCR/names" &&
    sg diff-tree -r -z --no-renames "$PRE_HEAD" "$MERGE" > "$SCR/raw" ||
    fail "merging target '$TARGET' failed: cannot list the changed paths"
  cp -p "$GD/index" "$SCR/index" || fail "merging target '$TARGET' failed: cannot save the index"
  : > "$SCR/roots"
  : > "$SCR/modes"
  [ ! -s "$SCR/names" ] || in_work xargs -0 sh -c "$BACKUP" sh "$SCR" < "$SCR/names" ||
    fail "merging target '$TARGET' failed: cannot save the affected paths"

  PENDING=true
  # Fresh entries carry no flag or stat data, so git compares the content: no
  # assume-unchanged, skip-worktree or stale stat can hide an edit.
  if [ -s "$SCR/raw" ]; then
    in_work xargs -0 -n 2 sh -c "$PRESENT" sh < "$SCR/raw" > "$SCR/entries" &&
      wg update-index -z --index-info < "$SCR/entries" || undo "cannot refresh the index"
  fi
  wg update-index -q --refresh >/dev/null || [ $? -eq 1 ] || undo "cannot refresh the index"

  printf '%s\n' "$PRE_HEAD" > "$SG/HEAD" || undo "cannot prepare the checkout"
  wg checkout -q --no-overwrite-ignore --detach "$MERGE" 1>&2 || undo "the work tree cannot be updated"
  [ "$(cat "$SG/HEAD")" = "$MERGE" ] && [ "$(wg write-tree)" = "$TREE" ] || undo "the index does not match the merge"
  # The work tree holds the merge at every changed path (xargs passes them as
  # literal pathspecs).
  if [ -s "$SCR/names" ]; then
    in_work neutral env GIT_INDEX_FILE="$GD/index" xargs -0 git --literal-pathspecs -c core.fsmonitor=false -c core.attributesFile=/dev/null \
      --git-dir="$SG" --work-tree=. --attr-source="$EMPTY" diff-files --quiet -- < "$SCR/names" 1>&2 ||
      undo "the work tree does not match the merge"
  fi

  on_branch || undo "HEAD is no longer $BRANCH"
  # It may move the branch and still fail: undo swaps it back whatever.
  vg update-ref --no-deref "refs/heads/$BRANCH" "$MERGE" "$PRE_HEAD" || undo "cannot update $BRANCH"
}

merge_target() {
  bind_metadata
  [ ! -e "$GD/MERGE_HEAD" ] || fail "a merge is already in progress in $WORK; not merging $TARGET"
  SCR="$(mktemp -d)" || fail "cannot create the scratch repository (mktemp)"
  trap 'trap "" HUP INT TERM; recover; chmod -R u+w "$SCR"; rm -rf "$SCR"' EXIT
  trap 'exit 1' HUP INT TERM
  scratch_repo
  merge_commit
  copy_pack sg vg "$MERGE
^$PRE_HEAD"
  vg cat-file -e "$MERGE^{commit}" || fail "the imported target is incomplete"
  if [ "$REUSED" = true ]; then
    vg update-ref --no-deref "refs/remotes/origin/$TARGET" "$TARGET_SHA" || fail "cannot update origin/$TARGET"
  fi
  publish
  if [ "$REUSED" = true ]; then
    arb_sync || undo "$ARB_ERR"
    HEAD_SHA="$ARB_HEAD"
    _parents="$(tg rev-list --parents -n 1 "$HEAD_SHA")" || undo "cannot verify the merge commit"
    BASE_SHA="$(tg merge-base "$HEAD_SHA" "$TARGET_SHA")" || undo "no merge-base after merging"
  else
    HEAD_SHA="$(vg rev-parse --verify "refs/heads/$BRANCH")" || undo "cannot verify the branch"
    _parents="$(vg rev-list --parents -n 1 "$HEAD_SHA")" || undo "cannot verify the merge commit"
    BASE_SHA="$(vg merge-base "$HEAD_SHA" "$TARGET_SHA")" || undo "no merge-base after merging"
  fi
  [ "$HEAD_SHA" = "$MERGE" ] && [ "$_parents" = "$MERGE $PRE_HEAD $TARGET_SHA" ] &&
    [ "$BASE_SHA" = "$TARGET_SHA" ] || undo "the result is not the expected merge commit"
  PENDING=false
  MERGED=true
}

ID_SET=false
PENDING=false
set_identity
PRE_HEAD="$HEAD_SHA"
if [ "$RESUMED" = true ] && [ "$BASE_SHA" != "$TARGET_SHA" ]; then
  merge_target
fi

jq -n --arg work "$WORK" --arg src "$SRC" --arg br "$BRANCH" --arg t "$TARGET" --arg slug "$SLUG" \
  --arg base "$BASE_SHA" --arg head "$HEAD_SHA" --argjson resumed "$RESUMED" --argjson reused "$REUSED" --argjson merged "$MERGED" \
  --arg ws "$WS" --arg url "$REPO_URL" --arg run "$RUN_ID" \
  '{work_dir:$work, src_dir:$src, branch:$br, target:$t, slug:$slug, base_sha:$base, head_sha:$head,
    resumed:$resumed, reused_worktree:$reused, merged_target:$merged, workspace:$ws, repo_url:$url, run_id:$run}'
