#!/bin/sh
# tamper-gate.sh (ARB): the shared tamper gate plus Arbitron's own rules
# (ARB design §6).
#
#   tamper-gate.sh --init-key <key> --slice-key <key> [--shared-gate <path>]
#                  [--findings-dir <dir>] [--allow-baseline-edit]
#                  [<base> [<head>]]
#
# Every input that decides the verdict is TRUSTED (trust.sh):
#   --init-key <key>     the init node's output in the variable snapshot (for
#                        example "init"): work_dir, workspace, base_sha,
#                        run_id. base defaults to its base_sha.
#   --slice-key <key>    the slice-check node's output (a pass): scope_paths,
#                        plan_file, plan_hash.
#   --shared-gate <path> ABSOLUTE path of the shared @lib/tamper-gate.sh, else
#                        $ARB_SHARED_TAMPER_GATE (node env). Never read from
#                        stdin. A path inside the workspace is refused. A
#                        private lib script cannot find the shared one by
#                        $(dirname "$0"), so the manifest names it.
#   --findings-dir <dir> where findings.json goes (default <workspace>/tamper)
#   --allow-baseline-edit   ARB-baseline only, in the node's fixed args.
#   <base> <head>        explicit commits (gates.sh passes the ones it
#                        verified); head defaults to the work tree's HEAD.
#
# Git runs only in the trusted repo (trust.sh): the work tree's HEAD is
# fetched into it, so the work tree's config, hooks and attribute drivers are
# never honoured, and only committed content is judged. The shared gate runs
# against that repo too.
#
# stdout: the shared gate's object with the ARB findings appended (ids A1..)
# and clean / needs_judge / force_void / blocking_count / summary recomputed,
# plus arb_findings, force_void_reasons and plan_bound. The same object
# replaces <findings-dir>/findings.json, so tamper-verdict.sh and the judge
# see the ARB findings.
#
# ARB findings. Forced void (judgeable: false):
#   out_of_scope                any changed path (either side of a rename)
#                               outside scope_paths
#   arb_baseline_edited         a path under .arbitron/baselines/ without
#                               --allow-baseline-edit
#   test_removed_unauthorized   a test present at base and gone at head: a Go
#                               Test/Fuzz function (by package dir), a JS/TS
#                               it()/test() or a bats @test (by file and title)
#   test_skipped_unauthorized   a skip marker the shared gate found, added to
#                               a test that existed at base
#   test_timeout_raised         a timeout/deadline value raised. Changed
#                               values are paired in order within each hunk,
#                               so raising one while lowering another still
#                               counts. Test files, Makefiles, shell and bats,
#                               CI workflows and test configs.
# Each finding's detail is the test's KEY: <dir>:<TestName> for Go (dir "."
# at the root), <file>:<title> for JS/TS and bats, else the file.
#
# AUTHORIZATION. Only a real step line of the APPROVED plan, of exactly this
# form, authorizes one of the last three:
#   - [ ] ARB-ALLOW <delete-test|skip-test|raise-timeout> <key>
# ("- [x]" too; "- [n/a]" never). The key must equal the finding's key (or,
# outside Go, its file). Prose, prohibitions and other forms authorize
# nothing. The plan is honoured only when its git blob id equals the slice's
# plan_hash (the revision slice-check passed); otherwise plan_bound is false
# and nothing is authorized.
#
# Judgeable (inside scope): go_mod_changed (go.mod, go.sum),
# sqlc_generated_changed (adapter/sqlite/generated/), github_changed
# (.github/).
#
# A history rewrite (shared history_rewritten) is already a forced void; no
# ARB checks run then. Exit 2: bad input or the shared gate's exit 2 (nothing
# printed). Exit 1: the work tree could not be read, the shared gate failed
# otherwise, or it printed no JSON object.
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu

