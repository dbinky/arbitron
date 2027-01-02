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
#    reused_worktree, merged_target, pre_merge_head, workspace, repo_url, run_id}
# This output is TRUSTED by later nodes (trust.sh): gates.sh and
# finalize-pr.sh read it by the key their --init-key argument names. run_id is
# the git blob id of the workspace path.
#
# work_dir is <workspace>/work, a worktree of the clone at <workspace>/src.
#   - work_dir already a worktree of branch arb/<slug> from the same repo_url:
#     reused as is (local commits kept). It has been in a doer's
#     hands, so NO git command fetches in it (its remotes, transport and
#     credential config could run code with the operator's credentials):
#     its HEAD and the target are fetched into the trusted repo instead
#     (trust.sh: <trusted root>/repos/<run_id>), and base_sha and head_sha
#     come from there.
#   - else the clone is made fresh; if origin has arb/<slug> it is checked out
#     (resumed), otherwise arb/<slug> is cut from origin/<target>.
# An existing work tree at work_dir is inspected before anything else (record
# 0204): a detached HEAD, an existing merge in progress, or any staged, unstaged
# or untracked change (ignored paths apart), including inside an initialized
# submodule, exits 1 for a decision before anything is fetched, replaced or
# written. The check reads through a private git directory, so no config,
# attribute, filter, fsmonitor or hook of the work tree (or a submodule) takes
# part in it, and index flags and stat data cannot hide an edit. Unsafe or
# failed submodule inspection fails closed.
# A resumed branch (both resume paths) that lacks the target's tip is merged
# with it (decision 0201), so the doer and gates work on the merged tree. The
# target is the fresh clone's origin/<target>, or on reuse the trusted fetch's.
# A branch that already holds the tip is left as it is.
#   - Git decides the merge (merge-tree, ort, no strategy option) in a private
#     scratch repository holding only the two histories: no config, attributes,
#     index or hooks of the work tree, and attributes from the empty tree. A
#     conflict is reported (target and paths) and nothing is touched.
#   - The merge commit needs a configured work tree identity (user.name and
#     user.email, or the trusted record below); the environment, the global and
#     system config and git's guesses do not count.
#   - Git alone publishes it (record 0205): checkout --no-overwrite-ignore
#     --detach of that commit, so ignored files are never overwritten; then
#     update-ref of the branch with the old head as the expected value; then
#     symbolic-ref reattaches HEAD. Nothing is rolled back. A failure or an
#     interruption leaves git's state as it is, and the next run refuses the
#     detached or dirty work tree.
# On both paths, when <trusted root>/git-identity.json ({name, email}, written
# by the owner) is a valid regular file, user.name and user.email are set in
# the clone's local config, which the worktree shares. Otherwise they are left
# alone; this never fails init.
# base_sha is always the merge-base of the branch and the target (§3): after a
# merge that is the merged target tip. head_sha is the head after init, and
# merged_target is true only when this invocation made a merge commit.
# pre_merge_head is the work branch head found before any merge by this
# invocation; it equals head_sha when merged_target is false.
#
# Exit 2: bad input (nothing printed), or a trusted root inside the
# workspace. Exit 1, the decision request path: a dirty or detached work tree,
# git failure, target missing on origin, no merge-base, a merge conflict, no
# identity to commit with or an unsafe setting. Git output goes to stderr.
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

physical() { (cd -P -- "$1" 2>/dev/null && pwd -P); }

SCR=

