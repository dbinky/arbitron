#!/bin/sh
# finalize-pr.sh: pushes the commit the gates passed to the ARB work branch
# and opens or updates its pull request against the target. Gates are never
# waived, and their result is never taken from the caller.
#
#   finalize-pr.sh --init-key <key> [--draft]
#
# TRUSTED inputs (trust.sh): the init node's output at --init-key (work_dir,
# workspace, branch, target, base_sha, run_id, repo_url) and the gate evidence
# gates.sh wrote under the trusted root. stdin is otherwise UNTRUSTED text:
#   pr_title    optional; default "arb: <slug>" (slug, else the branch tail)
#   pr_body     optional free text placed above the gate table
#   slug        optional, for the default title
# A "gates" object or verdict on stdin is ignored.
#
# The commit is the work tree's HEAD, fetched into the trusted repo. It is
# pushed only when <trusted root>/evidence/<run_id>/<sha>/summary.json shows,
# for exactly that sha and the init base:
#   - verdict "pass", not partial, from the gate container (a host or custom
#     runner only with ARB_TEST_MODE=1);
#   - every gate present, each pass, or skipped for a reason the tier allows
#     (never "not selected"; race at R2/R3 only when no Go package changed;
#     wiring only when the run was not a slice);
#   - a tier no lower than risk.sh's tier for base..sha;
#   - when judge_required, a judge.json beside it recording verdict "pass"
#     for that sha (gates.sh --record-judge).
# Then the TARGET's scripts/ops/redaction-check.sh (fetched fresh from
# repo_url, never the branch's copy) scans the PR title and body
# (--stdin pr-text) and every outgoing commit (--diff <target> --head <sha>:
# messages, file names and the books, each commit on its own, so text added
# and removed again is still caught), with --require-denylist.
# The push is `git push <repo_url> <sha>:refs/heads/<branch>` from the trusted
# repo (never forced): the work tree's remotes, config and hooks play no
# part. gh runs outside the work tree with --repo taken from repo_url.
#
# stdout (one JSON object):
#   {pushed, branch, target, head_sha, pr_number, pr_url, action}
#   action = created | updated
#
# Exit 3: refused, nothing pushed (evidence missing or not good enough, the
# scanner missing or flagging). Exit 2: bad input. Exit 1: gh missing, the
# push was rejected (never forced), or gh failed (the push may then already
# have happened).
#
# The PR body lists gate names and statuses only, never gate details (they can
# hold local paths, and the PR is public).
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu

die() { echo "finalize-pr: $*" >&2; exit 2; }
refuse() { echo "finalize-pr: refusing to push: $*" >&2; exit 3; }
fail() { echo "finalize-pr: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"
ALL_GATES="build go-tests race dashboard embedded-dist scripts format layering sqlc secrets tamper wiring"

INIT_KEY=""
DRAFT=false
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --draft) DRAFT=true ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

arb_trusted_root || die "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"
BRANCH="$INIT_BRANCH"
TARGET="$INIT_TARGET"
SLUG="$(get slug)"
case "$BRANCH" in arb/?*) ;; *) die "branch must be arb/<slug>: $BRANCH" ;; esac
[ "$BRANCH" != "$TARGET" ] || die "branch and target are the same: $BRANCH"

command -v gh >/dev/null 2>&1 || fail "gh not found"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

arb_sync || fail "$ARB_ERR"
H="$ARB_HEAD"
EV="$TR/evidence/$INIT_RUN/$H"
[ -f "$EV/summary.json" ] || refuse "no gate evidence for $H: run the gates on this commit"
jq -e 'type == "object"' "$EV/summary.json" >/dev/null 2>&1 || refuse "the gate evidence for $H is not readable"

# The tier the diff itself carries; the evidence may not claim less.
tg diff --no-ext-diff --no-textconv --no-renames --name-only "$INIT_BASE" "$H" -- 2>/dev/null |
  jq -Rn '{paths: [inputs]}' | sh "$HERE/risk.sh" > "$TMP/risk.json" 2>/dev/null || refuse "cannot classify $INIT_BASE..$H"

