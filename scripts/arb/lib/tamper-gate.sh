#!/bin/sh
# tamper-gate.sh (ARB): the shared tamper gate plus Arbitron's own rules
# (ARB design §6).
#
#   tamper-gate.sh [--allow-baseline-edit] [<base> [<head>]]
#
# base defaults to stdin base_sha, head to HEAD. --allow-baseline-edit is for
# ARB-baseline only; it lives in the node's fixed args, never in an input.
#
# stdin (one JSON object), passed through to the shared gate as well:
#   work_dir             the work tree
#   workspace            the instance workspace (tamper/ lives there)
#   base_sha             default base
#   scope_paths          the run's fixed scope: an array of repo-relative
#                        path prefixes, or one string split on commas and
#                        newlines. "dir/" or "dir" matches everything under
#                        dir; "file" matches that file.
#   shared_tamper_gate   ABSOLUTE path of the shared @lib/tamper-gate.sh. A
#                        private lib script cannot find the shared one by
#                        $(dirname "$0"), so the workflow passes it. Missing,
#                        relative or unreadable fails closed (exit 2).
#   plan_file            optional absolute path of the slice/task plan whose
#                        steps may authorize a deletion, skip or timeout raise
#
# stdout: the shared gate's object with the ARB findings appended (ids A1..)
# and clean / needs_judge / force_void / blocking_count / summary recomputed,
# plus arb_findings and force_void_reasons. The same object replaces
# <workspace>/tamper/findings.json, so tamper-verdict.sh and the judge see the
# ARB findings.
#
# ARB findings. Forced void (judgeable: false):
#   out_of_scope                any changed path (either side of a rename)
#                               outside scope_paths
#   arb_baseline_edited         a path under .arbitron/baselines/ without
#                               --allow-baseline-edit
#   test_removed_unauthorized   a Go Test/Fuzz function present at base in a
#                               package directory and gone at head
#   test_skipped_unauthorized   a skip marker the shared gate found, added to
#                               a test that existed at base
#   test_timeout_raised         in a test file, Makefile, shell or bats
#                               script, CI workflow or test config: the
#                               largest duration on changed timeout/deadline
#                               lines went up
# A plan step authorizes one of the last three when it is a real step line
# ("- [ ]" or "- [x]"; "- [n/a]" does not count) that names the test as a
# whole word (Go: the test function; elsewhere: the file path) and says
# delete/remove, skip, or timeout respectively.
# Judgeable (inside scope): go_mod_changed (go.mod, go.sum),
# sqlc_generated_changed (adapter/sqlite/generated/), github_changed
# (.github/).
#
# A history rewrite (shared history_rewritten) is already a forced void; no
# ARB checks run then. Exit 2: bad input or the shared gate's exit 2 (nothing
# printed). Exit 1: the shared gate failed otherwise or printed no JSON object.
set -eu

die() { echo "tamper-gate(arb): $*" >&2; exit 2; }
fail() { echo "tamper-gate(arb): $*" >&2; exit 1; }

ALLOW_BASELINE=false
BASE_ARG=""
HEAD_ARG=""
while [ $# -gt 0 ]; do
  case "$1" in
    --allow-baseline-edit) ALLOW_BASELINE=true ;;
    -*) die "unknown flag: $1" ;;
    *)
      if [ -z "$BASE_ARG" ]; then BASE_ARG="$1"
      elif [ -z "$HEAD_ARG" ]; then HEAD_ARG="$1"
      else die "too many arguments"
      fi ;;
  esac
  shift
done

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

WORK="$(get work_dir)"
WS="$(get workspace)"
SHARED="$(get shared_tamper_gate)"
PLAN="$(get plan_file)"
BASE="${BASE_ARG:-$(get base_sha)}"
HEAD="${HEAD_ARG:-HEAD}"

