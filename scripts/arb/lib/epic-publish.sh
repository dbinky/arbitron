#!/bin/sh
# epic-publish.sh: ARB-epic's Stage 4, the plans PR
# (docs/designs/2026-12-03-arb-epic.md).
#
#   epic-publish.sh --plans --init-key <key> --epic <slug>
#
# Publishes the epic's approved plans commit from the epic's trusted repo,
# <trusted root>/epics/<epic>/repo, to arb/<epic>-plans-g<n> on the
# trigger's repo_url, and opens the PR into the epic branch. The work tree is
# never read, so recovery needs no old checkout.
#
# WHAT IS PUBLISHED. state.json's committed generation n and its approval,
# plans/g<n>.json (epic-dispatch.sh --approve wrote both). The approval's
# epic and epic branch must be this epic and the init output's target. In the
# epic's trusted repo the pin refs/arb/plans/g<n> must hold the approval's
# commit, and every plan in the approval (a file directly under
# docs/slices/<epic>/) must have, at that commit, exactly its recorded SHA-256.
#
# RECONCILE FIRST. Then, before any other check, the same-repository PRs
# from arb/<epic>-plans-g<n> (fork PRs never count; every page is read):
#   - one merged at the commit into the epic branch: adopted (pr_state
#     merged); the dispatcher checks the merge itself;
#   - one open at the commit into the epic branch: adopted (pr_state open);
#   - any other (closed, another head or base): plans_pr_changed.
# Only with no PR does it publish, after these checks:
#   - the epic branch, fetched now from repo_url, is exactly the approval's
#     base (else plans_base_moved: under "up to date" the PR could not merge
#     without a new head), an ancestor of the commit;
#   - every commit from that base to the commit has one parent, and every
#     path it changes, trees included (-t, so an empty subtree counts), is
#     docs, docs/slices, docs/slices/<epic> or a file directly under it (a
#     change made and reverted counts). Paths are never printed;
#   - the trusted redaction check (<trusted root>/bin/redaction-check.sh,
#     installed from main) passes the branch name, the PR text and every
#     outgoing commit. A finding is the stop `redaction`; a missing scanner
#     or a scanner error is a failure.
# The branch is created only if absent (a lease on its absence, so a branch
# another writer created meanwhile is never moved); a rejected create is
# reconciled against the remote: at the commit it is adopted, elsewhere it
# is branch_conflict, as is a branch found at another commit. Just before
# the PR call the remote branch must still hold the commit, and the PR gh
# created must be same-repository, at the commit, into the epic branch
# (else plans_pr_changed).
#
# All remote operations use the init output's repo_url and target, never a
# value from a checkout. gh runs outside any work tree with --repo from
# repo_url. Git runs in the epic's repo with hooks and fsmonitor off, gc off,
# and the operator's global config (for credentials) but never the system's.
#
# LOCK: the epic's state lock (state.lock), held for the whole step: every
# writer of the epic's repo holds it. ARB_STATE_LOCK_WAIT seconds (default
# 30); still held is epic_busy (exit 1).
# MAINTENANCE: while ~/.arbitron/maintenance exists it defers (exit 3, routed
# to a timer and back). It is checked before the lock, after the wait,
# before the fetch, before the push and before the PR call.
#
# stdout: {published: true, action: created|adopted, generation, commit,
#          branch, pr_number, pr_url, pr_state: open|merged}
#      or {published: true, action: merge_sent, generation, commit, branch,
#          pr_number} (a plans merge sent and unresolved: the cycle settles it)
#      or {published: false, stop: <code>, detail} (exit 0; the workflow
#          routes it), code one of no_approval, replan_pending, epic_branch_mismatch,
#          pin_mismatch, plan_hash_mismatch, plans_base_moved, plans_scope,
#          redaction, branch_conflict, plans_pr_changed.
# Exit 0 published or stopped; 2 bad input (nothing printed); 3 deferred;
# 1 failed (git, gh or the trusted root; a reason on stderr).
# shellcheck disable=SC2153 # INIT_* and TR are set by trust.sh
set -eu

die() { echo "epic-publish: $*" >&2; exit 2; }
fail() { echo "epic-publish: $*" >&2; exit 1; }
stop() {
  jq -nc --arg s "$1" --arg d "$2" '{published: false, stop: $s, detail: $d}'
  echo "epic-publish: $1: $2" >&2
  exit 0
}

HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

MODE="" INIT_KEY="" EPIC="" HAVE_IK="" HAVE_E=""
once() { [ -z "$1" ] || die "$2 given twice"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --plans) once "$MODE" "$1"; MODE=plans ;;
    --init-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_IK" "$1"; INIT_KEY="$2"; HAVE_IK=1; shift ;;
    --epic) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_E" "$1"; EPIC="$2"; HAVE_E=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ "$MODE" = plans ] || die "a mode is required: --plans"
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$HAVE_E" ] || die "--epic not given"
case "$EPIC" in ''|*[!a-z0-9-]*) die "--epic must be [a-z0-9-]{1,30}" ;; esac
[ "${#EPIC}" -le 30 ] || die "--epic must be [a-z0-9-]{1,30}"
case "$INIT_KEY" in *[!A-Za-z0-9_.-]*) die "--init-key must be [A-Za-z0-9_.-]" ;; esac

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

MAINT="${HOME:-}/.arbitron/maintenance"
maint() { [ ! -e "$MAINT" ] || { echo "epic-publish: maintenance: deferred" >&2; exit 3; }; }
arb_trusted_root || fail "$ARB_ERR"
maint
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
command -v gh >/dev/null 2>&1 || fail "gh not found"
REPO="$(arb_gh_repo "$INIT_REPO")"

TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

ER="$TR/epics/$EPIC"
EREPO="$ER/repo"
# Absent means no state yet; anything else that is not a directory (a file,
# a dangling symlink) is a broken trusted root, never "no approval".
if [ ! -e "$ER" ] && [ ! -L "$ER" ]; then stop no_approval "the epic has no state"; fi
[ -d "$ER" ] && [ ! -L "$ER" ] || fail "the epic's state path is not a directory"
maint
# command: a failed redirection on exec must not end the shell before fail.
command exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
if ! flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7; then
  maint
  fail "epic_busy: the state lock is held"
fi
maint

# en: git in the epic's repo, network allowed (the operator's credentials).
en() {
  GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 GIT_ATTR_NOSYSTEM=1 \
    git -C "$EREPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false -c gc.auto=0 \
      -c core.fsync=all -c core.fsyncMethod=fsync "$@"
}

# --- what is approved ------------------------------------------------------------
if [ ! -e "$ER/state.json" ] && [ ! -L "$ER/state.json" ]; then stop no_approval "the epic has no state.json"; fi
[ -f "$ER/state.json" ] && [ ! -L "$ER/state.json" ] || fail "state.json is not a regular file"
cp "$ER/state.json" "$TMP/state.json" 2>/dev/null || fail "cannot read state.json"
# S9: the one state validator, as route and the cycle.
arb_epic_state_ok "$TMP/state.json" || fail "$ARB_ERR"
jq -se 'length == 1 and (.[0] | type == "object" and (.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
       and (.approval == null or .approval == "plans/g\(.generation).json"))' "$TMP/state.json" >/dev/null 2>&1 ||
  fail "state.json is malformed"
GEN="$(jq -r '.generation | tostring' "$TMP/state.json")" || fail "cannot read state.json"
[ "$(jq -r '.approval // ""' "$TMP/state.json")" != "" ] || stop no_approval "generation $GEN has no approval yet"
# The committed source is checked as route checks it (S9), before the copy:
# a link (to a valid approval or not) is refused, never followed.
[ -d "$ER/plans" ] && [ ! -L "$ER/plans" ] && [ -f "$ER/plans/g$GEN.json" ] && [ ! -L "$ER/plans/g$GEN.json" ] ||
  fail "plans/g$GEN.json is missing or not a regular file"
cp "$ER/plans/g$GEN.json" "$TMP/g.json" 2>/dev/null || fail "cannot read plans/g$GEN.json"
# S9: the same approval check as route and the cycle (the branch is checked
# below, as a stop).
arb_epic_approval_ok "$TMP/g.json" "$GEN" "$EPIC" "$INIT_REPO" || fail "plans/g$GEN.json: $ARB_ERR"
COMMIT="$(jq -r --argjson g "$GEN" --arg e "$EPIC" --arg r "$INIT_REPO" '
  if .generation == $g and .epic == $e and .repo == $r and (.commit | type) == "string" and (.commit | test("\\A[0-9a-f]{40}\\z"))
     and (.base_sha | type) == "string" and (.base_sha | test("\\A[0-9a-f]{40}\\z"))
     and (.slices | type) == "array" and (.slices | length) > 0 then .commit else "" end' "$TMP/g.json" 2>/dev/null)" || COMMIT=""
