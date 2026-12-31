#!/bin/sh
# finalize-pr.sh: pushes the commit the gates passed to the ARB work branch
# and opens or updates its pull request against the target. Gates are never
# waived, and their result is never taken from the caller.
#
#   finalize-pr.sh --init-key <key> [--draft] [--docs --head <approved sha>]
#
# --docs (ARB-docfix): HEAD must be --head, the commit the judge approved
# (refused otherwise). Instead of gates.sh's evidence, a docs-check.sh record
# <trusted root>/evidence/<run_id>/<sha>/docs.json for exactly that sha, the
# init base and this run, verdict pass; and every changed path, recomputed
# here for every outgoing commit (a change made and reverted counts), under
# docs/ or a top-level *.md, none a .git* file. No plan, gate
# summary or judge record is read. Everything else below (base revalidation,
# redaction scans, push, PR) is the same; the PR body names the docs check.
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
#   - a tier no lower than risk.sh's tier for base..sha;
#   - every gate present and pass, or skipped only where THIS diff allows it
#     (recomputed here, never taken from the summary):
#       race            tier_r1 at R1; no_go_package when no .go, go.mod or
#                       go.sum path changed
#       dashboard, embedded-dist   no_dashboard_change when nothing under
#                       dashboard/ or adapter/dashboard/dist/ changed
#       scripts         no_script_change when nothing under samples/,
#                       scripts/ or tests/ changed
#       format          no_go_file when no .go file is changed at head
#       layering        no_go_change as race's no_go_package
#       sqlc            no_generated_change when nothing under
#                       adapter/sqlite/generated/ changed
#     build, go-tests, secrets, tamper and wiring are never skippable: an ARB
#     run is a slice run, so wiring must pass;
#   - plan_sha256 naming an approved plan record of this run and base
#     (trust.sh arb_load_plan);
#   - for a test_defect plan, a repeat.json beside it: 20 of 20 runs of the
#     root test passed at this commit, run, base, plan and runner. The one
#     bound root is a Go test {dir: <package dir>, name} or a bats test
#     {dir: tests/arb/<file>.bats, name: <title>, kind: "bats"}; repeat.json
#     names either as {dir, name}
#   - when judge_required, a judge.json beside it (gates.sh --record-judge)
#     for that sha, verdict pass, ruled on exactly the tamper findings beside
#     it (findings_sha256), with a legitimate ruling for every judgeable
#     finding and no forced void, by a judge whose family differs from the
#     doer's (case-insensitive; both from the manifest).
# When that evidence is a pass another run earned (reused_from; decision
# 0166), it must still count when the push is made: trust.sh
# arb_reuse_authorize, whose lock is held until the push is done, so a
# revocation is either seen here or comes after the push.
# The init base is revalidated against the target fetched now: it must still
# be the merge-base of the sha and the target.
# Then <trusted root>/bin/redaction-check.sh (installed from main by
# install-lib.sh; never the branch's or the target's copy; missing refuses)
# scans the PR title and body (--stdin pr-text) and every outgoing commit
# (--diff <target> --head <sha>: messages, file names and the books, each
# commit on its own, so text added and removed again is still caught), with
# --require-denylist. A private copy is what runs.
# The push is `git push <repo_url> <sha>:refs/heads/<branch>` from the trusted
# repo (never forced): the work tree's remotes, config and hooks play no
# part. gh runs outside the work tree with --repo taken from repo_url.
#
# stdout (one JSON object):
#   {pushed, branch, target, head_sha, pr_number, pr_url, action}
#   action = created | updated
#
# Exit 3: refused, nothing pushed (evidence missing or not good enough, the
# base no longer the merge-base, the scanner missing or flagging). Exit 2: bad input. Exit 1: gh missing, the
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
DOCS=false
APPROVED=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --draft) DRAFT=true ;;
    --docs) DOCS=true ;;
    --head) [ $# -ge 2 ] || die "--head needs a commit id"; APPROVED="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"
if [ "$DOCS" = true ]; then
  printf '%s' "$APPROVED" | grep -Eq '^[0-9a-f]{40}([0-9a-f]{24})?$' || die "--docs needs --head <the approved commit's full id>"
elif [ -n "$APPROVED" ]; then
  printf '%s' "$APPROVED" | grep -Eq '^[0-9a-f]{40}([0-9a-f]{24})?$' || die "--head needs the approved commit's full id"
fi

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
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

arb_sync || fail "$ARB_ERR"
H="$ARB_HEAD"
# --docs pushes only the commit the judge approved, whatever else passed.
# --head pushes only the commit the judges approved, whatever else passed.
[ -z "$APPROVED" ] || [ "$H" = "$APPROVED" ] || refuse "HEAD $H is not the approved commit $APPROVED"
EV="$TR/evidence/$INIT_RUN/$H"
# One generation of the evidence from the first check to the push.
arb_evidence_lock || refuse "$ARB_ERR"
if [ "$DOCS" = true ]; then
  [ -f "$EV/docs.json" ] || refuse "no docs-check record for $H: run docs-check.sh on this commit"
  jq -e 'type == "object"' "$EV/docs.json" >/dev/null 2>&1 || refuse "the docs-check record for $H is not readable"
else
  [ -f "$EV/summary.json" ] || refuse "no gate evidence for $H: run the gates on this commit"
  jq -e 'type == "object"' "$EV/summary.json" >/dev/null 2>&1 || refuse "the gate evidence for $H is not readable"
fi

# The base, revalidated against the target as it is now.
arb_fetch_target || refuse "$ARB_ERR"
arb_check_base "$H" || refuse "$ARB_ERR"

if [ "$DOCS" = true ]; then
  arb_names "$TMP/paths.net" --no-ext-diff --no-textconv --no-renames "$INIT_BASE" "$H" -- 2>/dev/null || refuse "$ARB_ERR"
  [ -s "$TMP/paths.net" ] || refuse "$INIT_BASE..$H changes nothing"
  # Every path any outgoing commit touches (merges against each parent), not
  # only the net diff: a source change made and reverted is still published.
  tg log -z --format= --name-only --no-renames -m "$INIT_BASE..$H" -- > "$TMP/paths.z" 2>/dev/null ||
    refuse "cannot list the outgoing commits' paths"
  if [ "$(tr -d '\000' < "$TMP/paths.z" | LC_ALL=C tr -cd '[:cntrl:]' | wc -c)" -ne 0 ]; then
    refuse "an outgoing commit touches a path holding a control character"
  fi
  { tr '\000' '\n' < "$TMP/paths.z"; cat "$TMP/paths.net"; } | LC_ALL=C grep -a . | LC_ALL=C sort -u > "$TMP/paths"
  # Byte-oriented throughout: a name that is not valid UTF-8 is still a line.
  OUTSIDE="$(LC_ALL=C grep -avE '^(docs/.+|[^/]+\.md)$' "$TMP/paths" || true)"
  GITF="$(LC_ALL=C grep -aE '(^|/)\.git[^/]*$' "$TMP/paths" || true)"
  [ -z "$OUTSIDE$GITF" ] || refuse "not a docs-only change: $(printf '%s\n%s' "$OUTSIDE" "$GITF" | LC_ALL=C grep -a . | head -n 5 | tr '\n' ' ')"
  DPROB="$(jq -r --arg h "$H" --arg b "$INIT_BASE" --arg run "$INIT_RUN" '
    [ (if .head_sha != $h then "the docs check judged \(.head_sha // "no commit"), not \($h)" else empty end),
      (if .base_sha != $b then "the docs check base \(.base_sha // "none") is not the init base \($b)" else empty end),
      (if .run_id != $run then "the docs check belongs to another run" else empty end),
      (if .verdict != "pass" then "the docs check verdict is \(.verdict // "missing"), not pass" else empty end) ] | .[]' \
    "$EV/docs.json")" || refuse "the docs-check record for $H is malformed"
  [ -z "$DPROB" ] || refuse "$(printf '%s' "$DPROB" | tr '\n' ';')"
else

# The tier the diff itself carries; the evidence may not claim less. The
# same diff decides which skips are allowed.
arb_names "$TMP/paths" --no-ext-diff --no-textconv --no-renames "$INIT_BASE" "$H" -- 2>/dev/null || refuse "$ARB_ERR"
arb_names "$TMP/paths.head" --no-ext-diff --no-textconv --no-renames --diff-filter=d "$INIT_BASE" "$H" -- 2>/dev/null || refuse "$ARB_ERR"
jq -Rn '{paths: [inputs]}' "$TMP/paths" | sh "$HERE/risk.sh" > "$TMP/risk.json" 2>/dev/null || refuse "cannot classify $INIT_BASE..$H"
has() { if grep -qE "$1" "$2"; then echo true; else echo false; fi; }
GO_CHANGE="$(has '(\.go|(^|/)go\.(mod|sum))$' "$TMP/paths")"
GO_FILE="$(grep -E '\.go$' "$TMP/paths.head" | grep -qvE '(^|/)(testdata|vendor)/' && echo true || echo false)"
DASH="$(has '^(dashboard/|adapter/dashboard/dist/)' "$TMP/paths")"
SCRIPTS="$(has '^(samples/|scripts/|tests/)' "$TMP/paths")"
GEN="$(has '^adapter/sqlite/generated/' "$TMP/paths")"

TEST_MODE=false
[ "${ARB_TEST_MODE:-}" = 1 ] && TEST_MODE=true
PROBLEMS="$(jq -r --arg h "$H" --arg b "$INIT_BASE" --arg run "$INIT_RUN" --arg order "$ALL_GATES" \
  --argjson tm "$TEST_MODE" --slurpfile R "$TMP/risk.json" \
  --argjson go "$GO_CHANGE" --argjson gofile "$GO_FILE" --argjson dash "$DASH" --argjson scripts "$SCRIPTS" \
  --argjson gen "$GEN" '
  def rank: {"R1": 1, "R2": 2, "R3": 3}[.] // 0;
  # allowed($g; $reason; $tier): may gate $g be skipped for $reason on THIS diff?
  def allowed($g; $r; $tier):
    if $g == "race" then ($r == "tier_r1" and $tier == "R1") or ($r == "no_go_package" and ($go | not))
    elif $g == "dashboard" or $g == "embedded-dist" then $r == "no_dashboard_change" and ($dash | not)
    elif $g == "scripts" then $r == "no_script_change" and ($scripts | not)
    elif $g == "format" then $r == "no_go_file" and ($gofile | not)
    elif $g == "layering" then $r == "no_go_change" and ($go | not)
    elif $g == "sqlc" then $r == "no_generated_change" and ($gen | not)
    else false end;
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
          elif allowed($g; $e.reason; $s.tier) then empty
          else "gate \($g) skipped (\($e.reason)) where this diff does not allow it" end) ] | .[]' "$EV/summary.json")" ||
  refuse "the gate evidence for $H is malformed"
