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
#   --slice-key <key>    the slice object; it only NAMES the approved plan by
#                        plan_sha256. Scope and authorizations come from the
#                        record slice-check.sh wrote under the trusted root
#                        (trust.sh arb_load_plan): a pass for this run and
#                        base, whose copy still hashes to its name. No such
#                        record: exit 2.
#   --shared-gate <path|@target>  the shared tamper gate, else
#                        $ARB_SHARED_TAMPER_GATE (node env), else
#                        <trusted root>/bin/tamper-gate.sh. Never read from
#                        stdin. A path must resolve (symlinks followed) under
#                        the trusted root; @target takes
#                        samples/_lib/tamper-gate.sh at the target branch,
#                        fetched from repo_url. A private copy is what runs.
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
# plus arb_findings, force_void_reasons, plan_bound (always true: no
# approved record is an error) and plan_sha256. The same object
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
#   test_timeout_raised         a timeout/deadline value raised, per test
#                               (or, outside any test, per file): every
#                               duration on a timeout/deadline line of the
#                               test at base and at head, both sorted from
#                               largest, compared pairwise; an extra value at
#                               head (a timeout added to an existing test or
#                               an existing file's settings) counts as a
#                               raise. A test or file new at head is exempt.
#                               Test files, Makefiles, shell and bats, CI
#                               workflows and test configs.
# Each finding's detail is the test's KEY: <dir>:<TestName> for Go (dir "."
# at the root), <file>:<title> for JS/TS and bats, else the file.
#
# AUTHORIZATION. Only a real step line of the APPROVED plan, of exactly this
# form, authorizes one of the last three:
#   - [ ] ARB-ALLOW <delete-test|skip-test|raise-timeout> <key>
# ("- [x]" too; "- [n/a]" never). The key must equal the finding's key
# exactly: a file authorizes only findings keyed by the file (no enclosing
# test). Prose, prohibitions and other forms authorize nothing. The plan read
# is the recorded copy, never the plan file.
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
SHARED_GIVEN=""
FDIR=""
while [ $# -gt 0 ]; do
  case "$1" in
    --allow-baseline-edit) ALLOW_BASELINE=true ;;
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    --shared-gate) [ $# -ge 2 ] || die "--shared-gate needs a path"; SHARED="$2"; SHARED_GIVEN=1; shift ;;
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

if [ -z "$SHARED" ] && [ -z "$SHARED_GIVEN" ] && [ -f "$TR/bin/tamper-gate.sh" ]; then SHARED="$TR/bin/tamper-gate.sh"; fi
[ -n "$SHARED" ] || die "no shared gate: give --shared-gate <path|@target>, ARB_SHARED_TAMPER_GATE or install <trusted root>/bin/tamper-gate.sh"

[ -n "$FDIR" ] || FDIR="$WS/tamper"
case "$FDIR" in /*) ;; *) die "--findings-dir must be absolute: $FDIR" ;; esac

SLICE="$(arb_getpath "$IN" "$SLICE_KEY")"
printf '%s' "$SLICE" | jq -e 'type == "object"' >/dev/null 2>&1 || die "no slice output object at '$SLICE_KEY'"

TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

arb_sync || fail "$ARB_ERR"
arb_shared_gate "$SHARED" "$TMP" || die "$ARB_ERR"
# The approved plan: the recorded copy and its verdict (trust.sh).
arb_load_plan "$SLICE" "$TMP" || die "$ARB_ERR"
SCOPE="$(jq -c '
  if has("scope_paths") | not then error("the slice has no scope_paths")
  else .scope_paths end
  | if type == "string" then [splits("[,\n]") | gsub("^\\s+|\\s+$"; "") | select(. != "")]
    elif type == "array" then (if all(.[]; type == "string") then . else error("scope_paths entries must be strings") end)
    else error("scope_paths must be an array or a string") end
  | map(ltrimstr("./"))
  | if length == 0 then error("scope_paths is empty") else . end
  | map(if . == "" or . == "." or startswith("/") or test("(^|/)\\.\\.(/|$)") or test("\\\\")
        then error("unsafe scope entry: " + .) else . end)' "$TMP/plan.json" 2>&1)" || die "$SCOPE"
# A test_defect plan (decision 0066) may change only the one test file
# slice-check bound from the base: that file is the whole scope.
DEFECT=false
if jq -e '.test_defect == true' "$TMP/plan.json" >/dev/null 2>&1; then
  DEFECT=true
  SCOPE="$(jq -c 'if (.test_file | type) == "string" and .test_file != "" then [.test_file]
                  else error("the test_defect record names no test_file") end' "$TMP/plan.json" 2>&1)" || die "$SCOPE"
fi

B="$(tg rev-parse --verify -q "${BASE_ARG:-$INIT_BASE}^{commit}")" || die "base is not a commit: ${BASE_ARG:-$INIT_BASE}"
H="$(tg rev-parse --verify -q "${HEAD_ARG:-$ARB_HEAD}^{commit}")" || die "head is not a commit: ${HEAD_ARG:-$ARB_HEAD}"
g() { tg "$@"; }

mkdir -p "$TMP/shared-ws"
set +e
jq -nc --arg w "$TREPO" --arg ws "$TMP/shared-ws" '{work_dir:$w, workspace:$ws}' |
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null sh "$TMP/shared-gate.sh" "$B" "$H" > "$TMP/shared.json"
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

# authorized <action> <key>: an ARB-ALLOW step of the approved plan copy for
# exactly this action and key.
authorized() {
  awk -v a="$1" -v k="$2" '
    match($0, /^[ \t]*[-*] \[( |x|X)\] ARB-ALLOW[ \t]+/) {
      rest = substr($0, RLENGTH + 1); sub(/[ \t\r]+$/, "", rest)
      sp = index(rest, " "); if (sp == 0) next
      act = substr(rest, 1, sp - 1); key = substr(rest, sp + 1); sub(/^[ \t]+/, "", key)
      if (act == a && key == k) { f = 1; exit }
    }
    END { exit f ? 0 : 1 }' "$TMP/plan.md"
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

# tscan <sha> <file>: "T<TAB>key" for each test in the file and
# "V<TAB>key<TAB>ms<TAB>line" for each duration on a timeout/deadline line,
# keyed by the enclosing test (<dir>:<Test> for Go, <file>:<title> for
# JS/TS and bats), else by the file.
tscan() {
  case "$2" in *_test.go) _m=go ;; *) if is_titled "$2"; then _m=titled; else _m=other; fi ;; esac
  g show "$1:$2" 2>/dev/null | awk -v f="$2" -v d="$(dirof "$2")" -v mode="$_m" -v q="'" '
    function unit(u) {
      if (u == "ns" || u == "Nanosecond") return 0.000001
      if (u == "us" || u == "Microsecond") return 0.001
      if (u == "ms" || u == "Millisecond") return 1
      if (u == "s" || u == "Second") return 1000
      if (u == "m" || u == "Minute") return 60000
      if (u == "h" || u == "Hour") return 3600000
      return 1
    }
    function vals(s, key,   r, tok, v, u, found) {
      found = 0; r = s
      while (match(r, /[0-9]+(\.[0-9]+)?[ \t]*\*?[ \t]*time\.(Nanosecond|Microsecond|Millisecond|Second|Minute|Hour)/)) {
        tok = substr(r, RSTART, RLENGTH); v = tok + 0; u = tok; sub(/.*time\./, "", u)
        printf "V\t%s\t%s\t%d\n", key, v * unit(u), NR
        found = 1; r = substr(r, 1, RSTART - 1) " " substr(r, RSTART + RLENGTH)
      }
      while (match(r, /time\.(Nanosecond|Microsecond|Millisecond|Second|Minute|Hour)/)) {
        u = substr(r, RSTART + 5, RLENGTH - 5)
        printf "V\t%s\t%s\t%d\n", key, unit(u), NR
        found = 1; r = substr(r, 1, RSTART - 1) " " substr(r, RSTART + RLENGTH)
      }
      while (match(r, /[0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h)([^A-Za-z0-9_]|$)/)) {
        tok = substr(r, RSTART, RLENGTH); v = tok + 0; u = tok
        sub(/^[0-9.]+/, "", u); sub(/[^A-Za-z]+$/, "", u)
        printf "V\t%s\t%s\t%d\n", key, v * unit(u), NR
        found = 1; r = substr(r, 1, RSTART - 1) " " substr(r, RSTART + RLENGTH)
      }
      if (!found) while (match(r, /[0-9]+/)) {
        printf "V\t%s\t%s\t%d\n", key, substr(r, RSTART, RLENGTH) + 0, NR
        r = substr(r, RSTART + RLENGTH)
      }
    }
    BEGIN { cur = ""; re = "(^|[^A-Za-z0-9_$.])(it|test)(\\.[A-Za-z]+)?[ \t]*\\([ \t]*[\"`" q "]" }
    mode == "go" && /^func / { cur = "" }
    mode == "go" && /^func (Test|Fuzz)[A-Za-z0-9_]*\(/ { s = $0; sub(/^func /, "", s); sub(/\(.*/, "", s); cur = d ":" s; print "T\t" cur }
    mode == "titled" && /^@test[ \t]/ {
      s = $0; sub(/^@test[ \t]+/, "", s); c = substr(s, 1, 1); s = substr(s, 2)
      e = index(s, c); if (e > 0) { cur = f ":" substr(s, 1, e - 1); print "T\t" cur }
    }
    mode == "titled" && !/^@test[ \t]/ {
      s = $0
      while (match(s, re)) {
        c = substr(s, RSTART + RLENGTH - 1, 1); r = substr(s, RSTART + RLENGTH)
        e = index(r, c); if (e > 0) { cur = f ":" substr(r, 1, e - 1); print "T\t" cur }
        s = r
      }
    }
    tolower($0) ~ /timeout|deadline/ { vals($0, (cur == "" ? f : cur)) }
    mode == "titled" && f ~ /\.bats$/ && /^}/ { cur = "" }' || true
}