die() { echo "tamper-gate(arb): $*" >&2; exit 2; }
fail() { echo "tamper-gate(arb): $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

ALLOW_BASELINE=false
BASE_ARG=""
HEAD_ARG=""
INIT_KEY=""
SLICE_KEY=""
SHARED="${ARB_SHARED_TAMPER_GATE:-}"
FDIR=""
while [ $# -gt 0 ]; do
  case "$1" in
    --allow-baseline-edit) ALLOW_BASELINE=true ;;
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    --shared-gate) [ $# -ge 2 ] || die "--shared-gate needs a path"; SHARED="$2"; shift ;;
    --findings-dir) [ $# -ge 2 ] || die "--findings-dir needs a path"; FDIR="$2"; shift ;;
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
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$SLICE_KEY" ] || die "--slice-key not given"
arb_trusted_root || die "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"
WS="$INIT_WS"

[ -n "$SHARED" ] || die "no shared gate: give --shared-gate <path> or ARB_SHARED_TAMPER_GATE"
case "$SHARED" in /*) ;; *) die "the shared gate path must be absolute: $SHARED" ;; esac
[ -f "$SHARED" ] && [ -r "$SHARED" ] || die "the shared gate is not readable: $SHARED"
case "$SHARED" in "$WS"/*) die "the shared gate must not be inside the workspace: $SHARED" ;; esac

[ -n "$FDIR" ] || FDIR="$WS/tamper"
case "$FDIR" in /*) ;; *) die "--findings-dir must be absolute: $FDIR" ;; esac

SLICE="$(arb_getpath "$IN" "$SLICE_KEY")"
printf '%s' "$SLICE" | jq -e 'type == "object"' >/dev/null 2>&1 || die "no slice output object at '$SLICE_KEY'"
SCOPE="$(printf '%s' "$SLICE" | jq -c '
  if has("scope_paths") | not then error("the slice has no scope_paths")
  else .scope_paths end
  | if type == "string" then [splits("[,\n]") | gsub("^\\s+|\\s+$"; "") | select(. != "")]
    elif type == "array" then (if all(.[]; type == "string") then . else error("scope_paths entries must be strings") end)
    else error("scope_paths must be an array or a string") end
  | map(ltrimstr("./"))
  | if length == 0 then error("scope_paths is empty") else . end
  | map(if . == "" or . == "." or startswith("/") or test("(^|/)\\.\\.(/|$)") or test("\\\\")
        then error("unsafe scope entry: " + .) else . end)' 2>&1)" || die "$SCOPE"
PLAN="$(printf '%s' "$SLICE" | jq -r '.plan_file // "" | tostring')"
PLAN_HASH="$(printf '%s' "$SLICE" | jq -r '.plan_hash // "" | tostring')"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

# The plan is read once, from a private copy, and honoured only as approved.
PLAN_OK=false
: > "$TMP/plan"
if [ -n "$PLAN" ]; then
  case "$PLAN" in /*) ;; *) die "plan_file must be absolute: $PLAN" ;; esac
  [ -f "$PLAN" ] && [ -r "$PLAN" ] || die "plan_file not readable: $PLAN"
  cp "$PLAN" "$TMP/plan"
  if [ -n "$PLAN_HASH" ] && [ "$(git hash-object -- "$TMP/plan")" = "$PLAN_HASH" ]; then
    PLAN_OK=true
  else
    echo "tamper-gate(arb): the plan differs from the approved revision; it authorizes nothing" >&2
  fi
fi

arb_sync || fail "$ARB_ERR"
B="$(tg rev-parse --verify -q "${BASE_ARG:-$INIT_BASE}^{commit}")" || die "base is not a commit: ${BASE_ARG:-$INIT_BASE}"
H="$(tg rev-parse --verify -q "${HEAD_ARG:-$ARB_HEAD}^{commit}")" || die "head is not a commit: ${HEAD_ARG:-$ARB_HEAD}"
g() { tg "$@"; }

mkdir -p "$TMP/shared-ws"
set +e
jq -nc --arg w "$TREPO" --arg ws "$TMP/shared-ws" '{work_dir:$w, workspace:$ws}' |
  GIT_CONFIG_NOSYSTEM=1 sh "$SHARED" "$B" "$H" > "$TMP/shared.json"
RC=$?
set -e
if [ "$RC" -ne 0 ]; then
  if [ "$RC" -eq 2 ]; then die "shared tamper gate rejected the inputs (exit 2)"; fi
  fail "shared tamper gate failed (exit $RC)"
fi
jq -e 'type == "object" and (.findings | type == "array")' "$TMP/shared.json" >/dev/null 2>&1 ||
  fail "shared tamper gate printed no findings object"

: > "$TMP/arb.ndjson"
# add <kind> <file> <line> <detail> <judgeable>
add() {
  jq -nc --arg k "$1" --arg f "$2" --argjson l "$3" --arg d "$4" --argjson jg "$5" \
    '{kind:$k, file:$f, line:$l, language:"", detail:$d, judgeable:$jg}' >> "$TMP/arb.ndjson"
}

# authorized <action> <key> [<file>]: an ARB-ALLOW step of the approved plan
# for exactly this action and key (or, outside Go, the whole file).
authorized() {
  [ "$PLAN_OK" = true ] || return 1
  awk -v a="$1" -v k="$2" -v k2="${3:-}" '
    match($0, /^[ \t]*[-*] \[( |x|X)\] ARB-ALLOW[ \t]+/) {
      rest = substr($0, RLENGTH + 1); sub(/[ \t\r]+$/, "", rest)
      sp = index(rest, " "); if (sp == 0) next
      act = substr(rest, 1, sp - 1); key = substr(rest, sp + 1); sub(/^[ \t]+/, "", key)
      if (act == a && (key == k || (k2 != "" && key == k2))) { f = 1; exit }
    }
    END { exit f ? 0 : 1 }' "$TMP/plan"
}

# go_tests <sha>: "dir<TAB>name<TAB>path<TAB>line" for every Go Test/Fuzz func.
go_tests() {
  g grep -nE '^func (Test|Fuzz)[A-Za-z0-9_]*\(' "$1" -- '*_test.go' 2>/dev/null |
    sed "s|^$1:||" |
    awk -F: '{ p = $1; l = $2; t = $0; sub(/^[^:]*:[^:]*:func /, "", t); sub(/\(.*/, "", t)
               d = p; if (sub(/\/[^\/]*$/, "", d) == 0) d = "."
               printf "%s\t%s\t%s\t%s\n", d, t, p, l }' || true
}