[ -z "$PROBLEMS" ] || refuse "$(printf '%s' "$PROBLEMS" | tr '\n' ';')"
# The approved plan the gates judged against must still be a pass record.
arb_load_plan "$(jq -c '{plan_sha256: (.plan_sha256 // "")}' "$EV/summary.json")" "$TMP" ||
  refuse "the evidence names no approved plan: $ARB_ERR"
# A test-defect plan (decision 0066): its root test passed all 20 repeated
# runs at THIS commit (gates.sh --repeat), not only at some earlier pass.
if jq -e '.test_defect == true' "$TMP/plan.json" >/dev/null 2>&1; then
  [ -n "$APPROVED" ] || refuse "a test-defect plan is finalized only with --head <the approved commit>"
  # Its trusted red record at the base and kept record at this commit
  # (repro-check.sh), and a change of exactly the bound test file.
  RD="$TR/evidence/$INIT_RUN/repro"
  jq -e --arg b "$INIT_BASE" --arg run "$INIT_RUN" --arg ps "$PLAN_SHA" '
    .verdict == "red" and .test_defect == true and .red_sha == $b and .base_sha == $b
    and .run_id == $run and .plan_sha256 == $ps' "$RD/$INIT_BASE.json" >/dev/null 2>&1 ||
    refuse "no trusted red record of this test-defect plan at the base $INIT_BASE"
  jq -e --arg h "$H" --arg b "$INIT_BASE" --arg run "$INIT_RUN" --arg ps "$PLAN_SHA" '
    .verdict == "kept" and .test_defect == true and .head_sha == $h and .red_sha == $b and .base_sha == $b
    and .run_id == $run and .plan_sha256 == $ps' "$RD/kept-$H.json" >/dev/null 2>&1 ||
    refuse "no trusted kept record of this test-defect plan at $H"
  arb_names "$TMP/defect.paths" --no-ext-diff --no-textconv --no-renames "$INIT_BASE" "$H" -- 2>/dev/null || refuse "$ARB_ERR"
  [ "$(jq -Rn '[inputs]' < "$TMP/defect.paths" | jq -c .)" = "$(jq -c '[.test_file]' "$TMP/plan.json")" ] ||
    refuse "a test-defect change must touch exactly its test file"
  [ -f "$EV/repeat.json" ] || refuse "no repeat evidence for $H: run gates.sh --repeat on this commit"
  jq -s -e --arg h "$H" --arg b "$INIT_BASE" --arg run "$INIT_RUN" --arg ps "$PLAN_SHA" \
    --slurpfile S "$EV/summary.json" --slurpfile P "$TMP/plan.json" '
    length == 1 and (.[0] | type == "object" and .head_sha == $h and .base_sha == $b and .run_id == $run
      and .plan_sha256 == $ps and .runner == $S[0].runner
      and .root == ($P[0].root_tests[0] | if .kind == "bats" then {dir, name} else . end)
      and .count == 20 and .complete == 20 and .passed == 20 and .failed == 0 and .incomplete == 0)' \
    "$EV/repeat.json" >/dev/null 2>&1 ||
    refuse "the root test did not pass 20 of 20 repeated runs at $H"