# neutral <command>...: run with no inherited git environment, no system or global config or attributes, no lazy fetch, no
# transport, no replace object and no graft.
neutral() (
  for _v in $(env | sed -n 's/^\(GIT_[A-Za-z0-9_]*\)=.*/\1/p'); do
    unset "$_v"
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
# and refs. wg: that view bound to the real work tree, HEAD and index; the work
# tree's own config is never loaded.
sg() { ng GIT_DIR="$SG" GIT_ATTR_SOURCE="$EMPTY" "$@"; }
vg() { ng GIT_DIR="$VIEW" GIT_OBJECT_DIRECTORY="$CD/objects" "$@"; }
wg() {
  ng GIT_DIR="$GD" GIT_COMMON_DIR="$VIEW" GIT_OBJECT_DIRECTORY="$CD/objects" GIT_INDEX_FILE="$GD/index" \
    GIT_WORK_TREE="$WORK" GIT_ATTR_SOURCE="$EMPTY" GIT_OPTIONAL_LOCKS=0 -C "$WORK" "$@"
}
# cg: like wg for reading only: HEAD is a copy, and INDEX chooses the index.
cg() {
  ng GIT_DIR="$SEEN" GIT_OBJECT_DIRECTORY="$CD/objects" GIT_INDEX_FILE="$INDEX" \
    GIT_WORK_TREE="$WORK" GIT_ATTR_SOURCE="$EMPTY" GIT_OPTIONAL_LOCKS=0 -C "$WORK" "$@"
}

# scratch: SCR, a private directory removed on exit.
scratch() {
  [ -z "$SCR" ] || return 0
  SCR="$(mktemp -d)" || fail "cannot create the scratch repository (mktemp)"
  trap 'trap "" HUP INT TERM; chmod -R u+w "$SCR"; rm -rf "$SCR"' EXIT
  trap 'exit 1' HUP INT TERM
  mkdir "$SCR/template" || fail "cannot create the scratch repository"
}

# new_repo <dir> [<init option>...]: an empty private repository.
new_repo() {
  _dir="$1"; shift
  ng init -q --template="$SCR/template" --object-format="$FMT" "$@" "$_dir" 1>&2 ||
    fail "cannot create the scratch repository"
}

# git_dirs: GD (the work tree's git directory), CD (the common one) and FMT.
git_dirs() {
  GD="$(gx -C "$WORK" rev-parse --path-format=absolute --git-dir)" || fail "cannot inspect the git directory"
  CD="$(gx -C "$WORK" rev-parse --path-format=absolute --git-common-dir)" || fail "cannot inspect the git directory"
  FMT="$(gx -C "$WORK" rev-parse --show-object-format)" || fail "cannot read the object format"
}

# in_work <command>...: run it in the work tree.
in_work() ( cd "$WORK" && "$@" )

# ABSENT <"tag path">...: the skip-worktree paths that are not in the work
# tree (a sparse checkout), which are not edits.
# shellcheck disable=SC2016
ABSENT='for p; do
  case "$p" in [Ss]" "*) p="${p#??}"; [ -e "./$p" ] || [ -L "./$p" ] || printf "%s\0" "$p" ;; esac
done'

# tracked_match <commit>: the index's entries and the tracked files' content
# equal <commit>. The content is compared through a private index, so no
# assume-unchanged, skip-worktree or stale stat data hides an edit. cg is SEEN.
tracked_match() {
  _rc=0
  INDEX="$GD/index"
  cg diff-index --cached --quiet --ignore-submodules=dirty "$1" -- || _rc=$?
  [ "$_rc" -ne 1 ] || fail "the work tree is not clean: the index has staged changes"
  [ "$_rc" -eq 0 ] || fail "cannot inspect the index"
  cg ls-files -z -v > "$SCR/flags" || fail "cannot inspect the index"
  in_work xargs -0 sh -c "$ABSENT" sh < "$SCR/flags" > "$SCR/absent" || fail "cannot inspect the work tree"
  INDEX="$SCR/private-index"
  rm -f "$INDEX"
  cg read-tree "$1" && cg update-index -z --skip-worktree --stdin < "$SCR/absent" ||
    fail "cannot inspect the work tree"
  cg update-index -q --refresh >/dev/null || [ $? -eq 1 ] || fail "cannot inspect the work tree"
  _rc=0
  cg diff-files --quiet --ignore-submodules=dirty -- || _rc=$?
  [ "$_rc" -ne 1 ] || fail "the work tree is not clean: it holds edits hidden from git status"
  [ "$_rc" -eq 0 ] || fail "cannot inspect the work tree"
}

# seen_at <commit>: SEEN, a private git directory whose HEAD is <commit>, with
# the work tree's info/exclude as ignore rules and nothing else of its own.
seen_at() {
  rm -rf "$SCR/seen"
  new_repo "$SCR/seen"
  SEEN="$SCR/seen/.git"
  EMPTY="$(ng GIT_DIR="$SEEN" mktree </dev/null)" || fail "cannot create the empty tree"
  if [ -f "$CD/info/exclude" ]; then
    mkdir -p "$SEEN/info" && cp "$CD/info/exclude" "$SEEN/info/exclude" || fail "cannot read info/exclude"
  fi
  printf '%s\n' "$1" > "$SEEN/HEAD" || fail "cannot create the scratch repository"
}