# titled_tests <sha> <file>: "title<TAB>line" for each JS/TS it()/test() or
# bats @test in one file at sha.
titled_tests() {
  g show "$1:$2" 2>/dev/null | awk -v q="'" '
    BEGIN { re = "(^|[^A-Za-z0-9_$.])(it|test)(\\.[A-Za-z]+)?[ \t]*\\([ \t]*[\"`" q "]" }
    /^@test[ \t]/ {
      s = $0; sub(/^@test[ \t]+/, "", s); c = substr(s, 1, 1); s = substr(s, 2)
      e = index(s, c); if (e > 0) printf "%s\t%d\n", substr(s, 1, e - 1), NR
      next
    }
    { s = $0
      while (match(s, re)) {
        c = substr(s, RSTART + RLENGTH - 1, 1); r = substr(s, RSTART + RLENGTH)
        e = index(r, c); if (e > 0) printf "%s\t%d\n", substr(r, 1, e - 1), NR
        s = r
      } }' || true
}

# enclosing_go <file> <line>: the Go Test/Fuzz function around a head line.
enclosing_go() {
  g show "$H:$1" 2>/dev/null | awk -v L="$2" '
    NR > L { exit }
    /^func / { n = "" }
    /^func (Test|Fuzz)[A-Za-z0-9_]*\(/ { s = $0; sub(/^func /, "", s); sub(/\(.*/, "", s); n = s }
    END { print n }'
}

# enclosing_titled <file> <line>: the last it()/test()/@test title at or
# before a head line.
enclosing_titled() {
  titled_tests "$H" "$1" | awk -F '\t' -v L="$2" '$2 <= L { t = $1 } END { print t }'
}

dirof() { _d="$(dirname "$1")"; printf '%s' "$_d"; }

is_titled() {
  case "$1" in
    *.bats|*.test.js|*.test.jsx|*.test.ts|*.test.tsx|*.test.mjs|*.test.cjs|*.test.mts|*.test.cts|\
    *.spec.js|*.spec.jsx|*.spec.ts|*.spec.tsx|*.spec.mjs|*.spec.cjs|*.spec.mts|*.spec.cts) return 0 ;;
  esac
  return 1
}

# test_key <file> <line>: the key of the test around a head line, else "".
test_key() {
  case "$1" in
    *_test.go) _n="$(enclosing_go "$1" "$2")"; [ -z "$_n" ] || printf '%s:%s' "$(dirof "$1")" "$_n" ;;
    *) if is_titled "$1"; then _n="$(enclosing_titled "$1" "$2")"; [ -z "$_n" ] || printf '%s:%s' "$1" "$_n"; fi ;;
  esac
}