if [ "$(jq -r '.history_rewritten' "$TMP/shared.json")" != true ]; then
  arb_names "$TMP/paths" --no-ext-diff --no-textconv --no-renames "$B" "$H" -- || die "$ARB_ERR"
  # A test-defect plan's scope covers every outgoing commit, not only the net
  # diff: a production edit made and reverted is still pushed.
  if [ "$DEFECT" = true ]; then
    # Byte-oriented, as finalize-pr.sh --docs: git's status is checked, a
    # name holding a control character is refused (a newline would split it
    # into an allowed name), and no step drops a name that is not UTF-8.
    tg log -z --format= --name-only --no-renames -m "$B..$H" -- > "$TMP/hist.z" 2>/dev/null ||
      die "cannot list the outgoing commits' paths"
    if [ "$(tr -d '\000' < "$TMP/hist.z" | LC_ALL=C tr -cd '[:cntrl:]' | wc -c)" -ne 0 ]; then
      die "an outgoing commit touches a path holding a control character"
    fi
    { tr '\000' '\n' < "$TMP/hist.z"; cat "$TMP/paths"; } | LC_ALL=C grep -a . | LC_ALL=C sort -u > "$TMP/paths.all"
    mv "$TMP/paths.all" "$TMP/paths"
  fi

  # Scope (forced).
  # A test-defect scope is one file, matched exactly: a path beneath its name
  # (pkg/a_test.go/x.go) is out of scope.
  jq -Rr --argjson S "$SCOPE" --argjson exact "$DEFECT" '
    . as $p
    | select(($S | any(.[]; . as $s
        | if $exact then $p == $s
          elif endswith("/") then ($p | startswith($s))
          else ($p == $s or ($p | startswith($s + "/"))) end)) | not)' \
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
      authorized delete-test "$f:$title" || add test_removed_unauthorized "$f" "$l" "$f:$title" false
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
      authorized skip-test "$key" || add test_skipped_unauthorized "$f" "$l" "$key" false
    done

  # Raised timeouts: per test (or file), base against head (see above).
  grep -E '(_test\.go|(^|/)Makefile|\.sh|\.bats|\.(test|spec)\.[cm]?[jt]sx?|(^|/)(vitest|vite|jest)\.config\.[^/]*|(^|/)package\.json)$|^\.github/workflows/' \
    "$TMP/paths" > "$TMP/tfiles" || true
  while IFS= read -r f; do
    g cat-file -e "$H:$f" 2>/dev/null || continue
    { tscan "$B" "$f" | sed 's/^/B\t/'; tscan "$H" "$f" | sed 's/^/H\t/'; } |
      awk -F '\t' -v f="$f" -v fileatbase="$(if g cat-file -e "$B:$f" 2>/dev/null; then echo 1; else echo 0; fi)" '
        $2 == "T" { if ($1 == "B") bt[$3] = 1; next }
        $2 == "V" { k = $3
                    if ($1 == "B") { nb[k]++; BV[k, nb[k]] = $4 + 0 }
                    else { if (!(k in nh)) { order[++no] = k }; nh[k]++; HV[k, nh[k]] = $4 + 0; HL[k, nh[k]] = $5 } }
        function sortd(A, k, n,   i, j, t) {
          for (i = 2; i <= n; i++) for (j = i; j > 1 && A[k, j] > A[k, j - 1]; j--) { t = A[k, j]; A[k, j] = A[k, j - 1]; A[k, j - 1] = t }
        }
        END {
          for (o = 1; o <= no; o++) {
            k = order[o]
            if (k == f) { if (!fileatbase) continue }
            else if (!(k in bt)) continue
            n = nh[k]; m = nb[k] + 0
            for (i = 1; i <= n; i++) { HS[k, i] = HV[k, i] }
            sortd(HS, k, n); sortd(BV, k, m)
            for (i = 1; i <= n; i++) {
              if (i > m || HS[k, i] > BV[k, i]) {
                for (x = 1; x <= n; x++) if (HV[k, x] == HS[k, i]) break
                printf "%s\t%s\n", k, HL[k, x]; break
              }
            }
          }
        }' > "$TMP/raised" || true
    while IFS="$(printf '\t')" read -r key r; do
      [ -n "$key" ] || continue
      authorized raise-timeout "$key" || add test_timeout_raised "$f" "$r" "$key" false
    done < "$TMP/raised"
  done < "$TMP/tfiles"
fi

jq -n --slurpfile S "$TMP/shared.json" --slurpfile A "$TMP/arb.ndjson" --arg ps "$PLAN_SHA" '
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
      plan_bound: true,
      plan_sha256: $ps,
      summary: ($s.summary + "; ARB: " + ($a | length | tostring) + " finding"
                + (if ($a | length) == 1 then "" else "s" end)) }' > "$TMP/out.json"

mkdir -p "$FDIR"
cp "$TMP/out.json" "$FDIR/findings.json.tmp.$$"
mv -f "$FDIR/findings.json.tmp.$$" "$FDIR/findings.json"
jq . "$TMP/out.json"