# list_gitlinks <commit> <out>: every gitlink in <commit>, as
# "<commit> <base64 path>" lines.
list_gitlinks() {
  _t="$(mktemp "$SCR/tree.XXXXXX")" || fail "cannot inspect the work tree"
  cg ls-tree -r -z --full-tree --format='%(objectmode) %(objectname) %(path)' "$1" > "$_t" ||
    fail "cannot inspect the work tree"
  # shellcheck disable=SC2016 # the snippet runs in the inner sh.
  xargs -0 sh -c '
    for r; do
      case "$r" in "160000 "*) ;; *) continue ;; esac
      rest="${r#160000 }"
      obj="${rest%% *}"
      path="${rest#* }"
      enc="$(printf "%s" "$path" | base64 | tr -d "\n")" || exit 1
      printf "%s %s\n" "$obj" "$enc"
    done' sh < "$_t" > "$2" || fail "cannot inspect the work tree"
  rm -f "$_t"
}

# inspect_submodule <work tree> <recorded commit> <relative path>: check one
# initialized submodule through a clean view of its HEAD, index, objects and
# work tree, so its own config, attributes and commands cannot take part.
inspect_submodule() {
  _sub="$1"; _expected="$2"; _rel="$3"; _root="$WORK"
  if [ ! -e "$_sub" ] && [ ! -L "$_sub" ]; then return 0; fi
  if [ -L "$_sub" ] || [ ! -d "$_sub" ]; then
    fail "the work tree at $_root is not clean: submodule $_rel is not a directory"
  fi
  if [ ! -e "$_sub/.git" ] && [ ! -L "$_sub/.git" ]; then return 0; fi
  [ ! -L "$_sub/.git" ] ||
    fail "cannot safely inspect submodule $_rel: its .git is a symbolic link"
  _sgd="$(ng -C "$_sub" rev-parse --path-format=absolute --git-dir)" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  _scd="$(ng -C "$_sub" rev-parse --path-format=absolute --git-common-dir)" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  _sfmt="$(ng -C "$_sub" rev-parse --show-object-format)" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  _ws="$(physical "$WS")" || fail "cannot inspect the work tree at $_root"
  _pgd="$(physical "$_sgd")" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  _pcd="$(physical "$_scd")" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  case "$_pgd/" in "${_ws%/}"/?*) ;; *)
    fail "cannot safely inspect submodule $_rel: its git directory is outside the workspace" ;; esac
  case "$_pcd/" in "${_ws%/}"/?*) ;; *)
    fail "cannot safely inspect submodule $_rel: its git directory is outside the workspace" ;; esac
  for _p in "$_pgd/index" "$_pgd/HEAD" "$_pcd/objects" "$_pcd/objects/pack" \
    "$_pcd/refs" "$_pcd/packed-refs"; do
    [ ! -L "$_p" ] || fail "cannot safely inspect submodule $_rel: '$_p' is a symbolic link"
  done
  [ ! -e "$_pgd/MERGE_HEAD" ] && [ ! -L "$_pgd/MERGE_HEAD" ] ||
    fail "a merge is already in progress in submodule $_rel of $_root"
  _shead="$(ng GIT_DIR="$_pgd" GIT_COMMON_DIR="$_pcd" GIT_OPTIONAL_LOCKS=0 \
    rev-parse --verify -q 'HEAD^{commit}')" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  [ "$_shead" = "$_expected" ] ||
    fail "the work tree at $_root is not clean: submodule $_rel is not at its recorded commit"
  WORK="$_sub"; GD="$_pgd"; CD="$_pcd"; FMT="$_sfmt"
  seen_at "$_shead"
  INDEX="$GD/index"
  cg status --porcelain --untracked-files=all --ignore-submodules=dirty > "$SCR/sub-status" ||
    fail "cannot inspect the work tree at $_root: submodule $_rel"
  if [ -s "$SCR/sub-status" ]; then
    cat "$SCR/sub-status" >&2
    fail "the work tree at $_root is not clean: submodule $_rel"
  fi
  tracked_match "$_shead"
  check_submodules "$_sub" "$_shead"
}