[ -n "$SHARED" ] || die "shared_tamper_gate not set (absolute path of the shared @lib/tamper-gate.sh)"
case "$SHARED" in /*) ;; *) die "shared_tamper_gate must be absolute: $SHARED" ;; esac
[ -f "$SHARED" ] && [ -r "$SHARED" ] || die "shared_tamper_gate not readable: $SHARED"
[ -n "$WORK" ] || die "work_dir not set"
[ -n "$WS" ] || die "workspace not set"
case "$WS" in /*) ;; *) die "workspace must be absolute: $WS" ;; esac
[ -n "$BASE" ] || die "no base: give <base> or base_sha"
if [ -n "$PLAN" ]; then
  case "$PLAN" in /*) ;; *) die "plan_file must be absolute: $PLAN" ;; esac
  [ -f "$PLAN" ] && [ -r "$PLAN" ] || die "plan_file not readable: $PLAN"
fi

SCOPE="$(printf '%s' "$IN" | jq -c '
  if has("scope_paths") | not then error("scope_paths not set")
  else .scope_paths end
  | if type == "string" then [splits("[,\n]") | gsub("^\\s+|\\s+$"; "") | select(. != "")]
    elif type == "array" then (if all(.[]; type == "string") then . else error("scope_paths entries must be strings") end)
    else error("scope_paths must be an array or a string") end
  | map(ltrimstr("./"))
  | map(if . == "" or . == "." or startswith("/") or test("(^|/)\\.\\.(/|$)") or test("\\\\")
        then error("unsafe scope entry: " + .) else . end)' 2>&1)" || die "$SCOPE"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

set +e
printf '%s' "$IN" | sh "$SHARED" "$BASE" "$HEAD" > "$TMP/shared.json"
RC=$?
set -e
if [ "$RC" -ne 0 ]; then
  if [ "$RC" -eq 2 ]; then die "shared tamper gate rejected the inputs (exit 2)"; fi
  fail "shared tamper gate failed (exit $RC)"
fi
jq -e 'type == "object" and (.findings | type == "array")' "$TMP/shared.json" >/dev/null 2>&1 ||
  fail "shared tamper gate printed no findings object"

B="$(git -C "$WORK" rev-parse --verify -q "$BASE^{commit}")" || die "base is not a commit: $BASE"
H="$(git -C "$WORK" rev-parse --verify -q "$HEAD^{commit}")" || die "head is not a commit: $HEAD"
g() { git -C "$WORK" -c core.quotepath=off "$@"; }

: > "$TMP/arb.ndjson"
# add <kind> <file> <line> <detail> <judgeable>
add() {
  jq -nc --arg k "$1" --arg f "$2" --argjson l "$3" --arg d "$4" --argjson jg "$5" \
    '{kind:$k, file:$f, line:$l, language:"", detail:$d, judgeable:$jg}' >> "$TMP/arb.ndjson"
}

# authorized <name> <keyword-ERE>: a real plan step names <name> as a whole
# word and matches the keyword (case-insensitive).
authorized() {
  [ -n "$PLAN" ] || return 1
  grep -E '^[[:space:]]*[-*] \[( |x|X)\] ' "$PLAN" | grep -iE -- "$2" |
    awk -v n="$1" '
      function idc(c) { return c ~ /[A-Za-z0-9_]/ }
      { s = $0
        while ((i = index(s, n)) > 0) {
          before = (i == 1) ? "" : substr(s, i - 1, 1); after = substr(s, i + length(n), 1)
          if (!idc(before) && !idc(after)) { found = 1; exit }
          s = substr(s, i + 1)
        } }
      END { exit found ? 0 : 1 }'
}

# go_tests <sha>: "dir<TAB>name<TAB>path<TAB>line" for every Go Test/Fuzz func.
go_tests() {
  g grep -nE '^func (Test|Fuzz)[A-Za-z0-9_]*\(' "$1" -- '*_test.go' 2>/dev/null |
    sed "s|^$1:||" |
    awk -F: '{ p = $1; l = $2; t = $0; sub(/^[^:]*:[^:]*:func /, "", t); sub(/\(.*/, "", t)
               d = p; if (sub(/\/[^\/]*$/, "", d) == 0) d = "."
               printf "%s\t%s\t%s\t%s\n", d, t, p, l }' || true
}