[ -n "$COMMIT" ] || fail "plans/g$GEN.json is malformed"
EBRANCH="$(jq -r '.epic_branch // "" | tostring' "$TMP/g.json")" || fail "cannot read plans/g$GEN.json"
ABASE="$(jq -r '.base_sha' "$TMP/g.json")" || fail "cannot read plans/g$GEN.json"
[ "$EBRANCH" = "$INIT_TARGET" ] ||
  stop epic_branch_mismatch "the approval is for another epic branch than the trigger's target"
# S9: the same committed-state check as route and the cycle.
arb_epic_committed_ok "$TMP/state.json" "$TMP/g.json" "$INIT_REPO" "$INIT_TARGET" || fail "$ARB_ERR"
# A replan for this generation waits: nothing new is published for it. The
# requests are read once (S8: one batch per invocation, under the
# publication lock), and that answer holds for both the push and the PR
# call; a replan written later is for the next run. An existing plans PR is
# still adopted, so the cycle can reconcile what this generation sent before
# it stops replan_pending.
# A plans merge already sent and not resolved: nothing is published or
# adopted; the cycle reconciles it by its PR number, whatever the PR is now.
if jq -e '(.plans // {}) | (.merging // {}) | .sent == true' "$TMP/state.json" >/dev/null 2>&1; then
  jq -nc --argjson g "$GEN" --arg c "$COMMIT" --arg br "arb/$EPIC-plans-g$GEN" \
    --argjson n "$(jq '.plans.merging.pr | if type == "number" then . else null end' "$TMP/state.json")" \
    '{published: true, action: "merge_sent", generation: $g, commit: $c, branch: $br, pr_number: $n}'
  exit 0
fi
# Abandoned by a resolve_merge: this generation is never published again;
# only a replan moves on (the cycle stops plans_merge_abandoned too).
if jq -e '(.plans // {}) | .status == "merge_abandoned"' "$TMP/state.json" >/dev/null 2>&1; then
  stop plans_merge_abandoned "generation $GEN's plans merge was abandoned; a replan moves on"
fi
REPLAN_P=false
if arb_replan_pending "$ER" "$GEN" "$TMP/state.json"; then REPLAN_P=true; fi
replan_stop() {
  [ "$REPLAN_P" = false ] || stop replan_pending "a replan request for generation $GEN is pending; a new run applies it"
}
BRANCH="arb/$EPIC-plans-g$GEN"

# --- checks in the epic's trusted repo ------------------------------------------
[ -d "$EREPO" ] || fail "the epic's trusted repo is missing"
# Every git network operation and gh must reach repo_url itself: a URL
# rewrite in the operator's config (insteadOf for fetch, ls-remote and push;
# pushInsteadOf for push) would send git elsewhere while gh's --repo stays.
# So, before any network operation: git must resolve repo_url to itself, and
# no pushInsteadOf may be configured.
_url="$(en ls-remote --get-url "$INIT_REPO")" || fail "cannot resolve repo_url"
[ "$_url" = "$INIT_REPO" ] || fail "a url.*.insteadOf rewrite applies to repo_url; git would reach another repository"
_pio="$(en config --get-regexp '^url\..*\.pushinsteadof$')" || [ $? -eq 1 ] || fail "cannot read the git config"
[ -z "$_pio" ] || fail "a url.*.pushInsteadOf rewrite is configured; the push target could differ from repo_url"
# Git also reads repo_url as a remote NAME when one is configured under it
# (remote.<repo_url>.url/pushurl), which would bypass both checks above.
_rk="$(en config --name-only --get-regexp '^remote\.')" || [ $? -eq 1 ] || fail "cannot read the git config"
printf '%s\n' "$_rk" | awk -v p="remote.$INIT_REPO." 'index($0, p) == 1 {f=1} END {exit !f}' &&
  fail "a git remote is configured under the name repo_url; git would not use repo_url literally"