# check_submodules <work tree> <commit>: inspect every initialized submodule
# work tree under the clean view, recursively, failing closed on any failure.
check_submodules() {
  INDEX="$GD/index"
  _gl="$(mktemp "$SCR/gitlinks.XXXXXX")" || fail "cannot inspect the work tree"
  list_gitlinks "$2" "$_gl"
  while IFS=' ' read -r _obj _enc; do
    _subpath="$(printf '%s' "$_enc" | base64 -d; printf x)" || fail "cannot inspect the work tree"
    _subpath="${_subpath%x}"
    ( inspect_submodule "$1/$_subpath" "$_obj" "$_subpath" ) || exit 1
  done < "$_gl"
  rm -f "$_gl"
}

# check_clean: the work tree at its HEAD has no change of any kind.
check_clean() {
  _head="$(ng -C "$WORK" rev-parse --verify -q 'HEAD^{commit}')" || fail "cannot read HEAD in $WORK"
  [ ! -e "$GD/MERGE_HEAD" ] && [ ! -L "$GD/MERGE_HEAD" ] ||
    fail "a merge is already in progress in $WORK"
  seen_at "$_head"
  INDEX="$GD/index"
  cg status --porcelain --untracked-files=all --ignore-submodules=dirty > "$SCR/status" ||
    fail "cannot inspect the work tree"
  if [ -s "$SCR/status" ]; then
    cat "$SCR/status" >&2
    fail "the work tree at $WORK is not clean; not merging or replacing it"
  fi
  tracked_match "$_head"
  # The checks above ignore dirty submodule work trees so git never recurses
  # into their config; inspect each initialized submodule under the clean view.
  check_submodules "$WORK" "$_head"
}

# inspect_work: halts on a detached or unclean work tree, writing nothing in it.
inspect_work() {
  _top="$(gx -C "$WORK" rev-parse --show-toplevel)" && [ "$(physical "$_top")" = "$(physical "$WORK")" ] ||
    fail "cannot inspect the work tree at $WORK"
  gx -C "$WORK" symbolic-ref -q HEAD >/dev/null || fail "HEAD is detached (or unreadable) in $WORK"
  scratch
  git_dirs
  check_clean
}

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

if [ -e "$WORK/.git" ] || [ -L "$WORK/.git" ]; then
  inspect_work
fi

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
    inspect_work
  else
    gx -C "$SRC" worktree add --quiet --no-track -b "$BRANCH" "$WORK" "refs/remotes/origin/$TARGET" 1>&2
  fi
  # A fresh clone: nothing in it has been in a doer's hands yet.
  TARGET_SHA="$(ng -C "$SRC" rev-parse --verify -q "refs/remotes/origin/$TARGET^{commit}")" ||
    fail "target '$TARGET' is not a commit"
  BASE_SHA="$(ng -C "$WORK" merge-base HEAD "$TARGET_SHA")" ||
    fail "no merge-base between $BRANCH and origin/$TARGET"
  HEAD_SHA="$(ng -C "$WORK" rev-parse --verify 'HEAD^{commit}')"
fi

# set_identity: the clone-local commit identity from the trusted root (decision
# 0194). Optional: every failure leaves init's result unchanged, and the
# identity is never printed. jq judges the decoded strings, before shell
# extraction could drop a trailing newline or a NUL.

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
# from: git in the repository that holds the pinned commits (the trusted repo
# on reuse, else the fresh clone).
from() { if [ "$REUSED" = true ]; then tg "$@"; else ng -C "$SRC" "$@"; fi; }