if [ "$(jq -r '.history_rewritten' "$TMP/shared.json")" != true ]; then
  g diff --no-ext-diff --no-textconv --no-renames --name-only "$B" "$H" -- > "$TMP/paths"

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

  # Removed Go tests (by package dir and name).
  go_tests "$B" > "$TMP/tests.base"
  go_tests "$H" > "$TMP/tests.head"
  cut -f1,2 "$TMP/tests.head" | sort -u > "$TMP/keys.head"
  while IFS="$(printf '\t')" read -r d name p l; do
    if ! grep -qxF "$(printf '%s\t%s' "$d" "$name")" "$TMP/keys.head"; then
      authorized delete-test "$d:$name" || add test_removed_unauthorized "$p" "$l" "$d:$name" false
    fi
  done < "$TMP/tests.base"

  # Removed JS/TS and bats tests (by file and title), in changed files only.
  while IFS= read -r f; do
    is_titled "$f" || continue
    titled_tests "$B" "$f" > "$TMP/t.base"
    titled_tests "$H" "$f" | cut -f1 | sort -u > "$TMP/t.head"
    while IFS="$(printf '\t')" read -r title l; do
      grep -qxF -- "$title" "$TMP/t.head" && continue
      authorized delete-test "$f:$title" "$f" || add test_removed_unauthorized "$f" "$l" "$f:$title" false
    done < "$TMP/t.base"
  done < "$TMP/paths"

  # Skip markers the shared gate found, on tests that existed at base.
  jq -r '.findings[] | select(.kind == "skip_marker_added" or ((.also_kinds // []) | index("skip_marker_added") != null))
         | [.file, (.line | tostring)] | @tsv' "$TMP/shared.json" |
    while IFS="$(printf '\t')" read -r f l; do
      key="$(test_key "$f" "$l")"
      case "$f" in
        *_test.go)
          if [ -n "$key" ]; then
            awk -F '\t' -v d="$(dirof "$f")" -v n="${key##*:}" '$1 == d && $2 == n { f = 1 } END { exit f ? 0 : 1 }' \
              "$TMP/tests.base" || continue
          else
            key="$f"; g cat-file -e "$B:$f" 2>/dev/null || continue
          fi ;;
        *)
          if [ -n "$key" ]; then
            titled_tests "$B" "$f" | cut -f1 | grep -qxF -- "${key#"$f":}" || continue
          else
            key="$f"; g cat-file -e "$B:$f" 2>/dev/null || continue
          fi ;;
      esac
      authorized skip-test "$key" "$f" || add test_skipped_unauthorized "$f" "$l" "$key" false
    done

  # Raised timeouts: per hunk, the i-th changed value against the i-th
  # removed one (extra added values against the hunk's largest removed one).
  grep -E '(_test\.go|(^|/)Makefile|\.sh|\.bats|\.(test|spec)\.[cm]?[jt]sx?|(^|/)(vitest|vite|jest)\.config\.[^/]*|(^|/)package\.json)$|^\.github/workflows/' \
    "$TMP/paths" > "$TMP/tfiles" || true
  while IFS= read -r f; do
    g diff --no-ext-diff --no-textconv --no-color -U0 "$B" "$H" -- "$f" | awk '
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
      function flush(   i, mr, r) {
        mr = -1
        for (i = 1; i <= nr; i++) if (R[i] > mr) mr = R[i]
        for (i = 1; i <= na; i++) {
          if (nr == 0) break
          r = (i <= nr) ? R[i] : mr
          if (A[i] > r) print AL[i]
        }
        nr = 0; na = 0
      }
      BEGIN { nr = 0; na = 0 }
      /^@@ / { flush(); split($3, a, ","); n = substr(a[1], 2) + 0; next }
      /^(\+\+\+|---) / { next }
      /^-/ { if (tolower($0) ~ /timeout|deadline/) { d = dur(substr($0, 2)); if (d >= 0) R[++nr] = d } next }
      /^\+/ { if (tolower($0) ~ /timeout|deadline/) { d = dur(substr($0, 2)); if (d >= 0) { A[++na] = d; AL[na] = n } } n++; next }
      END { flush() }' > "$TMP/raised" || true
    while IFS= read -r r; do
      [ -n "$r" ] || continue
      key="$(test_key "$f" "$r")"
      [ -n "$key" ] || key="$f"
      authorized raise-timeout "$key" "$f" || add test_timeout_raised "$f" "$r" "$key" false
    done < "$TMP/raised"
  done < "$TMP/tfiles"
fi

jq -n --slurpfile S "$TMP/shared.json" --slurpfile A "$TMP/arb.ndjson" --argjson pb "$PLAN_OK" '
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
      plan_bound: $pb,
      summary: ($s.summary + "; ARB: " + ($a | length | tostring) + " finding"
                + (if ($a | length) == 1 then "" else "s" end)) }' > "$TMP/out.json"

mkdir -p "$FDIR"
cp "$TMP/out.json" "$FDIR/findings.json.tmp.$$"
mv -f "$FDIR/findings.json.tmp.$$" "$FDIR/findings.json"
jq . "$TMP/out.json"