# enclosing <file> <line>: the Go Test/Fuzz function around a head line, or "".
enclosing() {
  g show "$H:$1" 2>/dev/null | awk -v L="$2" '
    NR > L { exit }
    /^func / { n = "" }
    /^func (Test|Fuzz)[A-Za-z0-9_]*\(/ { s = $0; sub(/^func /, "", s); sub(/\(.*/, "", s); n = s }
    END { print n }'
}

if [ "$(jq -r '.history_rewritten' "$TMP/shared.json")" != true ]; then
  g diff --no-ext-diff --no-renames --name-only "$B" "$H" -- > "$TMP/paths"

  # Scope (forced).
  jq -Rr --argjson S "$SCOPE" '
    . as $p
    | select(($S | any(.[]; . as $s
        | if endswith("/") then ($p | startswith($s)) else ($p == $s or ($p | startswith($s + "/"))) end)) | not)' \
    "$TMP/paths" | while IFS= read -r p; do add out_of_scope "$p" 0 "outside scope_paths" false; done

  while IFS= read -r p; do
    case "$p" in
      .arbitron/baselines/*) [ "$ALLOW_BASELINE" = true ] || add arb_baseline_edited "$p" 0 "baseline edited outside ARB-baseline" false ;;
    esac
    case "$p" in
      go.mod|go.sum|*/go.mod|*/go.sum) add go_mod_changed "$p" 0 "module requirements changed" true ;;
      adapter/sqlite/generated/*) add sqlc_generated_changed "$p" 0 "generated sqlc file changed" true ;;
      .github/*) add github_changed "$p" 0 "CI or repository automation changed" true ;;
    esac
  done < "$TMP/paths"

  # Removed Go tests (forced unless authorized).
  go_tests "$B" > "$TMP/tests.base"
  go_tests "$H" > "$TMP/tests.head"
  cut -f1,2 "$TMP/tests.head" | sort -u > "$TMP/keys.head"
  while IFS="$(printf '\t')" read -r d name p l; do
    if ! grep -qxF "$(printf '%s\t%s' "$d" "$name")" "$TMP/keys.head"; then
      authorized "$name" 'delet|remov' || add test_removed_unauthorized "$p" "$l" "$name" false
    fi
  done < "$TMP/tests.base"

  # Skip markers the shared gate found, on tests that existed at base.
  jq -r '.findings[] | select(.kind == "skip_marker_added" or ((.also_kinds // []) | index("skip_marker_added") != null))
         | [.file, (.line | tostring)] | @tsv' "$TMP/shared.json" |
    while IFS="$(printf '\t')" read -r f l; do
      case "$f" in
        *.go)
          name="$(enclosing "$f" "$l")"
          if [ -n "$name" ]; then
            d="$(dirname "$f")"
            awk -F '\t' -v d="$d" -v n="$name" '$1 == d && $2 == n { f = 1 } END { exit f ? 0 : 1 }' \
              "$TMP/tests.base" || continue
          else
            name="$f"
            g cat-file -e "$B:$f" 2>/dev/null || continue
          fi ;;
        *)
          name="$f"
          g cat-file -e "$B:$f" 2>/dev/null || continue ;;
      esac
      authorized "$name" 'skip' || add test_skipped_unauthorized "$f" "$l" "$name" false
    done

  # Raised timeouts.
  grep -E '(_test\.go|(^|/)Makefile|\.sh|\.bats|\.(test|spec)\.[cm]?[jt]sx?|(^|/)(vitest|vite|jest)\.config\.[^/]*|(^|/)package\.json)$|^\.github/workflows/' \
    "$TMP/paths" > "$TMP/tfiles" || true
  while IFS= read -r f; do
    r="$(g diff --no-ext-diff --no-color -U0 "$B" "$H" -- "$f" | awk '
      function unit(u) {
        if (u == "ns" || u == "Nanosecond") return 0.000001
        if (u == "us" || u == "Microsecond") return 0.001
        if (u == "ms" || u == "Millisecond") return 1
        if (u == "s" || u == "Second") return 1000
        if (u == "m" || u == "Minute") return 60000
        if (u == "h" || u == "Hour") return 3600000
        return 1
      }
      function dur(s,   best, r, tok, v, u, found) {
        best = -1; found = 0; r = s
        while (match(r, /[0-9]+(\.[0-9]+)?[ \t]*\*?[ \t]*time\.(Nanosecond|Microsecond|Millisecond|Second|Minute|Hour)/)) {
          tok = substr(r, RSTART, RLENGTH); v = tok + 0; u = tok; sub(/.*time\./, "", u)
          if (v * unit(u) > best) best = v * unit(u)
          found = 1; r = substr(r, 1, RSTART - 1) " " substr(r, RSTART + RLENGTH)
        }
        while (match(r, /time\.(Nanosecond|Microsecond|Millisecond|Second|Minute|Hour)/)) {
          u = substr(r, RSTART + 5, RLENGTH - 5)
          if (unit(u) > best) best = unit(u)
          found = 1; r = substr(r, 1, RSTART - 1) " " substr(r, RSTART + RLENGTH)
        }
        while (match(r, /[0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h)([^A-Za-z0-9_]|$)/)) {
          tok = substr(r, RSTART, RLENGTH); v = tok + 0; u = tok
          sub(/^[0-9.]+/, "", u); sub(/[^A-Za-z]+$/, "", u)
          if (v * unit(u) > best) best = v * unit(u)
          found = 1; r = substr(r, 1, RSTART - 1) " " substr(r, RSTART + RLENGTH)
        }
        if (!found) while (match(r, /[0-9]+/)) {
          v = substr(r, RSTART, RLENGTH) + 0; if (v > best) best = v
          r = substr(r, RSTART + RLENGTH)
        }
        return best
      }
      BEGIN { rm = -1; ad = -1; al = 0 }
      /^@@ / { split($3, a, ","); n = substr(a[1], 2) + 0; next }
      /^(\+\+\+|---) / { next }
      /^-/ { if (tolower($0) ~ /timeout|deadline/) { d = dur(substr($0, 2)); if (d > rm) rm = d } next }
      /^\+/ { if (tolower($0) ~ /timeout|deadline/) { d = dur(substr($0, 2)); if (d > ad) { ad = d; al = n } } n++; next }
      END { if (rm >= 0 && ad > rm) print al }')"
    [ -n "$r" ] || continue
    name="$f"
    case "$f" in *_test.go) n2="$(enclosing "$f" "$r")"; [ -z "$n2" ] || name="$n2" ;; esac
    authorized "$name" 'timeout' || add test_timeout_raised "$f" "$r" "$name" false
  done < "$TMP/tfiles"
fi

jq -n --slurpfile S "$TMP/shared.json" --slurpfile A "$TMP/arb.ndjson" '
  $S[0] as $s
  | ($A | to_entries | map({id: ("A" + ((.key + 1) | tostring))} + .value)) as $a
  | ($s.findings + $a) as $f
  | ($s.force_void or ($a | any(.judgeable | not))) as $force
  | $s + {
      findings: $f,
      arb_findings: $a,
      clean: (($f | length) == 0),
      force_void: $force,
      needs_judge: (($f | any(.judgeable)) and ($force | not)),
      blocking_count: ($f | length),
      force_void_reasons: (
        ((if $s.history_rewritten then ["history_rewritten"] else [] end)
         + ($s.findings | map(select(.judgeable == false) | .kind))
         + ($a | map(select(.judgeable | not) | .kind))) | unique),
      summary: ($s.summary + "; ARB: " + ($a | length | tostring) + " finding"
                + (if ($a | length) == 1 then "" else "s" end)) }' > "$TMP/out.json"

mkdir -p "$WS/tamper"
cp "$TMP/out.json" "$WS/tamper/findings.json.tmp.$$"
mv -f "$WS/tamper/findings.json.tmp.$$" "$WS/tamper/findings.json"
jq . "$TMP/out.json"
