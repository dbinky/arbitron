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
#    reused_worktree, workspace, repo_url, run_id}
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
# On both paths, when <trusted root>/git-identity.json ({name, email}, written
# by the owner) is a valid regular file, user.name and user.email are set in
# the clone's local config, which the worktree shares. Otherwise they are left
# alone; this never fails init.
# base_sha is always the merge-base of the branch and the target, so a
# resumed branch is judged against where it actually forked (§3).
#
# Exit 2: bad input (nothing printed), or a trusted root inside the
# workspace. Exit 1: git failure, target missing on origin, or no
# merge-base. Git output goes to stderr.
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
  BASE_SHA="$(tg merge-base "$ARB_HEAD" refs/arb/target)" || fail "no merge-base between $BRANCH and $TARGET"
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
  BASE_SHA="$(gx -C "$WORK" merge-base HEAD "refs/remotes/origin/$TARGET")" ||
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
}
set_identity

jq -n --arg work "$WORK" --arg src "$SRC" --arg br "$BRANCH" --arg t "$TARGET" --arg slug "$SLUG" \
  --arg base "$BASE_SHA" --arg head "$HEAD_SHA" --argjson resumed "$RESUMED" --argjson reused "$REUSED" \
  --arg ws "$WS" --arg url "$REPO_URL" --arg run "$RUN_ID" \
  '{work_dir:$work, src_dir:$src, branch:$br, target:$t, slug:$slug, base_sha:$base, head_sha:$head,
    resumed:$resumed, reused_worktree:$reused, workspace:$ws, repo_url:$url, run_id:$run}'
