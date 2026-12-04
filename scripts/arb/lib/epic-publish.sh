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
# epic and epic branch must be this epic and the init output's target. Then,
# in the epic's trusted repo:
#   - the pin refs/arb/plans/g<n> holds the approval's commit;
#   - every plan in the approval has, at that commit, exactly its recorded
#     SHA-256;
#   - the epic branch, fetched now from repo_url, is still at the approval's
#     base and is an ancestor of the commit (else plans_base_moved: the PR
#     could not merge under "up to date" without a new head);
#   - every commit from the epic branch to the commit has one parent and
#     touches only docs/slices/<epic>/ (a change made and reverted counts).
# The trusted redaction check (<trusted root>/bin/redaction-check.sh,
# installed from main; missing refuses) scans the branch name, the PR text
# and every outgoing commit.
#
# RECONCILE FIRST. The PRs from arb/<epic>-plans-g<n> are read before any
# write:
#   - one merged at the commit into the epic branch: adopted (pr_state merged);
#   - one open at the commit into the epic branch: adopted (pr_state open);
#   - any other (closed, another head or base): plans_pr_changed;
#   - none: the branch is pushed (never forced) unless it already holds the
#     commit; at another commit it is branch_conflict. Then the PR is created.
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
#      or {published: false, stop: <code>, detail} (exit 0; the workflow
#          routes it), code one of no_approval, epic_branch_mismatch,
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
trap 'rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

ER="$TR/epics/$EPIC"
EREPO="$ER/repo"
[ -d "$ER" ] || stop no_approval "the epic has no state"
maint
exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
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
[ -f "$ER/state.json" ] || stop no_approval "the epic has no state.json"
cp "$ER/state.json" "$TMP/state.json" 2>/dev/null || fail "cannot read state.json"
GEN="$(jq -r 'if (.generation | type) == "number" and .generation >= 1 and .generation == (.generation | floor)
              and .approval == "plans/g\(.generation).json" then .generation | tostring else "" end' \
  "$TMP/state.json" 2>/dev/null)" || GEN=""
[ -n "$GEN" ] || stop no_approval "state.json has no committed approval"
cp "$ER/plans/g$GEN.json" "$TMP/g.json" 2>/dev/null || fail "cannot read plans/g$GEN.json"
COMMIT="$(jq -r --argjson g "$GEN" --arg e "$EPIC" '
  if .generation == $g and .epic == $e and (.commit | type) == "string" and (.commit | test("\\A[0-9a-f]{40}\\z"))
     and (.slices | type) == "array" and (.slices | length) > 0 then .commit else "" end' "$TMP/g.json" 2>/dev/null)" || COMMIT=""
[ -n "$COMMIT" ] || fail "plans/g$GEN.json is malformed"
EBRANCH="$(jq -r '.epic_branch // "" | tostring' "$TMP/g.json")"
ABASE="$(jq -r '.base_sha // "" | tostring' "$TMP/g.json")"
[ "$EBRANCH" = "$INIT_TARGET" ] ||
  stop epic_branch_mismatch "the approval is for $EBRANCH, the trigger's target is $INIT_TARGET"
BRANCH="arb/$EPIC-plans-g$GEN"

# --- checks in the epic's trusted repo ------------------------------------------
[ -d "$EREPO" ] || fail "the epic's trusted repo is missing"
_pin="$(en rev-parse --verify -q "refs/arb/plans/g$GEN" 2>/dev/null)" || _pin=""
[ "$_pin" = "$COMMIT" ] || stop pin_mismatch "refs/arb/plans/g$GEN does not hold $COMMIT"
en cat-file -e "$COMMIT^{commit}" 2>/dev/null || fail "the approved commit is missing from the epic's trusted repo"

jq -c '.slices[] | {file, plan_sha256}' "$TMP/g.json" > "$TMP/plans.jsonl" || fail "cannot read the approval's slices"
while IFS= read -r _row; do
  _file="$(printf '%s' "$_row" | jq -r '.file | tostring')"
  _want="$(printf '%s' "$_row" | jq -r '.plan_sha256 | tostring')"
  case "$_file" in "docs/slices/$EPIC/"?*.md) ;; *) stop plan_hash_mismatch "$_file is not a plan of this epic" ;; esac
  en cat-file blob "$COMMIT:$_file" > "$TMP/plan" 2>/dev/null || stop plan_hash_mismatch "$_file is missing at $COMMIT"
  [ "$(sha256sum < "$TMP/plan" | cut -d' ' -f1)" = "$_want" ] ||
    stop plan_hash_mismatch "$_file at $COMMIT does not match its approved SHA-256"
done < "$TMP/plans.jsonl"

maint
en fetch --quiet --no-tags --no-write-fetch-head "$INIT_REPO" "+refs/heads/$EBRANCH:refs/arb/epic-tip" >/dev/null 2>&1 ||
  fail "cannot fetch $EBRANCH from repo_url"
TIP="$(en rev-parse --verify -q 'refs/arb/epic-tip^{commit}')" || fail "cannot read the epic branch tip"
[ "$TIP" = "$ABASE" ] && en merge-base --is-ancestor "$TIP" "$COMMIT" 2>/dev/null ||
  stop plans_base_moved "$EBRANCH is at $TIP, the plans were cut from $ABASE; a replan is needed"
