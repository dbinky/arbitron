#!/bin/sh
# finalize-pr.sh: pushes the ARB work branch and opens or updates its pull
# request against the target. Gates are never waived: it refuses to push
# unless the gates.sh summary for exactly this HEAD says pass.
#
#   finalize-pr.sh [--gates-var <key>] [--draft]
#
# stdin (one JSON object):
#   work_dir    the work tree, checked out on branch
#   branch      the work branch; must be arb/<slug>
#   target      the PR base (main or an epic branch)
#   gates       the gates.sh summary object (or the dotted key --gates-var
#               names, e.g. run-gates or run-gates.summary)
#   pr_title    optional; default "arb: <slug>" (slug, else the branch tail)
#   pr_body     optional free text placed above the gate table
#   slug        optional, for the default title
#
# stdout (one JSON object):
#   {pushed, branch, target, head_sha, pr_number, pr_url, action}
#   action = created | updated
#
# Refusals, exit 3, nothing pushed: no gates object; gates.verdict is not
# exactly "pass" (partial is not pass); any gate inside reports fail;
# gates.head_sha is not the work tree's HEAD (gates must have run on what is
# pushed); or the target's scripts/ops/redaction-check.sh is missing or flags
# the PR title or body. Exit 2: bad input. Exit 1: gh missing, the push was rejected (never
# forced), or gh failed (the push may then already have happened).
#
# The PR body lists gate names and statuses only, never gate details (they can
# hold local paths, and the PR is public). gh runs in work_dir and uses its
# origin remote; auth comes from the script node's environment.
set -eu

die() { echo "finalize-pr: $*" >&2; exit 2; }
refuse() { echo "finalize-pr: refusing to push: $*" >&2; exit 3; }
fail() { echo "finalize-pr: $*" >&2; exit 1; }

GATES_VAR=gates
DRAFT=false
while [ $# -gt 0 ]; do
  case "$1" in
    --gates-var) [ $# -ge 2 ] || die "--gates-var needs a key"; GATES_VAR="$2"; shift ;;
    --draft) DRAFT=true ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

WORK="$(get work_dir)"
BRANCH="$(get branch)"
TARGET="$(get target)"
SLUG="$(get slug)"
[ -n "$WORK" ] || die "work_dir not set"
[ -n "$BRANCH" ] || die "branch not set"
[ -n "$TARGET" ] || die "target not set"

check_ref() {
  case "$2" in -*) die "$1 must not begin with '-': $2" ;; esac
  git check-ref-format "refs/heads/$2" >/dev/null 2>&1 || die "$1 is not a valid branch name: $2"
}
check_ref branch "$BRANCH"
check_ref target "$TARGET"
case "$BRANCH" in arb/?*) ;; *) die "branch must be arb/<slug>: $BRANCH" ;; esac
[ "$BRANCH" != "$TARGET" ] || die "branch and target are the same: $BRANCH"

git -C "$WORK" rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "not a git worktree: $WORK"
CUR="$(git -C "$WORK" symbolic-ref --short -q HEAD || true)"
[ "$CUR" = "$BRANCH" ] || die "work_dir is on '$CUR', not $BRANCH"
HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"

# The gates summary, by a dotted key.
GATES="$(printf '%s' "$IN" | jq -c --arg k "$GATES_VAR" 'getpath($k | split(".")) // null')"
printf '%s' "$GATES" | jq -e 'type == "object"' >/dev/null 2>&1 || refuse "no gates summary at '$GATES_VAR'"
VERDICT="$(printf '%s' "$GATES" | jq -r '.verdict // ""')"
[ "$VERDICT" = pass ] || refuse "gates verdict is '${VERDICT:-missing}', not pass"
printf '%s' "$GATES" | jq -e '(.gates // {}) | type == "object" and all(.[]; (.status // "") != "fail")' >/dev/null ||
  refuse "a gate inside the summary failed"
GHEAD="$(printf '%s' "$GATES" | jq -r '.head_sha // ""')"
[ "$GHEAD" = "$HEAD_SHA" ] || refuse "gates ran on '${GHEAD:-unknown}', HEAD is $HEAD_SHA"