# Leftover git lockfiles: every writer of the epic's repo holds the state
# lock, so one found now is a hard stop's (epic-dispatch.sh relies on the same).
maint
find "$EREPO" -maxdepth 1 -name '*.lock' -type f -exec rm -f {} + 2>/dev/null || true
maint
[ ! -d "$EREPO/refs" ] || find "$EREPO/refs" -name '*.lock' -type f -exec rm -f {} + 2>/dev/null || true
# for-each-ref: an absent pin prints nothing; a broken one warns on stderr.
en for-each-ref --format='%(refname) %(objectname)' "refs/arb/plans/g$GEN" > "$TMP/pin" 2> "$TMP/pin.err" ||
  fail "cannot read the pin"
[ ! -s "$TMP/pin.err" ] || fail "the pin refs/arb/plans/g$GEN is unreadable"
_pin="$(awk -v r="refs/arb/plans/g$GEN" '$1 == r {print $2}' "$TMP/pin")" || fail "cannot read the pin"
[ "$_pin" = "$COMMIT" ] || stop pin_mismatch "refs/arb/plans/g$GEN does not hold the approved commit"
en cat-file -e "$COMMIT^{commit}" 2>/dev/null || fail "the approved commit is missing from the epic's trusted repo"

jq -c '.slices[] | {file, plan_sha256}' "$TMP/g.json" > "$TMP/plans.jsonl" || fail "cannot read the approval's slices"
while IFS= read -r _row; do
  _file="$(printf '%s' "$_row" | jq -r '.file | tostring')" || fail "cannot read the approval's slices"
  _want="$(printf '%s' "$_row" | jq -r '.plan_sha256 | tostring')" || fail "cannot read the approval's slices"
  case "$_file" in "docs/slices/$EPIC/"*/*|*[!A-Za-z0-9._/-]*) stop plan_hash_mismatch "an approved plan is not a file of this epic's plans" ;; esac
  case "$_file" in "docs/slices/$EPIC/"?*.md) ;; *) stop plan_hash_mismatch "an approved plan is not a file of this epic's plans" ;; esac
  # ls-tree: an absent entry prints nothing; a read error fails.
  en ls-tree -z "$COMMIT" -- "$_file" > "$TMP/entry" || fail "cannot read the approved commit's tree"
  _ent="$(tr '\000' '\n' < "$TMP/entry")" || fail "cannot read the approved commit's tree"
  [ -n "$_ent" ] || stop plan_hash_mismatch "$_file is missing at the approved commit"
  case "$_ent" in "100644 blob "*) ;; *) stop plan_hash_mismatch "$_file is not a regular file at the approved commit" ;; esac
  _oid="$(printf '%s' "$_ent" | cut -d' ' -f3 | cut -f1)"
  en cat-file blob "$_oid" > "$TMP/plan" || fail "cannot read $_file at the approved commit"
  _h="$(sha256sum < "$TMP/plan")" || fail "cannot hash $_file"
  [ "${_h%% *}" = "$_want" ] || stop plan_hash_mismatch "$_file does not match its approved SHA-256"
done < "$TMP/plans.jsonl"

# --- reconcile: the PRs from the plans branch ------------------------------------
(cd "$TMP" && gh pr list --repo "$REPO" --head "$BRANCH" --state all \
  --json number,url,state,headRefOid,headRefName,baseRefName,isCrossRepository --limit 1000) > "$TMP/prs.json" ||
  fail "gh pr list failed"
jq -e 'type == "array" and length < 1000' "$TMP/prs.json" >/dev/null 2>&1 || fail "gh pr list returned no list, or too many PRs"
_pick="$(jq -c --arg c "$COMMIT" --arg b "$EBRANCH" --arg h "$BRANCH" '
  map(select(.isCrossRepository == false and .headRefName == $h))
  | (map(select(.headRefOid == $c and .baseRefName == $b and (.state == "MERGED" or .state == "OPEN")))) as $good
  | if length == 0 then {kind: "none"}
    elif ($good | length) == length then {kind: "adopt", pr: ($good | sort_by(.state != "MERGED") | .[0])}
    else {kind: "changed", pr: (map(select(. as $p | $good | index($p) | not)) | .[0])} end' "$TMP/prs.json")" ||
  fail "cannot read gh's PR list"
case "$(printf '%s' "$_pick" | jq -r .kind)" in
  changed)
    stop plans_pr_changed "$(printf '%s' "$_pick" | jq -r '"PR #\(.pr.number) is \(.pr.state | ascii_downcase), not at the approved commit into the epic branch"')" ;;
  adopt) ;;
esac

# adopted <pick>: prints the adoption of the matching PR and exits.
adopted() {
  printf '%s' "$1" | jq -c --argjson g "$GEN" --arg c "$COMMIT" --arg br "$BRANCH" \
    '{published: true, action: "adopted", generation: $g, commit: $c, branch: $br,
      pr_number: .pr.number, pr_url: .pr.url, pr_state: (.pr.state | ascii_downcase)}'
  exit 0
}
# A merged PR at the approved commit is the dispatcher's to check (merge
# commit, intent); nothing here depends on the epic branch still existing.
if [ "$(printf '%s' "$_pick" | jq -r '.kind + "/" + (.pr.state // "")')" = adopt/MERGED ]; then
  adopted "$_pick"
fi

# --- the epic branch, now ----------------------------------------------------------
maint
en fetch --quiet --no-tags --no-auto-maintenance --no-write-fetch-head "$INIT_REPO" "+refs/heads/$EBRANCH:refs/arb/epic-tip" >/dev/null 2>&1 ||
  fail "cannot fetch the epic branch from repo_url"
TIP="$(en rev-parse --verify -q 'refs/arb/epic-tip^{commit}')" || fail "cannot read the epic branch tip"

# --- an open PR or a new publication: base, range, objects, redaction -----------
# The same checks for both: an open PR is adopted only once its commit passes
# everything a new publication would.
[ "$TIP" = "$ABASE" ] || stop plans_base_moved "the epic branch moved since the plans were cut; a replan is needed"
_rc=0; en merge-base --is-ancestor "$ABASE" "$COMMIT" 2>/dev/null || _rc=$?
case "$_rc" in 0) ;; 1) stop plans_base_moved "the plans commit does not descend from the epic branch" ;; *) fail "git merge-base failed" ;; esac
_rc=0; _why="$(arb_plans_history en "$ABASE" "$COMMIT" "$EPIC" "$TMP")" || _rc=$?
case "$_rc" in 0) ;; 1) stop plans_scope "$_why" ;; *) fail "cannot check the outgoing commits: $_why" ;; esac
# Every outgoing object, fsck-checked strictly: diff-tree canonicalises tree
# modes, so a non-canonical mode (outside the plans dir too) would otherwise
# never show. Any fsck warning counts.
en rev-list --objects "$ABASE..$COMMIT" > "$TMP/objects" || fail "cannot list the outgoing objects"
cut -d' ' -f1 "$TMP/objects" | en pack-objects --stdout -q > "$TMP/out.pack" || fail "cannot pack the outgoing objects"
GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git init -q --bare "$TMP/fsck.git" >/dev/null 2>&1 || fail "cannot create a scratch repo"
_frc=0
GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git -C "$TMP/fsck.git" \
  index-pack --fsck-objects=badFilemode=error,zeroPaddedFilemode=error,fullPathname=error,emptyName=error,duplicateEntries=error,treeNotSorted=error \
  --stdin < "$TMP/out.pack" > /dev/null 2> "$TMP/fsck.err" || _frc=$?
# An fsck finding names an object and a message id; anything else (no
# space, a crash) is an operational failure, never a finding.
if grep -q -E '^(error|warning): object [0-9a-f]{40,64}: [A-Za-z]+:' "$TMP/fsck.err"; then
  stop plans_scope "an outgoing object is malformed or not canonical (strict fsck)"
fi
[ "$_frc" -eq 0 ] && ! grep -q . "$TMP/fsck.err" || fail "the strict object check could not run"

TITLE="$EPIC: plans g$GEN"
# shellcheck disable=SC2016 # backticks are Markdown code spans
{
  printf 'The plans of epic `%s`, generation %s, as the plan check and the critic approved them.\n\n' "$EPIC" "$GEN"
  printf 'Only `docs/slices/%s/` changes. Merged by the epic dispatcher under the merge rule.\n\n' "$EPIC"
  printf 'Opened by an ARB pipeline run.\n'
} > "$TMP/body.md"
[ -f "$TR/bin/redaction-check.sh" ] && [ ! -L "$TR/bin/redaction-check.sh" ] ||
  fail "no redaction check at the trusted root (install it with install-lib.sh)"
cp "$TR/bin/redaction-check.sh" "$TMP/redaction-check.sh" || fail "cannot read the redaction check"
{ printf '%s\n' "$TITLE"; cat "$TMP/body.md"; } > "$TMP/pr-text"
# scan <what> <command...>: exit 1 is a finding (stop), anything else a failure.
scan() {
  _what="$1"; shift
  _src=0; "$@" 1>&2 || _src=$?
  case "$_src" in 0) ;; 1) stop redaction "the redaction check flagged the $_what" ;; *) fail "the redaction check could not scan the $_what" ;; esac
}
printf 'refs/heads/%s\n' "$BRANCH" > "$TMP/ref"
# shellcheck disable=SC2016 # positional parameters of the inner sh
scan "branch name" sh -c 'bash "$1" --require-denylist --stdin ref < "$2"' _ "$TMP/redaction-check.sh" "$TMP/ref"
# shellcheck disable=SC2016 # positional parameters of the inner sh
scan "PR text" sh -c 'bash "$1" --require-denylist --stdin pr-text < "$2"' _ "$TMP/redaction-check.sh" "$TMP/pr-text"
# shellcheck disable=SC2016 # positional parameters of the inner sh
scan "outgoing commits" sh -c 'cd "$1" && GIT_DIR=. GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null bash "$2" --require-denylist --diff refs/arb/epic-tip --head "$3" -- .' \
  _ "$EREPO" "$TMP/redaction-check.sh" "$COMMIT"

if [ "$(printf '%s' "$_pick" | jq -r .kind)" = adopt ]; then
  adopted "$_pick"
fi

# --- push (create-only), then the PR ----------------------------------------------
# remote_sha: the remote plans branch's commit, empty when absent.
remote_sha() {
  _remote="$(en ls-remote "$INIT_REPO" "refs/heads/$BRANCH" 2>/dev/null)" || fail "cannot read the plans branch from repo_url"
  printf '%s' "$_remote" | awk -v r="refs/heads/$BRANCH" '$2 == r {print $1}'
}
_rsha="$(remote_sha)"
if [ -z "$_rsha" ]; then
  replan_stop
  maint
  if ! en -c push.followTags=false push --quiet --no-verify --no-follow-tags --force-with-lease="refs/heads/$BRANCH:" "$INIT_REPO" "$COMMIT:refs/heads/$BRANCH" 1>&2; then
    _rsha="$(remote_sha)"
    [ -n "$_rsha" ] || fail "the push of the plans branch was rejected"
  fi
fi
[ -z "$_rsha" ] || [ "$_rsha" = "$COMMIT" ] || stop branch_conflict "the plans branch already holds another commit"

_rsha="$(remote_sha)"
[ "$_rsha" = "$COMMIT" ] || stop branch_conflict "the plans branch moved before the PR was opened"
replan_stop
maint
OUT="$( (cd "$TMP" && gh pr create --repo "$REPO" --base "$EBRANCH" --head "$BRANCH" --title "$TITLE" --body-file "$TMP/body.md") )" ||
  fail "gh pr create failed"
URL="$(printf '%s\n' "$OUT" | grep -E '^https?://' | tail -n 1)"
NUM="$(printf '%s' "$URL" | sed -n 's|.*/pull/\([0-9][0-9]*\).*|\1|p')"
[ -n "$NUM" ] || fail "gh pr create printed no PR URL"
(cd "$TMP" && gh pr view "$NUM" --repo "$REPO" --json number,state,headRefOid,headRefName,baseRefName,isCrossRepository) \
  > "$TMP/view.json" || fail "gh pr view failed"
jq -e --arg c "$COMMIT" --arg b "$EBRANCH" --arg h "$BRANCH" \
  '.isCrossRepository == false and .headRefName == $h and .headRefOid == $c and .baseRefName == $b and .state == "OPEN"' \
  "$TMP/view.json" >/dev/null 2>&1 || stop plans_pr_changed "the PR gh opened is not at the approved commit into the epic branch"
jq -nc --argjson g "$GEN" --arg c "$COMMIT" --arg br "$BRANCH" --argjson n "$NUM" --arg u "$URL" \
  '{published: true, action: "created", generation: $g, commit: $c, branch: $br,
    pr_number: $n, pr_url: $u, pr_state: "open"}'