[ -z "$(en rev-list --min-parents=2 "$TIP..$COMMIT")" ] || stop plans_scope "a merge commit lies between $EBRANCH and the plans"
en rev-list "$TIP..$COMMIT" > "$TMP/commits" || fail "cannot list the outgoing commits"
while IFS= read -r _c; do
  en diff-tree -r -z --no-commit-id --name-only --no-renames "$_c" > "$TMP/paths.z" || fail "cannot list $_c's paths"
  _bad="$(tr '\000' '\n' < "$TMP/paths.z" | grep -v "^docs/slices/$EPIC/" | head -n 1 || true)"
  [ -z "$_bad" ] || stop plans_scope "commit $_c touches $_bad, outside docs/slices/$EPIC/"
  [ "$(tr -d '\000' < "$TMP/paths.z" | LC_ALL=C tr -cd '[:cntrl:]' | wc -c)" -eq 0 ] ||
    stop plans_scope "commit $_c touches a path holding a control character"
done < "$TMP/commits"
[ -s "$TMP/commits" ] || stop plans_scope "the plans commit adds nothing to $EBRANCH"

# --- the redaction check -----------------------------------------------------------
TITLE="$EPIC: plans g$GEN"
# shellcheck disable=SC2016 # backticks are Markdown code spans
{
  printf 'The plans of epic `%s`, generation %s, as the plan check and the critic approved them.\n\n' "$EPIC" "$GEN"
  printf 'Only `docs/slices/%s/` changes. Merged by the epic dispatcher under the merge rule.\n\n' "$EPIC"
  printf 'Opened by an ARB pipeline run.\n'
} > "$TMP/body.md"
[ -f "$TR/bin/redaction-check.sh" ] && [ ! -L "$TR/bin/redaction-check.sh" ] ||
  stop redaction "no redaction check at the trusted root (install it with install-lib.sh)"
cp "$TR/bin/redaction-check.sh" "$TMP/redaction-check.sh" || fail "cannot read the redaction check"
{ printf '%s\n' "$TITLE"; cat "$TMP/body.md"; } > "$TMP/pr-text"
printf 'refs/heads/%s\n' "$BRANCH" | bash "$TMP/redaction-check.sh" --require-denylist --stdin ref 1>&2 ||
  stop redaction "the redaction check flagged (or could not scan) the branch name"
bash "$TMP/redaction-check.sh" --require-denylist --stdin pr-text < "$TMP/pr-text" 1>&2 ||
  stop redaction "the redaction check flagged (or could not scan) the PR text"
(cd "$EREPO" && GIT_DIR=. GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
  bash "$TMP/redaction-check.sh" --require-denylist --diff refs/arb/epic-tip --head "$COMMIT" -- .) 1>&2 ||
  stop redaction "the redaction check flagged (or could not scan) the outgoing commits"

# --- reconcile, then publish -------------------------------------------------------
(cd "$TMP" && gh pr list --repo "$REPO" --head "$BRANCH" --state all \
  --json number,url,state,headRefOid,baseRefName --limit 20) > "$TMP/prs.json" || fail "gh pr list failed"
jq -e 'type == "array"' "$TMP/prs.json" >/dev/null 2>&1 || fail "gh pr list returned no list"
_pick="$(jq -c --arg c "$COMMIT" --arg b "$EBRANCH" '
  (map(select(.headRefOid == $c and .baseRefName == $b and (.state == "MERGED" or .state == "OPEN")))) as $good
  | if length == 0 then {kind: "none"}
    elif ($good | length) == length then {kind: "adopt", pr: ($good | sort_by(.state != "MERGED") | .[0])}
    else {kind: "changed", pr: (map(select(. as $p | $good | index($p) | not)) | .[0])} end' "$TMP/prs.json")" ||
  fail "cannot read gh's PR list"
case "$(printf '%s' "$_pick" | jq -r .kind)" in
  changed)
    stop plans_pr_changed "$(printf '%s' "$_pick" | jq -r '"PR #\(.pr.number) is \(.pr.state | ascii_downcase) at \(.pr.headRefOid) into \(.pr.baseRefName)"')" ;;
  adopt)
    printf '%s' "$_pick" | jq -c --argjson g "$GEN" --arg c "$COMMIT" --arg br "$BRANCH" \
      '{published: true, action: "adopted", generation: $g, commit: $c, branch: $br,
        pr_number: .pr.number, pr_url: .pr.url, pr_state: (.pr.state | ascii_downcase)}'
    exit 0 ;;
esac

_remote="$(en ls-remote "$INIT_REPO" "refs/heads/$BRANCH" 2>/dev/null)" || fail "cannot read $BRANCH from repo_url"
_rsha="$(printf '%s' "$_remote" | awk -v r="refs/heads/$BRANCH" '$2 == r {print $1}')"
if [ -z "$_rsha" ]; then
  maint
  en push --quiet --no-verify "$INIT_REPO" "$COMMIT:refs/heads/$BRANCH" 1>&2 ||
    fail "the push of $BRANCH was rejected (never forced)"
elif [ "$_rsha" != "$COMMIT" ]; then
  stop branch_conflict "$BRANCH already holds $_rsha"
fi

maint
OUT="$( (cd "$TMP" && gh pr create --repo "$REPO" --base "$EBRANCH" --head "$BRANCH" --title "$TITLE" --body-file "$TMP/body.md") )" ||
  fail "gh pr create failed"
URL="$(printf '%s\n' "$OUT" | grep -E '^https?://' | tail -n 1)"
NUM="$(printf '%s' "$URL" | sed -n 's|.*/pull/\([0-9][0-9]*\).*|\1|p')"
[ -n "$NUM" ] || fail "gh pr create printed no PR URL"
jq -nc --argjson g "$GEN" --arg c "$COMMIT" --arg br "$BRANCH" --argjson n "$NUM" --arg u "$URL" \
  '{published: true, action: "created", generation: $g, commit: $c, branch: $br,
    pr_number: $n, pr_url: $u, pr_state: "open"}'