command -v gh >/dev/null 2>&1 || fail "gh not found"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

TITLE="$(get pr_title | tr '\r\n\t' '   ' | sed 's/  */ /g; s/^ //; s/ $//' | cut -c1-200)"
if [ -z "$TITLE" ]; then
  if [ -n "$SLUG" ]; then TITLE="arb: $SLUG"; else TITLE="arb: ${BRANCH#arb/}"; fi
fi

{
  b="$(get pr_body)"
  if [ -n "$b" ]; then printf '%s\n\n' "$b"; fi
  printf '## Gates\n\n'
  printf '%s' "$GATES" | jq -r --arg h "$(printf '%s' "$HEAD_SHA" | cut -c1-12)" '
    "Verdict: pass" + (if .tier then " (tier " + .tier + ")" else "" end) + " at " + $h + ".\n",
    "| Gate | Status |", "|---|---|",
    ((.gates // {}) | to_entries[] | "| " + (.key | gsub("[|\n]"; " ")) + " | " + ((.value.status // "") | gsub("[|\n]"; " ")) + " |")'
  printf '\nOpened by an ARB pipeline run. Gates are scripts; none was waived.\n'
} > "$TMP/body.md"

# The title and body are public. Scan them with the TARGET's redaction check,
# fetched fresh from origin: the branch's own copy is doer-controlled. Fails
# closed when the target has no scanner, the denylist is missing, or the scan
# errors. Findings name lines and categories only, never the matched text.
git -C "$WORK" fetch --quiet origin "+refs/heads/$TARGET:refs/arb/scan-base" 1>&2 ||
  refuse "cannot fetch $TARGET to read its redaction check"
git -C "$WORK" show "refs/arb/scan-base:scripts/ops/redaction-check.sh" > "$TMP/redaction-check.sh" 2>/dev/null ||
  refuse "$TARGET has no scripts/ops/redaction-check.sh"
{ printf '%s\n' "$TITLE"; cat "$TMP/body.md"; } > "$TMP/pr-text"
if ! bash "$TMP/redaction-check.sh" --require-denylist --stdin pr-text < "$TMP/pr-text" 1>&2; then
  refuse "the redaction check flagged (or could not scan) the PR title or body"
fi

git -C "$WORK" push --quiet origin "HEAD:refs/heads/$BRANCH" 1>&2 ||
  fail "push of $BRANCH was rejected (never forced): fetch and merge, then re-run the gates"

LIST="$( (cd "$WORK" && gh pr list --head "$BRANCH" --base "$TARGET" --state open --json number,url --limit 1) )" ||
  fail "gh pr list failed"
NUM="$(printf '%s' "$LIST" | jq -r '.[0].number // empty' 2>/dev/null || true)"
if [ -n "$NUM" ]; then
  URL="$(printf '%s' "$LIST" | jq -r '.[0].url // ""')"
  (cd "$WORK" && gh pr edit "$NUM" --title "$TITLE" --body-file "$TMP/body.md") 1>&2 || fail "gh pr edit failed"
  ACTION=updated
else
  if [ "$DRAFT" = true ]; then
    OUT="$( (cd "$WORK" && gh pr create --base "$TARGET" --head "$BRANCH" --title "$TITLE" --body-file "$TMP/body.md" --draft) )" ||
      fail "gh pr create failed"
  else
    OUT="$( (cd "$WORK" && gh pr create --base "$TARGET" --head "$BRANCH" --title "$TITLE" --body-file "$TMP/body.md") )" ||
      fail "gh pr create failed"
  fi
  URL="$(printf '%s\n' "$OUT" | grep -E '^https?://' | tail -n 1)"
  NUM="$(printf '%s' "$URL" | sed -n 's|.*/pull/\([0-9][0-9]*\).*|\1|p')"
  ACTION=created
fi

jq -n --arg b "$BRANCH" --arg t "$TARGET" --arg h "$HEAD_SHA" --arg n "$NUM" --arg u "$URL" --arg a "$ACTION" \
  '{pushed: true, branch: $b, target: $t, head_sha: $h,
    pr_number: (if $n == "" then null else ($n | tonumber) end), pr_url: (if $u == "" then null else $u end), action: $a}'
