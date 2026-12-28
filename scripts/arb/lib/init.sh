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
# with it (git merge --no-ff --no-edit, decision 0201), so the doer and gates
# work on the merged tree. The target is the fresh clone's origin/<target>, or
# on reuse the trusted fetch's; reuse gets its objects by a local pack from
# the trusted repo. A branch that already holds the tip is left as it is. A
# conflict is reported (target and paths), the merge aborted, and init exits 1
# with the branch at its previous head; nothing resolves it. A reused work
# tree's config is a doer's: the merge runs no hook, signer, fetch or
# transport, and init refuses before it when config defines a filter, merge
# # driver, hook or alternate-refs command, or info/attributes sets merge or uses
# a macro of the tracked .gitattributes. The merge reads .gitattributes from
# HEAD, not the work tree. Rename handling is pinned. A merge that would overwrite an untracked or ignored file
# fails init before it starts.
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
# mg: the git of the merge, in a work tree whose config a doer may control. No
# hook, fsmonitor, lazy fetch, transport, maintenance, signing or remembered
# resolution; no system or global config; no graft; and no configured merge
# strategy or option.
mg() {
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_ATTR_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
    GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL='' GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null \
    GIT_ATTR_SOURCE=HEAD \
    git --no-pager -C "$WORK" -c core.hooksPath=/dev/null -c core.fsmonitor=false \
    -c core.attributesFile=/dev/null -c core.commitGraph=false -c maintenance.auto=false -c gc.auto=0 \
    -c submodule.recurse=false -c fetch.recurseSubmodules=false -c rerere.enabled=false \
    -c rerere.autoupdate=false -c merge.autostash=false -c commit.gpgSign=false \
    -c merge.verifySignatures=false -c "branch.$BRANCH.mergeOptions=" -c pull.twohead=ort \
    -c merge.default=text -c merge.renormalize=false -c merge.renames=true -c merge.renameLimit=7000 \
    -c merge.directoryRenames=conflict "$@"
}

# refuse_unsafe: fails when the work tree's effective config (includes and
# worktree config followed) defines a command the merge could run. Only key
# names are read. info/attributes is untracked, so it must not set merge, nor
# use a macro of HEAD's .gitattributes (which may expand to merge).
refuse_unsafe() {
  _keys="$(mktemp)" || fail "cannot inspect the git config (mktemp)"
  mg config --includes --list --name-only -z > "$_keys" 2>/dev/null ||
    { rm -f "$_keys"; fail "cannot inspect the git config; not merging"; }
  _bad="$(tr '\000' '\n' < "$_keys" | LC_ALL=C grep -iE \
    '^(filter\..*\.(smudge|clean|process)|merge\..*\.driver|hook\..*\.command|core\.alternaterefscommand)$' |
    head -n 1 | LC_ALL=C tr -d '[:cntrl:]')"
  rm -f "$_keys"
  [ -z "$_bad" ] || fail "unsafe git setting '$_bad' in the work tree's config; not merging"
  _gd="$(mg rev-parse --path-format=absolute --git-common-dir)" || fail "cannot inspect the git directory"
  _at="$_gd/info/attributes"
  [ -e "$_at" ] || return 0
  [ -f "$_at" ] && [ -r "$_at" ] || fail "cannot inspect info/attributes; not merging"
  _rc=0
  LC_ALL=C grep -qE '^[[:space:]]*[^#[:space:]].*[[:space:]][-!]?merge([=[:space:]]|$)' "$_at" || _rc=$?
  [ "$_rc" -eq 1 ] || fail "info/attributes in the git directory sets merge; not merging"
  refuse_macros "$_at"
}

# refuse_macros <info/attributes>: macros are defined in the top-level
# .gitattributes, which mg reads from HEAD. Using one at all is refused, so
# nested macros need no expanding.
refuse_macros() {
  _rules="$(mktemp)" || fail "cannot inspect info/attributes (mktemp)"
  _entry="$(mg ls-tree HEAD -- .gitattributes)" || { rm -f "$_rules"; fail "cannot inspect .gitattributes; not merging"; }
  if [ -n "$_entry" ]; then
    mg cat-file blob HEAD:.gitattributes > "$_rules" ||
      { rm -f "$_rules"; fail "cannot inspect .gitattributes; not merging"; }
  fi
  _rc=0
  LC_ALL=C awk '
    { gsub(/\r/, "") }
    FILENAME == ARGV[1] {
      sub(/^\357\273\277/, "")
      if (sub(/^[ \t]*"?\[attr\][ \t]*/, "")) { name = $1; sub(/"$/, "", name); macro[name] = 1 }
      next
    }
    !/^[ \t]*#/ { for (i = 2; i <= NF; i++) if ($i in macro) exit 3 }
  ' "$_rules" "$1" || _rc=$?
  rm -f "$_rules"
  [ "$_rc" -eq 0 ] || fail "info/attributes in the git directory uses an attribute macro; not merging"
}