TEST_MODE=false
[ "${ARB_TEST_MODE:-}" = 1 ] && TEST_MODE=true
PROBLEMS="$(jq -r --arg h "$H" --arg b "$INIT_BASE" --arg run "$INIT_RUN" --arg order "$ALL_GATES" \
  --argjson tm "$TEST_MODE" --slurpfile R "$TMP/risk.json" '
  def rank: {"R1": 1, "R2": 2, "R3": 3}[.] // 0;
  . as $s
  | ($order | split(" ")) as $o
  | [ (if .head_sha != $h then "evidence is for \(.head_sha // "no commit"), not \($h)" else empty end),
      (if .base_sha != $b then "evidence base \(.base_sha // "none") is not the init base \($b)" else empty end),
      (if .run_id != $run then "evidence belongs to another run" else empty end),
      (if .verdict != "pass" then "verdict is \(.verdict // "missing"), not pass" else empty end),
      (if .partial != false then "a partial (--only) run" else empty end),
      (if .runner == "container" or ($tm and (.runner == "host" or .runner == "custom")) then empty
       else "gates ran on runner \(.runner // "unknown"), not the gate container" end),
      (if (.tier | rank) < ($R[0].tier | rank) then "evidence tier \(.tier // "none") is below the diff tier \($R[0].tier)" else empty end),
      ( $o[] as $g | ($s.gates[$g] // null) as $e
        | if $e == null then "gate \($g) is missing"
          elif $e.status == "pass" then empty
          elif $e.status != "skipped" then "gate \($g) is \($e.status)"
          elif ($e.reason // "") == "not_selected" or ($e.reason // "") == "" then "gate \($g) was not run"
          elif $g == "race" and ($s.tier == "R2" or $s.tier == "R3") and $e.reason != "no_go_package" then "race skipped at \($s.tier)"
          elif $e.reason == "tier_r1" and $s.tier != "R1" then "gate \($g) skipped as R1 at \($s.tier)"
          elif $e.reason == "not_a_slice" and ($g != "wiring" or $s.slice_run != false) then "gate \($g) skipped as not a slice"
          elif ($e.reason | IN("tier_r1", "no_go_package", "no_go_file", "no_go_change", "no_dashboard_change",
                               "no_script_change", "no_generated_change", "not_a_slice")) then empty
          else "gate \($g) skipped for an unknown reason" end) ] | .[]' "$EV/summary.json")" ||
  refuse "the gate evidence for $H is malformed"
[ -z "$PROBLEMS" ] || refuse "$(printf '%s' "$PROBLEMS" | tr '\n' ';')"
if [ "$(jq -r '.judge_required' "$EV/summary.json")" != false ]; then
  [ -f "$EV/judge.json" ] || refuse "the tamper judge has not ruled on $H (judge_required)"
  jq -e --arg h "$H" '.sha == $h and .verdict == "pass"' "$EV/judge.json" >/dev/null 2>&1 ||
    refuse "the tamper judge did not pass $H"
fi

TITLE="$(get pr_title | tr '\r\n\t' '   ' | sed 's/  */ /g; s/^ //; s/ $//' | cut -c1-200)"
if [ -z "$TITLE" ]; then
  if [ -n "$SLUG" ]; then TITLE="arb: $SLUG"; else TITLE="arb: ${BRANCH#arb/}"; fi
fi

{
  b="$(get pr_body)"
  if [ -n "$b" ]; then printf '%s\n\n' "$b"; fi
  printf '## Gates\n\n'
  jq -r --arg h "$(printf '%s' "$H" | cut -c1-12)" '
    "Verdict: pass" + (if .tier then " (tier " + .tier + ")" else "" end) + " at " + $h + ".\n",
    "| Gate | Status |", "|---|---|",
    ((.gates // {}) | to_entries[] | "| " + (.key | gsub("[|\n]"; " ")) + " | " + ((.value.status // "") | gsub("[|\n]"; " ")) + " |")' \
    "$EV/summary.json"
  printf '\nOpened by an ARB pipeline run. Gates are scripts; none was waived.\n'
} > "$TMP/body.md"

# Everything published is scanned by the TARGET's redaction check, fetched
# fresh: the branch's own copy is doer-controlled. Fails closed when the
# target has no scanner, the denylist is missing, or the scan errors.
arb_fetch_target || refuse "$ARB_ERR"
tg show "refs/arb/target:scripts/ops/redaction-check.sh" > "$TMP/redaction-check.sh" 2>/dev/null ||
  refuse "$TARGET has no scripts/ops/redaction-check.sh"
{ printf '%s\n' "$TITLE"; cat "$TMP/body.md"; } > "$TMP/pr-text"
if ! bash "$TMP/redaction-check.sh" --require-denylist --stdin pr-text < "$TMP/pr-text" 1>&2; then
  refuse "the redaction check flagged (or could not scan) the PR title or body"
fi
if ! (cd "$TREPO" && GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
      bash "$TMP/redaction-check.sh" --require-denylist --diff refs/arb/target --head "$H") 1>&2; then
  refuse "the redaction check flagged (or could not scan) the outgoing commits"
fi

tgn push --quiet "$INIT_REPO" "$H:refs/heads/$BRANCH" 1>&2 ||
  fail "push of $BRANCH was rejected (never forced): fetch and merge, then re-run the gates"

# gh_repo: [HOST/]OWNER/REPO from repo_url, else the URL itself.
case "$INIT_REPO" in
  file://*) REPO="$INIT_REPO" ;;
  *) REPO="$(printf '%s' "$INIT_REPO" | sed -E -e 's#\.git$##' \
       -e 's#^https://([^/@]+@)?([^/]+)/([^/]+)/([^/]+)$#\2/\3/\4#' \
       -e 's#^ssh://([^/@]+@)?([^/:]+)(:[0-9]+)?/([^/]+)/([^/]+)$#\2/\4/\5#' \
       -e 's#^[^@/:]+@([^:/]+):([^/]+)/([^/]+)$#\1/\2/\3#')" ;;
esac

LIST="$( (cd "$TMP" && gh pr list --repo "$REPO" --head "$BRANCH" --base "$TARGET" --state open --json number,url --limit 1) )" ||
  fail "gh pr list failed"
NUM="$(printf '%s' "$LIST" | jq -r '.[0].number // empty' 2>/dev/null || true)"
if [ -n "$NUM" ]; then
  URL="$(printf '%s' "$LIST" | jq -r '.[0].url // ""')"
  (cd "$TMP" && gh pr edit "$NUM" --repo "$REPO" --title "$TITLE" --body-file "$TMP/body.md") 1>&2 || fail "gh pr edit failed"
  ACTION=updated
else
  if [ "$DRAFT" = true ]; then
    OUT="$( (cd "$TMP" && gh pr create --repo "$REPO" --base "$TARGET" --head "$BRANCH" --title "$TITLE" --body-file "$TMP/body.md" --draft) )" ||
      fail "gh pr create failed"
  else
    OUT="$( (cd "$TMP" && gh pr create --repo "$REPO" --base "$TARGET" --head "$BRANCH" --title "$TITLE" --body-file "$TMP/body.md") )" ||
      fail "gh pr create failed"
  fi
  URL="$(printf '%s\n' "$OUT" | grep -E '^https?://' | tail -n 1)"
  NUM="$(printf '%s' "$URL" | sed -n 's|.*/pull/\([0-9][0-9]*\).*|\1|p')"
  ACTION=created
fi

jq -n --arg b "$BRANCH" --arg t "$TARGET" --arg h "$H" --arg n "$NUM" --arg u "$URL" --arg a "$ACTION" \
  '{pushed: true, branch: $b, target: $t, head_sha: $h,
    pr_number: (if $n == "" then null else ($n | tonumber) end), pr_url: (if $u == "" then null else $u end), action: $a}'