# bind_metadata: sets GD and CD, and refuses anything that would send a write
# outside the workspace.
bind_metadata() {
  git_dirs
  [ "$(gx -C "$WORK" rev-parse --show-ref-format)" = files ] || fail "unsupported ref storage; not merging"
  _pws="$(physical "$WS")" || fail "cannot resolve the workspace"
  _pcd="$(physical "$CD")" || fail "cannot resolve the git directory"
  _pgd="$(physical "$GD")" || fail "cannot resolve the git directory"
  case "$_pcd/" in "${_pws%/}"/?*) ;; *) fail "the git directory is outside the workspace; not merging" ;; esac
  case "$_pgd/" in "$_pcd"/*) ;; *) fail "the work tree's git directory is not under the common one; not merging" ;; esac
  CD="$_pcd"; GD="$_pgd"
  for _p in "$CD/objects" "$CD/objects/pack" "$CD/refs" "$CD/packed-refs" \
    "$GD/index" "$GD/index.lock" "$GD/HEAD" "$GD/HEAD.lock" "$GD/logs" "$GD/logs/HEAD"; do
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
  new_repo "$SCR/merge"
  new_repo "$SCR/view" --bare
  SG="$SCR/merge/.git"
  VIEW="$SCR/view"
  EMPTY="$(ng GIT_DIR="$SG" mktree </dev/null)" || fail "cannot create the empty tree"
  copy_pack from sg "$PRE_HEAD
$TARGET_SHA"
  sg cat-file -e "$PRE_HEAD^{commit}" && sg cat-file -e "$TARGET_SHA^{commit}" ||
    fail "the pinned commits are incomplete"
  [ "$(sg merge-base "$PRE_HEAD" "$TARGET_SHA")" = "$BASE_SHA" ] || fail "unexpected merge-base with $TARGET"
  # The view's refs are the real ones, so locks and old values are checked there.
  rm -rf "$VIEW/refs" && ln -s "$CD/refs" "$VIEW/refs" &&
    ln -s "$CD/packed-refs" "$VIEW/packed-refs" || fail "cannot bind the refs"
  if [ -f "$CD/info/exclude" ]; then
    mkdir -p "$VIEW/info" && cp "$CD/info/exclude" "$VIEW/info/exclude" || fail "cannot read info/exclude"
  fi
}

# decide_merge: sets TREE from git's own verdict in the scratch repo.
decide_merge() {
  _rc=0
  sg merge-tree --write-tree --name-only "$PRE_HEAD" "$TARGET_SHA" > "$SCR/merge.out" || _rc=$?
  if [ "$_rc" -eq 1 ]; then
    fail "merge conflict with target '$TARGET' in:
$(tail -n +2 "$SCR/merge.out")"
  fi
  [ "$_rc" -eq 0 ] || fail "merging target '$TARGET' failed; the branch is left at $PRE_HEAD"
  TREE="$(head -n 1 "$SCR/merge.out")"
  [ "$(sg cat-file -t "$TREE")" = tree ] || fail "merging target '$TARGET' failed: no result tree"
}

# merge_commit: sets MERGE. The identity is the trusted one when init set it,
# else the work tree's own configured one, read as data.
merge_commit() {
  set --
  for _k in user.name user.email author.name author.email committer.name committer.email; do
    if [ "$ID_SET" = true ]; then
      case "$_k" in *.name) _v="$ID_NAME" ;; *) _v="$ID_EMAIL" ;; esac
    else
      _v="$(ng -C "$WORK" config --get "$_k")" || _v=
      if [ -z "$_v" ]; then
        case "$_k" in
          user.*) fail "no configured work tree identity ($_k); no merge commit could be made" ;;
          *) continue ;;
        esac
      fi
    fi
    set -- "$@" -c "$_k=$_v"
  done
  # Git's diagnostic can echo the configured identity when it rejects one, so
  # discard its stderr and report a controlled failure instead.
  MERGE="$(sg -c user.useConfigOnly=true "$@" commit-tree --no-gpg-sign "$TREE" -p "$PRE_HEAD" -p "$TARGET_SHA" \
    -m "Merge remote-tracking branch 'origin/$TARGET' into $BRANCH" 2>/dev/null)" ||
    fail "merging target '$TARGET' failed; no merge commit could be made"
  [ "$(sg rev-parse --verify "$MERGE^{tree}")" = "$TREE" ] &&
    [ "$(sg rev-list --parents -n 1 "$MERGE")" = "$MERGE $PRE_HEAD $TARGET_SHA" ] ||
    fail "merging target '$TARGET' failed: the result is not the expected merge commit"
}

# on_branch: the work tree's HEAD is the work branch, a plain ref.
on_branch() {
  [ "$(wg symbolic-ref -q HEAD)" = "refs/heads/$BRANCH" ] &&
    ! wg symbolic-ref -q "refs/heads/$BRANCH" >/dev/null
}

# publish: git checks MERGE out detached, then the branch moves to it with the
# old head expected, then HEAD is reattached (record 0205). Nothing is undone:
# a failure leaves git's state, and the next run refuses it.
publish() {
  _failed="merging target '$TARGET' failed:"
  on_branch && [ "$(wg rev-parse "refs/heads/$BRANCH")" = "$PRE_HEAD" ] ||
    fail "$_failed $BRANCH moved during init"
  check_clean
  wg checkout -q --no-overwrite-ignore --detach "$MERGE" 1>&2 || fail "$_failed the work tree cannot be updated"
  [ "$(wg rev-parse --verify HEAD)" = "$MERGE" ] && ! wg symbolic-ref -q HEAD >/dev/null ||
    fail "$_failed HEAD is not detached at the merge"
  seen_at "$MERGE"
  tracked_match "$MERGE"
  if [ "$REUSED" = true ]; then
    wg update-ref --no-deref "refs/remotes/origin/$TARGET" "$TARGET_SHA" ||
      fail "$_failed cannot update origin/$TARGET; HEAD is left detached at $MERGE"
  fi
  wg update-ref --no-deref "refs/heads/$BRANCH" "$MERGE" "$PRE_HEAD" ||
    fail "$_failed cannot update $BRANCH; HEAD is left detached at $MERGE"
}

merge_target() {
  bind_metadata
  [ ! -e "$GD/MERGE_HEAD" ] || fail "a merge is already in progress in $WORK; not merging $TARGET"
  scratch
  scratch_repo
  decide_merge
  set_identity
  merge_commit
  copy_pack sg vg "$MERGE
^$PRE_HEAD"
  vg cat-file -e "$MERGE^{commit}" || fail "the imported target is incomplete"
  publish
  _left="HEAD is left detached at $MERGE"
  [ "$(wg rev-parse --verify HEAD)" = "$MERGE" ] &&
    [ "$(wg rev-parse --verify "refs/heads/$BRANCH")" = "$MERGE" ] ||
    fail "merging target '$TARGET' failed: the branch is not at the merge; $_left"
  if [ "$REUSED" = true ]; then
    arb_sync || fail "merging target '$TARGET' failed: $ARB_ERR; $_left"
    HEAD_SHA="$ARB_HEAD"
    BASE_SHA="$(tg merge-base "$HEAD_SHA" "$TARGET_SHA")" || fail "no merge-base after merging; $_left"
  else
    HEAD_SHA="$MERGE"
    BASE_SHA="$(vg merge-base "$HEAD_SHA" "$TARGET_SHA")" || fail "no merge-base after merging; $_left"
  fi
  [ "$HEAD_SHA" = "$MERGE" ] && [ "$BASE_SHA" = "$TARGET_SHA" ] ||
    fail "merging target '$TARGET' failed: the result is not the expected merge commit; $_left"
  wg symbolic-ref HEAD "refs/heads/$BRANCH" || fail "merging target '$TARGET' failed: cannot reattach HEAD; $_left"
  on_branch && [ "$(wg rev-parse --verify HEAD)" = "$MERGE" ] ||
    fail "merging target '$TARGET' failed: HEAD was not reattached to $BRANCH"
  MERGED=true
}

ID_SET=false
PRE_HEAD="$HEAD_SHA"
if [ "$RESUMED" = true ] && [ "$BASE_SHA" != "$TARGET_SHA" ]; then
  merge_target
else
  set_identity
fi

jq -n --arg work "$WORK" --arg src "$SRC" --arg br "$BRANCH" --arg t "$TARGET" --arg slug "$SLUG" \
  --arg base "$BASE_SHA" --arg head "$HEAD_SHA" --argjson resumed "$RESUMED" --argjson reused "$REUSED" --argjson merged "$MERGED" \
  --arg pre "$PRE_HEAD" \
  --arg ws "$WS" --arg url "$REPO_URL" --arg run "$RUN_ID" \
  '{work_dir:$work, src_dir:$src, branch:$br, target:$t, slug:$slug, base_sha:$base, head_sha:$head,
    resumed:$resumed, reused_worktree:$reused, merged_target:$merged, pre_merge_head:$pre, workspace:$ws, repo_url:$url, run_id:$run}'