# import_target: the pinned target's objects and tracking ref, from the trusted
# repo into the reused work tree (nothing is fetched there).
import_target() {
  _pack="$(mktemp)" || fail "cannot stage the target's objects (mktemp)"
  printf '%s\n^%s\n' "$TARGET_SHA" "$PRE_HEAD" | tg pack-objects --quiet --revs --stdout > "$_pack" ||
    { rm -f "$_pack"; fail "cannot pack the target's objects"; }
  mg index-pack --stdin < "$_pack" >/dev/null || { rm -f "$_pack"; fail "cannot import the target's objects"; }
  rm -f "$_pack"
  mg cat-file -e "$TARGET_SHA^{commit}" || fail "the imported target is incomplete"
  mg update-ref --no-deref "refs/remotes/origin/$TARGET" "$TARGET_SHA" || fail "cannot update origin/$TARGET"
}

# merge_origin: the merge commit, under the trusted identity when init set it,
# else the identity git would otherwise use (read before config is isolated).
merge_origin() {
  set --
  for _k in user.name user.email author.name author.email committer.name committer.email; do
    if [ "$ID_SET" = true ]; then
      case "$_k" in *.name) _v="$ID_NAME" ;; *) _v="$ID_EMAIL" ;; esac
    else
      _v="$(gx -C "$WORK" config --get "$_k" 2>/dev/null)" || continue
    fi
    set -- "$@" -c "$_k=$_v"
  done
  mg "$@" merge --no-ff --no-edit --no-gpg-sign --no-stat "refs/remotes/origin/$TARGET" 1>&2
}

# refuse_overwrite: git merge overwrites ignored files, and its
# --no-overwrite-ignore only covers fast-forwards. So compute the merge result
# without touching the work tree, and fail if a path it adds is, holds or sits
# under a file git does not track.
refuse_overwrite() {
  _rc=0
  _tree="$(mg merge-tree --write-tree HEAD "refs/remotes/origin/$TARGET")" || _rc=$?
  [ "$_rc" -le 1 ] || fail "merging target '$TARGET' failed; the merge result cannot be computed"
  _tree="$(printf '%s\n' "$_tree" | head -n 1)"
  _tmp="$(mktemp -d)" || fail "cannot compare the merge with the work tree (mktemp)"
  { mg diff-tree -r -z --no-renames --name-only --diff-filter=A "$PRE_HEAD" "$_tree" > "$_tmp/added" &&
    mg ls-files -z --others > "$_tmp/others" &&
    _hit="$(jq -rn --rawfile a "$_tmp/added" --rawfile o "$_tmp/others" '
      def paths: split("\u0000") | map(select(length > 0) | rtrimstr("/"));
      def parents: split("/") as $p | range(1; $p | length) as $i | $p[:$i] | join("/");
      def set(f): reduce f as $x ({}; .[$x] = true);
      ($a | paths) as $added | set($added[]) as $files | set($added[] | parents) as $dirs |
      first($o | paths[] | select($files[.] or $dirs[.] or any(parents; $files[.]))) |
      "file: " + .')"; } ||
    { rm -rf "$_tmp"; fail "cannot compare the merge with the work tree; not merging"; }
  rm -rf "$_tmp"
  # _hit is prefixed: a name of only newlines is stripped to nothing by $().
  [ -z "$_hit" ] || fail "merging target '$TARGET' failed: it would overwrite the untracked or ignored
$_hit"
}

merge_target() {
  refuse_unsafe
  if mg rev-parse -q --verify MERGE_HEAD >/dev/null; then
    fail "a merge is already in progress in $WORK; not merging $TARGET"
  fi
  [ "$REUSED" = false ] || import_target
  refuse_overwrite
  if ! merge_origin; then
    _paths="$(mg ls-files -u | cut -f2 | sort -u)" || _paths="(cannot be listed)"
    if mg rev-parse -q --verify MERGE_HEAD >/dev/null; then
      mg merge --abort 1>&2 || fail "merging target '$TARGET' failed and the merge could not be aborted"
    fi
    [ "$(mg rev-parse HEAD)" = "$PRE_HEAD" ] || fail "merging target '$TARGET' failed and HEAD was not restored"
    [ -z "$_paths" ] || fail "merge conflict with target '$TARGET' in:
$_paths"
    fail "merging target '$TARGET' failed; the branch is left at $PRE_HEAD"
  fi
  if [ "$REUSED" = true ]; then
    arb_sync || fail "$ARB_ERR"
    HEAD_SHA="$ARB_HEAD"
    _parents="$(tg rev-list --parents -n 1 "$HEAD_SHA")"
    BASE_SHA="$(tg merge-base "$HEAD_SHA" "$TARGET_SHA")" || fail "no merge-base after merging $TARGET"
  else
    HEAD_SHA="$(mg rev-parse HEAD)"
    _parents="$(mg rev-list --parents -n 1 HEAD)"
    BASE_SHA="$(mg merge-base HEAD "$TARGET_SHA")" || fail "no merge-base after merging $TARGET"
  fi
  [ "$_parents" = "$HEAD_SHA $PRE_HEAD $TARGET_SHA" ] || fail "the merge of '$TARGET' is not the expected merge commit"
  MERGED=true
}

ID_SET=false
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