fi
if [ "$(jq -r '.judge_required' "$EV/summary.json")" != false ]; then
  [ -f "$EV/judge.json" ] || refuse "the tamper judge has not ruled on $H (judge_required)"
  [ -f "$EV/tamper/findings.json" ] || refuse "no tamper findings beside the judge's ruling"
  FSHA="$(arb_sha256 < "$EV/tamper/findings.json")" || refuse "cannot hash the tamper findings"
  JPROB="$(jq -r --arg h "$H" --arg fs "$FSHA" --slurpfile F "$EV/tamper/findings.json" '
    def fam: (. // "") | tostring | ascii_downcase | gsub("^\\s+|\\s+$"; "");
    ($F[0].findings // [] | map(select(.judgeable == true) | .id)) as $need
    | [ (if .sha != $h then "the judge ruled on \(.sha // "no commit"), not \($h)" else empty end),
        (if .verdict != "pass" then "the judge did not pass \($h)" else empty end),
        (if .findings_sha256 != $fs then "the judge ruled on other tamper findings" else empty end),
        (if ($F[0].force_void // false) then "the tamper findings are a forced void" else empty end),
        (if (.doer_family | fam) == "" or (.judge_family | fam) == "" then "the doer or judge family is not recorded"
         elif (.doer_family | fam) == (.judge_family | fam) then "the judge is of the doer family (\(.judge_family | fam))"
         else empty end),
        ( $need[] as $id
          | if any((.rulings // [])[]; .id == $id and .legitimate == true) then empty
            else "no legitimate ruling on finding \($id)" end) ] | .[]' "$EV/judge.json" 2>/dev/null)" ||
    refuse "the judge's ruling is malformed"
  [ -z "$JPROB" ] || refuse "$(printf '%s' "$JPROB" | tr '\n' ';')"
fi
fi

TITLE="$(get pr_title | tr '\r\n\t' '   ' | sed 's/  */ /g; s/^ //; s/ $//' | cut -c1-200)"
if [ -z "$TITLE" ]; then
  if [ -n "$SLUG" ]; then TITLE="arb: $SLUG"; else TITLE="arb: ${BRANCH#arb/}"; fi
fi

{
  b="$(get pr_body)"
  if [ -n "$b" ]; then printf '%s\n\n' "$b"; fi
  if [ "$DOCS" = true ]; then
    printf '## Docs check\n\nVerdict: pass at %s: docs-only scope, links and format (docs-check.sh).\n' \
      "$(printf '%s' "$H" | cut -c1-12)"
  else
    printf '## Gates\n\n'
    jq -r --arg h "$(printf '%s' "$H" | cut -c1-12)" '
      "Verdict: pass" + (if .tier then " (tier " + .tier + ")" else "" end) + " at " + $h + ".\n",
      "| Gate | Status |", "|---|---|",
      ((.gates // {}) | to_entries[] | "| " + (.key | gsub("[|\n]"; " ")) + " | " + ((.value.status // "") | gsub("[|\n]"; " ")) + " |")' \
      "$EV/summary.json"
  fi
  printf '\nOpened by an ARB pipeline run. Gates are scripts; none was waived.\n'
} > "$TMP/body.md"

# Everything published is scanned by the redaction check installed under the
# trusted root: the branch's and the target's copies are not trusted code.
# The scan covers the whole outgoing change (pathspec "."), not only the
# books: an ARB branch publishes code too.
# Fails closed when it is missing, the denylist is missing, or the scan errors.
[ -f "$TR/bin/redaction-check.sh" ] && [ ! -L "$TR/bin/redaction-check.sh" ] ||
  refuse "no redaction check at $TR/bin/redaction-check.sh (install it with install-lib.sh)"
cp "$TR/bin/redaction-check.sh" "$TMP/redaction-check.sh" || refuse "cannot read the redaction check"
{ printf '%s\n' "$TITLE"; cat "$TMP/body.md"; } > "$TMP/pr-text"
if ! printf 'refs/heads/%s\n' "$BRANCH" | bash "$TMP/redaction-check.sh" --require-denylist --stdin ref 1>&2; then
  refuse "the redaction check flagged (or could not scan) the branch name"
fi
if ! bash "$TMP/redaction-check.sh" --require-denylist --stdin pr-text < "$TMP/pr-text" 1>&2; then
  refuse "the redaction check flagged (or could not scan) the PR title or body"
fi
if ! (cd "$TREPO" && GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
      bash "$TMP/redaction-check.sh" --require-denylist --diff refs/arb/target --head "$H" -- .) 1>&2; then
  # The commit itself was refused: no run may be given a pass of it.
  arb_reuse_revoke "$H" || fail "$ARB_ERR"
  refuse "the redaction check flagged (or could not scan) the outgoing commits"
fi

# docs.json is never a reused record.
[ "$DOCS" = true ] || arb_reuse_authorize "$INIT_RUN" "$H" || refuse "$ARB_ERR"
tgn push --quiet "$INIT_REPO" "$H:refs/heads/$BRANCH" 1>&2 ||
  fail "push of $BRANCH was rejected (never forced): fetch and merge, then re-run the gates"
arb_reuse_unlock

REPO="$(arb_gh_repo "$INIT_REPO")"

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
