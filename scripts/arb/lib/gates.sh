#!/bin/sh
# gates.sh: the ARB gates (design §6). Runs every deterministic check and emits
# ONE JSON summary; the pass/fail verdict of a pass comes only from here, and a
# failing gate is never waived.
#
#   gates.sh [--only <gate>[,<gate>...]]     check mode (default)
#   gates.sh --record-baseline               record a baseline (ARB-baseline)
#
# CHECK MODE. stdin (one JSON object):
#   work_dir, workspace   absolute paths (required)
#   base_sha              the branch point (required); the diff is base..HEAD
#   tier                  optional; the tier used is the higher of this and
#                         risk.sh's tier for the diff (it never lowers)
#   named_tests           Go test names that must pass (string or array)
#   root_test             the slice's root test(s) (string or array): Wiring
#   baseline_dir          absolute dir of <sha>.json baselines
#                         (default <workspace>/arb/baselines)
#   baseline_ref          optional git ref holding .arbitron/baselines/
#   test_sem_limit        semaphore limit when ARB_TEST_SEM_LIMIT is unset
#   shared_tamper_gate, scope_paths, plan_file   passed to tamper-gate.sh
#
# stdout: {verdict, partial, tier, base_sha, head_sha, runner, gates, failed,
#   new_failures, judge_required, baseline, semaphore, logs_dir,
#   duration_seconds}. gates maps each gate (fixed order below) to
#   {status: pass|fail|skipped, detail}. verdict is pass only when no gate
#   failed and every gate was selected; with --only it is partial or fail.
#   The same object is written to <workspace>/arb/gates/summary.json, and the
#   logs of this run to <workspace>/arb/gates/logs/.
#
# GATES (skipped only when not applicable to the diff, or not selected):
#   build          go build ./... and go vet on the touched packages
#   go-tests       go test -json ./... against the baseline of base_sha: no
#                  new failing test or package, and every named test passes.
#                  A missing baseline is recorded first, at base_sha, in a
#                  temporary worktree.
#   race           go test -race on the touched packages at R2/R3; failures
#                  the baseline also has are not new
#   dashboard      npx tsc --noEmit && npx vitest run, when dashboard/ or the
#                  embedded dist changed (npm ci --offline first when
#                  dashboard/node_modules is missing)
#   embedded-dist  npm run build, then dashboard/dist must equal
#                  adapter/dashboard/dist
#   scripts        shellcheck on changed *.sh, bats on every *_test.bats under
#                  samples/ and tests/arb/, sh on every samples *_test.sh;
#                  when samples/, scripts/ or tests/arb/ changed
#   format         gofmt -l on the changed Go files
#   layering       no domain/ package depends on adapter/ or cmd/ (go list
#                  -deps), when Go files changed
#   sqlc           adapter/sqlite/generated/ changes only in <q>.sql.go for a
#                  changed queries/<q>.sql, plus models.go and db.go when a
#                  migration or query changed
#   secrets        no credential-shaped string on an added line of the diff
#                  or in this run's logs (findings name file:line, never the
#                  text)
#   tamper         tamper-gate.sh (the ARB one, a sibling) in a scratch
#                  workspace: a forced void fails; judgeable findings pass and
#                  set judge_required (the judge may still void)
#   wiring         every root test passed in the go-tests run
# A missing tool or runner is a failure with a detail, never a pass.
#
# WHERE BRANCH CODE RUNS (§9). Everything that builds or runs branch code
# (go, gofmt, npm, npx, shellcheck, bats, sh tests) goes through the runner:
#   ARB_GATE_RUNNER unset   the sibling gate-container.sh (a throwaway
#                           container: no network, no credentials)
#   ARB_GATE_RUNNER=host    on the host (tests and smoke runs only)
#   ARB_GATE_RUNNER=<file>  a /bin/sh script called as <file> <root> <cwd>
#                           <cmd> [args...]
# <root> is the workspace when work_dir is inside it (a worktree's git
# metadata lives in <workspace>/src), else work_dir.
# git, jq and the secret scan run on the host and never execute branch code.
#
# TEST SEMAPHORE. A counting semaphore around each Go suite (baseline, tests,
# race) and the dashboard suite: ARB_TEST_SEM (default /tmp/arb-test.sem) is a
# directory of slot.<n> lock files taken with flock. ARB_TEST_SEM_LIMIT (else
# stdin test_sem_limit; 0 or unset = unlimited, no lock taken),
# ARB_TEST_SEM_TIMEOUT seconds (0 = wait forever; a timeout fails that gate),
# ARB_TEST_SEM_POLL seconds between tries. Waits are reported per suite.
# ARB_GO_TEST_TIMEOUT (default 30m) is go test's -timeout. ARB_BASELINE_OS
# (default linux) is the only OS a baseline is accepted from.
#
# RECORD-BASELINE MODE. stdin: work_dir (required), workspace (optional; the
# runner root when it contains work_dir), baseline_dir (default
# <work_dir>/.arbitron/baselines). Runs the full Go suite at the work tree's
# HEAD (which must be clean apart from .arbitron/baselines/) under the
# semaphore and writes <baseline_dir>/<HEAD>.json. stdout: {sha, path,
# packages, failed_packages, tests, failed_tests, semaphore_wait_seconds}.
# Exit 1 when go test yields no results (nothing is written).
#
# BASELINE FORMAT (version 1):
#   {"version": 1, "sha": "<commit>", "recorded_at": "<UTC ISO 8601>",
#    "os": "linux", "arch": "<uname -m>", "command": "go test -json ...",
#    "packages": {"<import path>": "pass|fail|skip"},
#    "tests": {"<import path>": {"TestX": "pass|fail|skip", "TestX/sub": ...}},
#    "summary": {"packages": n, "failed_packages": n, "tests": n,
#                "failed_tests": n}}
#
# Exit 2: bad input (nothing printed).
set -eu

die() { echo "gates: $*" >&2; exit 2; }
HERE="$(cd "$(dirname "$0")" && pwd)"
ALL_GATES="build go-tests race dashboard embedded-dist scripts format layering sqlc secrets tamper wiring"
START="$(date +%s)"

MODE=check
ONLY=""
while [ $# -gt 0 ]; do
  case "$1" in
    --record-baseline) MODE=record ;;
    --only) [ $# -ge 2 ] || die "--only needs a gate list"; ONLY="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
if [ -n "$ONLY" ]; then
  for g in $(printf '%s' "$ONLY" | tr ',' ' '); do
    case " $ALL_GATES " in *" $g "*) ;; *) die "unknown gate in --only: $g" ;; esac
  done
fi

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }
# getlist <key>: a string or an array of strings, one per line.
getlist() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // [] | if type == "array" then .[] else . end | tostring | select(. != "")'; }

int_or_die() { case "$2" in ''|*[!0-9]*) die "$1 must be a non-negative integer: $2" ;; esac; }

RUNNER="${ARB_GATE_RUNNER:-$HERE/gate-container.sh}"
case "$RUNNER" in
  host) RUNNER_KIND=host ;;
  "$HERE/gate-container.sh") RUNNER_KIND=container ;;
  *) RUNNER_KIND=custom ;;
esac
SEM="${ARB_TEST_SEM:-/tmp/arb-test.sem}"
SEM_LIMIT="${ARB_TEST_SEM_LIMIT:-$(get test_sem_limit)}"
[ -n "$SEM_LIMIT" ] || SEM_LIMIT=0
int_or_die "semaphore limit" "$SEM_LIMIT"
SEM_TIMEOUT="${ARB_TEST_SEM_TIMEOUT:-0}"
int_or_die ARB_TEST_SEM_TIMEOUT "$SEM_TIMEOUT"
SEM_POLL="${ARB_TEST_SEM_POLL:-1}"
GO_TIMEOUT="${ARB_GO_TEST_TIMEOUT:-30m}"
case "$GO_TIMEOUT" in ''|*[!0-9hms]*) die "ARB_GO_TEST_TIMEOUT is not a Go duration: $GO_TIMEOUT" ;; esac
BASELINE_OS="${ARB_BASELINE_OS:-linux}"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

# run_in <root> <cwd> <cmd> [args...]: run branch code through the runner.
# Exit 127: tool missing (host). Exit 126: runner missing.
run_in() {
  _root="$1"; _cwd="$2"; shift 2
  if [ "$RUNNER_KIND" = host ]; then
    command -v "$1" >/dev/null 2>&1 || { echo "gates: $1: command not found" >&2; return 127; }
    (cd "$_cwd" && "$@") 9>&-
  else
    [ -f "$RUNNER" ] || { echo "gates: gate runner not found: $RUNNER" >&2; return 126; }
    sh "$RUNNER" "$_root" "$_cwd" "$@" 9>&-
  fi
}

# why <rc> <errfile>: a one-line reason for a failed command.
why() {
  _last="$(grep -v '^[[:space:]]*$' "$2" 2>/dev/null | tail -n 1 | cut -c1-200)"
  case "$1" in
    127) printf 'tool not found (exit 127)%s' "${_last:+: $_last}" ;;
    126) printf 'runner unavailable (exit 126)%s' "${_last:+: $_last}" ;;
    125) printf 'gate container could not start (exit 125)%s' "${_last:+: $_last}" ;;
    *) printf 'exit %s%s' "$1" "${_last:+: $_last}" ;;
  esac
}

# --- Counting semaphore -----------------------------------------------------
SEM_WAIT=0
SEM_HELD=0
# sem_acquire: 0 acquired (SEM_WAIT set), 1 unusable, 2 timed out.
sem_acquire() {
  SEM_WAIT=0
  [ "$SEM_LIMIT" -gt 0 ] || return 0
  command -v flock >/dev/null 2>&1 || { SEM_ERR="flock not found (needed for ARB_TEST_SEM_LIMIT)"; return 1; }
  mkdir -p "$SEM" 2>/dev/null || true
  [ -d "$SEM" ] && [ -w "$SEM" ] || { SEM_ERR="semaphore directory not writable: $SEM"; return 1; }
  _t0="$(date +%s)"
  while :; do
    _i=1
    while [ "$_i" -le "$SEM_LIMIT" ]; do
      exec 9>>"$SEM/slot.$_i"
      if flock -n 9; then
        SEM_WAIT=$(( $(date +%s) - _t0 )); SEM_HELD=1; return 0
      fi
      exec 9>&-
      _i=$((_i + 1))
    done
    if [ "$SEM_TIMEOUT" -gt 0 ] && [ $(( $(date +%s) - _t0 )) -ge "$SEM_TIMEOUT" ]; then
      SEM_WAIT=$(( $(date +%s) - _t0 )); SEM_ERR="semaphore wait timed out after ${SEM_WAIT}s ($SEM, limit $SEM_LIMIT)"
      return 2
    fi
    sleep "$SEM_POLL"
  done
}
sem_release() { if [ "$SEM_HELD" = 1 ]; then exec 9>&-; SEM_HELD=0; fi; }

# --- Go suites ----------------------------------------------------------------
# go_results <json-log>: {packages, tests} from go test -json output.
go_results() {
  jq -Rn '
    reduce (inputs | fromjson? | select(type == "object" and (.Package | type) == "string"
            and (.Action == "pass" or .Action == "fail" or .Action == "skip"))) as $e
      ({packages: {}, tests: {}};
       if ($e.Test | type) == "string" then .tests[$e.Package][$e.Test] = $e.Action
       else .packages[$e.Package] = $e.Action end)' "$1"
}

# go_suite <root> <cwd> <name> <args...>: go test -json under the semaphore. Writes
# $LOGS/<name>.json and $TMP/<name>.res. Sets SUITE_WAIT and SUITE_ERR.
# Returns 0 with results, 1 without, 2 on a semaphore problem.
go_suite() {
  _r="$1"; _c="$2"; _n="$3"; shift 3
  SUITE_ERR=""
  if sem_acquire; then :; else
    SUITE_WAIT="$SEM_WAIT"; SUITE_ERR="$SEM_ERR"; return 2
  fi
  SUITE_WAIT="$SEM_WAIT"
  _rc=0
  run_in "$_r" "$_c" go test -json -timeout "$GO_TIMEOUT" "$@" > "$LOGS/$_n.json" 2> "$LOGS/$_n.stderr" || _rc=$?
  sem_release
  go_results "$LOGS/$_n.json" > "$TMP/$_n.res"
  if [ "$(jq '(.packages | length) + (.tests | length)' "$TMP/$_n.res")" -eq 0 ]; then
    SUITE_ERR="go test produced no results ($(why "$_rc" "$LOGS/$_n.stderr"))"
    return 1
  fi
  return 0
}

# write_baseline <res> <sha> <out-file>
write_baseline() {
  _os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  jq --arg sha "$2" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg os "$_os" --arg arch "$(uname -m)" \
     --arg cmd "go test -json -timeout $GO_TIMEOUT ./..." '
    {version: 1, sha: $sha, recorded_at: $at, os: $os, arch: $arch, command: $cmd,
     packages, tests,
     summary: {packages: (.packages | length),
               failed_packages: ([.packages[] | select(. == "fail")] | length),
               tests: ([.tests[][]] | length),
               failed_tests: ([.tests[][] | select(. == "fail")] | length)}}' "$1" > "$3.tmp.$$"
  mv -f "$3.tmp.$$" "$3"
}

# =========================================================================
# Record-baseline mode
# =========================================================================
if [ "$MODE" = record ]; then
  WORK="$(get work_dir)"
  [ -n "$WORK" ] || die "work_dir not set"
  case "$WORK" in /*) ;; *) die "work_dir must be absolute: $WORK" ;; esac
  git -C "$WORK" rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "not a git worktree: $WORK"
  BL_DIR="$(get baseline_dir)"
  [ -n "$BL_DIR" ] || BL_DIR="$WORK/.arbitron/baselines"
  case "$BL_DIR" in /*) ;; *) die "baseline_dir must be absolute: $BL_DIR" ;; esac
  [ -z "$(git -C "$WORK" status --porcelain -- . ':(exclude).arbitron/baselines')" ] ||
    die "work tree is not clean: a baseline must measure a commit"
  SHA="$(git -C "$WORK" rev-parse HEAD)"
  # The runner mounts ROOT: the workspace when the work tree is inside it, so
  # a worktree's git metadata (in <workspace>/src) is reachable.
  ROOT="$WORK"
  RWS="$(get workspace)"
  if [ -n "$RWS" ]; then
    case "$RWS" in /*) ;; *) die "workspace must be absolute: $RWS" ;; esac
    case "$WORK/" in "${RWS%/}"/*) ROOT="${RWS%/}" ;; esac
  fi
  LOGS="$TMP/logs"
  mkdir -p "$LOGS"
  set +e
  go_suite "$ROOT" "$WORK" baseline ./...
  rc=$?
  set -e
  [ "$rc" -eq 0 ] || { echo "gates: $SUITE_ERR" >&2; exit 1; }
  mkdir -p "$BL_DIR"
  write_baseline "$TMP/baseline.res" "$SHA" "$BL_DIR/$SHA.json"
  jq --arg p "$BL_DIR/$SHA.json" --argjson w "$SUITE_WAIT" \
    '{sha, path: $p, packages: .summary.packages, failed_packages: .summary.failed_packages,
      tests: .summary.tests, failed_tests: .summary.failed_tests, semaphore_wait_seconds: $w}' "$BL_DIR/$SHA.json"
  exit 0
fi

# =========================================================================
# Check mode
# =========================================================================
WORK="$(get work_dir)"
WS="$(get workspace)"
BASE="$(get base_sha)"
[ -n "$WORK" ] || die "work_dir not set"
[ -n "$WS" ] || die "workspace not set"
[ -n "$BASE" ] || die "base_sha not set"
case "$WORK" in /*) ;; *) die "work_dir must be absolute: $WORK" ;; esac
case "$WS" in /*) ;; *) die "workspace must be absolute: $WS" ;; esac
git -C "$WORK" rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "not a git worktree: $WORK"
B="$(git -C "$WORK" rev-parse --verify -q "$BASE^{commit}")" || die "base_sha is not a commit: $BASE"
H="$(git -C "$WORK" rev-parse HEAD)"
BL_DIR="$(get baseline_dir)"
[ -n "$BL_DIR" ] || BL_DIR="$WS/arb/baselines"
case "$BL_DIR" in /*) ;; *) die "baseline_dir must be absolute: $BL_DIR" ;; esac
BL_REF="$(get baseline_ref)"
case "$BL_REF" in -*) die "baseline_ref must not begin with '-'" ;; esac
IN_TIER="$(get tier)"
case "$IN_TIER" in ''|R1|R2|R3) ;; *) die "tier must be R1, R2 or R3: $IN_TIER" ;; esac
ROOT="$WORK"
case "$WORK/" in "${WS%/}"/*) ROOT="${WS%/}" ;; esac

GDIR="$WS/arb/gates"
LOGS="$GDIR/logs"
rm -rf "$LOGS"
mkdir -p "$LOGS"
g() { git -C "$WORK" -c core.quotepath=off "$@"; }

g diff --no-ext-diff --no-renames --name-only "$B" "$H" -- > "$TMP/paths"
g diff --no-ext-diff --no-renames --name-only --diff-filter=d "$B" "$H" -- > "$TMP/paths.head"

jq -Rn '{paths: [inputs]}' "$TMP/paths" | sh "$HERE/risk.sh" > "$TMP/risk.json" || die "risk.sh failed"
TIER="$(jq -r '.tier' "$TMP/risk.json")"
case "$IN_TIER$TIER" in R3*|*R3) TIER=R3 ;; R2*|*R2) TIER=R2 ;; esac

grep -E '\.go$' "$TMP/paths.head" | grep -vE '(^|/)(testdata|vendor)/' > "$TMP/gofiles" || true
awk '{ d = $0; if (sub(/\/[^\/]*$/, "", d) == 0) d = "."; else d = "./" d; print d }' "$TMP/gofiles" | sort -u > "$TMP/pkgs"
GO_CHANGED=false
grep -qE '(\.go|(^|/)go\.(mod|sum))$' "$TMP/paths" && GO_CHANGED=true
DASH_CHANGED=false
grep -qE '^(dashboard/|adapter/dashboard/dist/)' "$TMP/paths" && DASH_CHANGED=true
SCRIPTS_CHANGED=false
grep -qE '^(samples/|scripts/|tests/arb/)' "$TMP/paths" && SCRIPTS_CHANGED=true

: > "$TMP/gates.ndjson"
set_gate() { jq -nc --arg n "$1" --arg s "$2" --arg d "$3" '{name:$n, status:$s, detail:$d}' >> "$TMP/gates.ndjson"; }
selected() { [ -z "$ONLY" ] || case ",$ONLY," in *",$1,"*) return 0 ;; *) return 1 ;; esac; }
# want <gate>: selected; otherwise record it as skipped.
want() { if selected "$1"; then return 0; fi; set_gate "$1" skipped "not selected (--only)"; return 1; }

WAIT_GO=0; WAIT_RACE=0; WAIT_DASH=0; WAIT_BASE=0
echo '[]' > "$TMP/new.json"
JUDGE=false

# --- build ---------------------------------------------------------------
if want build; then
  set +e
  run_in "$ROOT" "$WORK" go build ./... > "$LOGS/build.log" 2>&1
  rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    set_gate build fail "go build ./...: $(why "$rc" "$LOGS/build.log")"
  elif [ -s "$TMP/pkgs" ]; then
    set +e
    # shellcheck disable=SC2046 # one argument per package
    run_in "$ROOT" "$WORK" go vet $(cat "$TMP/pkgs") > "$LOGS/vet.log" 2>&1
    rc=$?
    set -e
    if [ "$rc" -ne 0 ]; then set_gate build fail "go vet: $(why "$rc" "$LOGS/vet.log")"
    else set_gate build pass "go build ./... and go vet on $(wc -l < "$TMP/pkgs" | tr -d ' ') package(s)"; fi
  else
    set_gate build pass "go build ./... (no Go package touched; vet not needed)"
  fi
fi

# --- baseline and head results -----------------------------------------------
NEED_HEAD=false; NEED_BASE=false
selected go-tests && { NEED_HEAD=true; NEED_BASE=true; }
selected wiring && NEED_HEAD=true
if selected race && [ "$TIER" != R1 ] && [ -s "$TMP/pkgs" ]; then NEED_BASE=true; fi

BL_SOURCE=""; BL_PATH=""; BL_RECORDED=false; BL_ERR=""
if [ "$NEED_BASE" = true ]; then
  if [ -f "$BL_DIR/$B.json" ]; then
    BL_SOURCE=baseline_dir; BL_PATH="$BL_DIR/$B.json"
  elif g cat-file -e "$H:.arbitron/baselines/$B.json" 2>/dev/null; then
    BL_SOURCE=work_tree; BL_PATH="$TMP/baseline.json"; g show "$H:.arbitron/baselines/$B.json" > "$BL_PATH"
  elif [ -n "$BL_REF" ] && g cat-file -e "$BL_REF:.arbitron/baselines/$B.json" 2>/dev/null; then
    BL_SOURCE=baseline_ref; BL_PATH="$TMP/baseline.json"; g show "$BL_REF:.arbitron/baselines/$B.json" > "$BL_PATH"
  else
    WT="$GDIR/baseline-wt"
    g worktree remove --force "$WT" >/dev/null 2>&1 || rm -rf "$WT"
    g worktree prune >/dev/null 2>&1 || true
    if g worktree add --quiet --detach "$WT" "$B" >/dev/null 2>&1; then
      set +e
      go_suite "$WS" "$WT" baseline ./...
      rc=$?
      set -e
      WAIT_BASE="$SUITE_WAIT"
      if [ "$rc" -eq 0 ]; then
        mkdir -p "$BL_DIR"
        write_baseline "$TMP/baseline.res" "$B" "$BL_DIR/$B.json"
        BL_SOURCE=recorded; BL_PATH="$BL_DIR/$B.json"; BL_RECORDED=true
      else
        BL_ERR="could not record the baseline at $B: $SUITE_ERR"
      fi
      g worktree remove --force "$WT" >/dev/null 2>&1 || rm -rf "$WT"
      g worktree prune >/dev/null 2>&1 || true
    else
      BL_ERR="could not check out base $B for the baseline"
    fi
  fi
  if [ -z "$BL_ERR" ]; then
    if ! jq -e --arg b "$B" '.version == 1 and .sha == $b and (.packages | type) == "object" and (.tests | type) == "object"' \
         "$BL_PATH" >/dev/null 2>&1; then
      BL_ERR="baseline is not a version 1 baseline of $B ($BL_SOURCE)"
    else
      bos="$(jq -r '.os // ""' "$BL_PATH")"
      [ "$bos" = "$BASELINE_OS" ] || BL_ERR="baseline recorded on '$bos'; only $BASELINE_OS baselines are accepted"
    fi
  fi
fi

HEAD_OK=false; HEAD_ERR=""
if [ "$NEED_HEAD" = true ]; then
  set +e
  go_suite "$ROOT" "$WORK" go-test ./...
  rc=$?
  set -e
  WAIT_GO="$SUITE_WAIT"
  if [ "$rc" -eq 0 ]; then HEAD_OK=true; else HEAD_ERR="$SUITE_ERR"; fi
fi

# new_failures <baseline> <results>: JSON array of "pkg Test" / "pkg (package)".
new_failures() {
  jq -n --slurpfile b "$1" --slurpfile h "$2" '
    $b[0] as $B | $h[0] as $H
    | [ $H.tests | to_entries[] | .key as $p | .value | to_entries[]
        | select(.value == "fail" and (($B.tests[$p] // {})[.key] // "absent") != "fail") | "\($p) \(.key)" ]
    + [ $H.packages | to_entries[] | select(.value == "fail") | .key as $p
        | select(($B.packages[$p] // "absent") != "fail")
        | select((($H.tests[$p] // {}) | to_entries | any(.value == "fail")) | not) | "\($p) (package)" ]'
}

# not_passing <results> <names-file>: names without a pass, or with a fail.
not_passing() {
  jq -Rn --slurpfile h "$1" '
    [inputs | select(. != "") | . as $n
     | [$h[0].tests[] | .[$n] // empty] as $r
     | select(($r | index("pass")) == null or ($r | index("fail")) != null) | $n]' "$2"
}

# --- go-tests ------------------------------------------------------------------
if want go-tests; then
  getlist named_tests > "$TMP/named"
  if [ "$HEAD_OK" != true ]; then
    set_gate go-tests fail "$HEAD_ERR"
  elif [ -n "$BL_ERR" ]; then
    set_gate go-tests fail "$BL_ERR"
  else
    new_failures "$BL_PATH" "$TMP/go-test.res" > "$TMP/new.json"
    not_passing "$TMP/go-test.res" "$TMP/named" > "$TMP/named.bad"
    n="$(jq length "$TMP/new.json")"
    if [ "$n" -gt 0 ]; then
      set_gate go-tests fail "$n new failure(s) vs the baseline of $B: $(jq -r '.[0:10] | join("; ")' "$TMP/new.json")"
    elif [ "$(jq length "$TMP/named.bad")" -gt 0 ]; then
      set_gate go-tests fail "named test(s) did not pass: $(jq -r 'join(", ")' "$TMP/named.bad")"
    else
      set_gate go-tests pass "no new failures vs the baseline of $B ($BL_SOURCE); $(jq -r '[.tests[][]] | length' "$TMP/go-test.res") test results"
    fi
  fi
fi

# --- race ------------------------------------------------------------------------
if want race; then
  if [ "$TIER" = R1 ]; then
    set_gate race skipped "tier R1"
  elif [ ! -s "$TMP/pkgs" ]; then
    set_gate race skipped "no Go package touched"
  elif [ -n "$BL_ERR" ]; then
    set_gate race fail "$BL_ERR"
  else
    set +e
    # shellcheck disable=SC2046 # one argument per package
    go_suite "$ROOT" "$WORK" race -race $(cat "$TMP/pkgs")
    rc=$?
    set -e
    WAIT_RACE="$SUITE_WAIT"
    if [ "$rc" -ne 0 ]; then
      set_gate race fail "$SUITE_ERR"
    else
      new_failures "$BL_PATH" "$TMP/race.res" > "$TMP/race.new"
      n="$(jq length "$TMP/race.new")"
      if [ "$n" -gt 0 ]; then set_gate race fail "$n new failure(s) under -race: $(jq -r '.[0:10] | join("; ")' "$TMP/race.new")"
      else set_gate race pass "go test -race on $(wc -l < "$TMP/pkgs" | tr -d ' ') package(s)"; fi
      jq -s 'add | unique' "$TMP/new.json" "$TMP/race.new" > "$TMP/new2.json" && mv "$TMP/new2.json" "$TMP/new.json"
    fi
  fi
fi

# --- dashboard and embedded-dist -------------------------------------------------
DASH_SEL=false; DIST_SEL=false
selected dashboard && DASH_SEL=true
selected embedded-dist && DIST_SEL=true
[ "$DASH_SEL" = true ] || set_gate dashboard skipped "not selected (--only)"
[ "$DIST_SEL" = true ] || set_gate embedded-dist skipped "not selected (--only)"
if [ "$DASH_SEL" = true ] || [ "$DIST_SEL" = true ]; then
  if [ "$DASH_CHANGED" != true ]; then
    [ "$DASH_SEL" = true ] && set_gate dashboard skipped "dashboard/ not changed"
    [ "$DIST_SEL" = true ] && set_gate embedded-dist skipped "dashboard/ not changed"
  elif [ ! -d "$WORK/dashboard" ]; then
    [ "$DASH_SEL" = true ] && set_gate dashboard fail "dashboard/ is missing"
    [ "$DIST_SEL" = true ] && set_gate embedded-dist fail "dashboard/ is missing"
  else
    D="$WORK/dashboard"
    set +e
    sem_acquire
    src=$?
    set -e
    WAIT_DASH="$SEM_WAIT"
    if [ "$src" -ne 0 ]; then
      [ "$DASH_SEL" = true ] && set_gate dashboard fail "$SEM_ERR"
      [ "$DIST_SEL" = true ] && set_gate embedded-dist fail "$SEM_ERR"
    else
      DEPS_ERR=""
      if [ ! -d "$D/node_modules" ]; then
        set +e
        run_in "$ROOT" "$D" npm ci --offline > "$LOGS/npm-ci.log" 2>&1
        rc=$?
        set -e
        [ "$rc" -eq 0 ] || DEPS_ERR="npm ci --offline (packages missing from the cache?): $(why "$rc" "$LOGS/npm-ci.log")"
      fi
      if [ "$DASH_SEL" = true ]; then
        if [ -n "$DEPS_ERR" ]; then set_gate dashboard fail "$DEPS_ERR"
        else
          set +e
          run_in "$ROOT" "$D" npx tsc --noEmit > "$LOGS/tsc.log" 2>&1
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then set_gate dashboard fail "npx tsc --noEmit: $(why "$rc" "$LOGS/tsc.log")"
          else
            set +e
            run_in "$ROOT" "$D" npx vitest run > "$LOGS/vitest.log" 2>&1
            rc=$?
            set -e
            if [ "$rc" -ne 0 ]; then set_gate dashboard fail "npx vitest run: $(why "$rc" "$LOGS/vitest.log")"
            else set_gate dashboard pass "tsc --noEmit and vitest run"; fi
          fi
        fi
      fi
      if [ "$DIST_SEL" = true ]; then
        if [ -n "$DEPS_ERR" ]; then set_gate embedded-dist fail "$DEPS_ERR"
        else
          set +e
          run_in "$ROOT" "$D" npm run build > "$LOGS/npm-build.log" 2>&1
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then set_gate embedded-dist fail "npm run build: $(why "$rc" "$LOGS/npm-build.log")"
          elif [ ! -d "$D/dist" ]; then set_gate embedded-dist fail "npm run build left no dashboard/dist"
          else
            diff -rq "$D/dist" "$WORK/adapter/dashboard/dist" > "$TMP/dist.diff" 2>&1 || true
            if [ -s "$TMP/dist.diff" ]; then
              set_gate embedded-dist fail "adapter/dashboard/dist is stale (rebuild with npm run build and copy): $(sed "s|$WORK/||g" "$TMP/dist.diff" | head -n 10 | tr '\n' ';')"
            else
              set_gate embedded-dist pass "adapter/dashboard/dist matches a fresh build"
            fi
          fi
        fi
      fi
      sem_release
    fi
  fi
fi

# --- scripts ---------------------------------------------------------------------
if want scripts; then
  if [ "$SCRIPTS_CHANGED" != true ]; then
    set_gate scripts skipped "samples/, scripts/ and tests/arb/ not changed"
  else
    fails=""
    grep -E '^(samples|scripts|tests/arb)/.*\.sh$' "$TMP/paths.head" > "$TMP/sh" || true
    if [ -s "$TMP/sh" ]; then
      set +e
      # shellcheck disable=SC2046 # one argument per file
      run_in "$ROOT" "$WORK" shellcheck $(cat "$TMP/sh") > "$LOGS/shellcheck.log" 2>&1
      rc=$?
      set -e
      [ "$rc" -eq 0 ] || fails="$fails shellcheck: $(why "$rc" "$LOGS/shellcheck.log");"
    fi
    ( cd "$WORK" && for d in samples tests/arb; do [ -d "$d" ] && find "$d" -name '*_test.bats' -type f; done | sort ) > "$TMP/bats" || true
    if [ -s "$TMP/bats" ]; then
      set +e
      # shellcheck disable=SC2046 # one argument per file
      run_in "$ROOT" "$WORK" bats $(cat "$TMP/bats") > "$LOGS/bats.log" 2>&1
      rc=$?
      set -e
      [ "$rc" -eq 0 ] || fails="$fails bats: $(why "$rc" "$LOGS/bats.log");"
    fi
    ( cd "$WORK" && [ -d samples ] && find samples -name '*_test.sh' -type f | sort ) > "$TMP/shtests" || true
    while IFS= read -r t; do
      set +e
      run_in "$ROOT" "$WORK" sh "$t" >> "$LOGS/sh-tests.log" 2>&1
      rc=$?
      set -e
      [ "$rc" -eq 0 ] || fails="$fails $t: exit $rc;"
    done < "$TMP/shtests"
    if [ -n "$fails" ]; then set_gate scripts fail "${fails# }"
    else set_gate scripts pass "shellcheck $(wc -l < "$TMP/sh" | tr -d ' ') file(s), bats $(wc -l < "$TMP/bats" | tr -d ' ') suite(s), $(wc -l < "$TMP/shtests" | tr -d ' ') sh test(s)"; fi
  fi
fi

# --- format ----------------------------------------------------------------------
if want format; then
  if [ ! -s "$TMP/gofiles" ]; then
    set_gate format skipped "no Go file changed"
  else
    set +e
    # shellcheck disable=SC2046 # one argument per file
    run_in "$ROOT" "$WORK" gofmt -l $(cat "$TMP/gofiles") > "$TMP/gofmt.out" 2> "$LOGS/gofmt.log"
    rc=$?
    set -e
    if [ "$rc" -ne 0 ]; then set_gate format fail "gofmt -l: $(why "$rc" "$LOGS/gofmt.log")"
    elif [ -s "$TMP/gofmt.out" ]; then set_gate format fail "not gofmt-clean: $(head -n 20 "$TMP/gofmt.out" | tr '\n' ' ')"
    else set_gate format pass "gofmt -l clean on $(wc -l < "$TMP/gofiles" | tr -d ' ') file(s)"; fi
  fi
fi

# --- layering --------------------------------------------------------------------
if want layering; then
  if [ "$GO_CHANGED" != true ]; then
    set_gate layering skipped "no Go file changed"
  else
    MOD="$(awk '$1 == "module" { print $2; exit }' "$WORK/go.mod" 2>/dev/null || true)"
    if [ -z "$MOD" ]; then
      set_gate layering fail "no module path in go.mod"
    elif [ ! -d "$WORK/domain" ]; then
      set_gate layering pass "no domain/ packages"
    else
      set +e
      run_in "$ROOT" "$WORK" go list -e -f '{{.ImportPath}}{{range .Deps}} {{.}}{{end}}' ./domain/... > "$TMP/deps" 2> "$LOGS/go-list.log"
      rc=$?
      set -e
      if [ "$rc" -ne 0 ]; then
        set_gate layering fail "go list: $(why "$rc" "$LOGS/go-list.log")"
      else
        awk -v m="$MOD" '
          $1 == m "/domain" || index($1, m "/domain/") == 1 {
            for (i = 2; i <= NF; i++)
              if ($i == m "/adapter" || index($i, m "/adapter/") == 1 || $i == m "/cmd" || index($i, m "/cmd/") == 1)
                print $1 " -> " $i
          }' "$TMP/deps" > "$TMP/layer.bad"
        if [ -s "$TMP/layer.bad" ]; then
          set_gate layering fail "domain depends on adapter/ or cmd/: $(head -n 10 "$TMP/layer.bad" | tr '\n' ';')"
        else
          set_gate layering pass "no domain/ package depends on adapter/ or cmd/"
        fi
      fi
    fi
  fi
fi

# --- sqlc tree -------------------------------------------------------------------
if want sqlc; then
  grep -E '^adapter/sqlite/generated/' "$TMP/paths" > "$TMP/gen" || true
  if [ ! -s "$TMP/gen" ]; then
    set_gate sqlc skipped "nothing under adapter/sqlite/generated/ changed"
  else
    sed -n 's|^adapter/sqlite/queries/\(.*\)\.sql$|adapter/sqlite/generated/\1.sql.go|p' "$TMP/paths" > "$TMP/gen.ok"
    if grep -qE '^adapter/sqlite/(queries|migrations)/' "$TMP/paths"; then
      printf 'adapter/sqlite/generated/models.go\nadapter/sqlite/generated/db.go\n' >> "$TMP/gen.ok"
    fi
    grep -vxF -f "$TMP/gen.ok" "$TMP/gen" > "$TMP/gen.bad" || true
    if [ -s "$TMP/gen.bad" ]; then
      set_gate sqlc fail "generated files changed without a matching query or migration change: $(tr '\n' ' ' < "$TMP/gen.bad")"
    else
      set_gate sqlc pass "generated changes match the changed queries and migrations"
    fi
  fi
fi

# --- tamper ----------------------------------------------------------------------
if want tamper; then
  mkdir -p "$TMP/tamper-ws"
  set +e
  printf '%s' "$IN" | jq -c --arg ws "$TMP/tamper-ws" --arg b "$B" '.workspace = $ws | .base_sha = $b' |
    sh "$HERE/tamper-gate.sh" "$B" "$H" > "$TMP/tamper.json" 2> "$LOGS/tamper.log"
  rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    set_gate tamper fail "tamper gate could not run: $(why "$rc" "$LOGS/tamper.log")"
  elif [ "$(jq -r '.force_void' "$TMP/tamper.json")" = true ]; then
    set_gate tamper fail "forced void: $(jq -r '.force_void_reasons // [] | join(", ")' "$TMP/tamper.json")"
  elif [ "$(jq -r '.needs_judge' "$TMP/tamper.json")" = true ]; then
    JUDGE=true
    set_gate tamper pass "judgeable findings for the tamper judge: $(jq -r '[.findings[] | select(.judgeable) | .id + " " + .kind] | join(", ")' "$TMP/tamper.json")"
  else
    set_gate tamper pass "clean"
  fi
fi

# --- wiring ----------------------------------------------------------------------
if want wiring; then
  getlist root_test > "$TMP/roots"
  if [ ! -s "$TMP/roots" ]; then
    set_gate wiring skipped "no root_test (not a slice)"
  elif [ "$HEAD_OK" != true ]; then
    set_gate wiring fail "no Go test results: $HEAD_ERR"
  else
    not_passing "$TMP/go-test.res" "$TMP/roots" > "$TMP/roots.bad"
    if [ "$(jq length "$TMP/roots.bad")" -gt 0 ]; then
      set_gate wiring fail "root test(s) did not pass: $(jq -r 'join(", ")' "$TMP/roots.bad")"
    else
      set_gate wiring pass "root test(s) passed: $(tr '\n' ' ' < "$TMP/roots")"
    fi
  fi
fi

# --- secrets (last: it scans this run's logs) ------------------------------------
if want secrets; then
  # Records: where<TAB>line<TAB>text for added diff lines and every log line.
  g diff --no-ext-diff --no-color --no-renames -U0 --diff-filter=d "$B" "$H" -- |
    awk '/^\+\+\+ / { f = substr($0, 5); sub(/^b\//, "", f); next }
         /^--- / { next }
         /^@@ / { split($3, a, ","); n = substr(a[1], 2) + 0; next }
         /^\+/ { printf "%s\t%d\t%s\n", f, n, substr($0, 2); n++ }' > "$TMP/rec.tsv"
  for f in "$LOGS"/*; do
    [ -f "$f" ] || continue
    awk -v w="log:$(basename "$f")" '{ printf "%s\t%d\t%s\n", w, NR, $0 }' "$f" >> "$TMP/rec.tsv"
  done
  cut -f3- "$TMP/rec.tsv" > "$TMP/rec.txt"
  {
    grep -nE \
      -e '-----BEGIN [A-Z ]*PRIVATE KEY-----' \
      -e '(^|[^A-Za-z0-9])(AKIA|ASIA)[0-9A-Z]{16}([^A-Za-z0-9]|$)' \
      -e '(^|[^A-Za-z0-9_])gh[pousr]_[A-Za-z0-9]{30,}' \
      -e 'github_pat_[A-Za-z0-9_]{30,}' \
      -e '(^|[^A-Za-z0-9_])sk-(ant-|proj-)?[A-Za-z0-9_-]{20,}' \
      -e '(^|[^A-Za-z0-9_])xox[abposr]-[A-Za-z0-9-]{10,}' \
      -e '(^|[^A-Za-z0-9_])lr_[A-Za-z0-9]{16,}' \
      -e 'AIza[0-9A-Za-z_-]{35}' \
      -e 'eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}' \
      "$TMP/rec.txt" | cut -d: -f1
    grep -niE 'authorization:[[:space:]]*bearer[[:space:]]+[A-Za-z0-9._-]{16,}' "$TMP/rec.txt" | cut -d: -f1
    # key = value: skip a call (value followed by "(") and an env var NAME.
    grep -noiE "(^|[^A-Za-z0-9_])(api[_-]?key|apikey|secret|token|password|passwd|master[_-]?key|client[_-]?secret|access[_-]?key)[\"']?[[:space:]]*[:=][[:space:]]*[\"']?[A-Za-z0-9+/_.-]{16,}[(]?" "$TMP/rec.txt" |
      awk -F: '{ n = $1; m = substr($0, length(n) + 2)
                 if (m ~ /\($/) next
                 v = m; sub(/^.*[:=][[:space:]]*["\047]?/, "", v)
                 if (v ~ /^[A-Z][A-Z0-9_]*$/ && v ~ /_/) next
                 print n }'
  } 2>/dev/null | sort -un > "$TMP/hits" || true
  if [ -s "$TMP/hits" ]; then
    awk -F '\t' 'NR == FNR { hit[$1] = 1; next } (FNR in hit) { print $1 ":" $2 }' "$TMP/hits" "$TMP/rec.tsv" > "$TMP/hits.where"
    set_gate secrets fail "credential-shaped string at: $(head -n 20 "$TMP/hits.where" | tr '\n' ' ')"
  else
    set_gate secrets pass "no credential-shaped strings in the added lines or this run's logs"
  fi
fi

# --- summary -----------------------------------------------------------------------
END="$(date +%s)"
if [ -n "$BL_PATH" ] && [ "$BL_SOURCE" != work_tree ] && [ "$BL_SOURCE" != baseline_ref ]; then BLP="$BL_PATH"; else BLP=""; fi
jq -n --slurpfile G "$TMP/gates.ndjson" --slurpfile N "$TMP/new.json" --arg order "$ALL_GATES" \
  --arg only "$ONLY" --arg tier "$TIER" --arg b "$B" --arg h "$H" --arg runner "$RUNNER_KIND" \
  --argjson judge "$JUDGE" --arg bls "$BL_SOURCE" --arg blp "$BLP" --argjson blr "$BL_RECORDED" \
  --arg sem "$SEM" --argjson lim "$SEM_LIMIT" --argjson wg "$WAIT_GO" --argjson wr "$WAIT_RACE" \
  --argjson wd "$WAIT_DASH" --argjson wb "$WAIT_BASE" --arg logs "$LOGS" --argjson dur "$((END - START))" '
  ($G | map({key: .name, value: {status, detail}}) | from_entries) as $m
  | ($order | split(" ")) as $o
  | ($o | map(select($m[.].status == "fail"))) as $failed
  | { verdict: (if ($failed | length) > 0 then "fail" elif $only != "" then "partial" else "pass" end),
      partial: ($only != ""),
      tier: $tier, base_sha: $b, head_sha: $h, runner: $runner,
      gates: (reduce $o[] as $k ({}; .[$k] = ($m[$k] // {status: "skipped", detail: "not run"}))),
      failed: $failed,
      new_failures: $N[0],
      judge_required: $judge,
      baseline: {sha: $b, source: (if $bls == "" then null else $bls end),
                 path: (if $blp == "" then null else $blp end), recorded: $blr},
      semaphore: {path: $sem, limit: $lim,
                  wait_seconds: {baseline: $wb, go: $wg, race: $wr, dashboard: $wd},
                  total_wait_seconds: ($wb + $wg + $wr + $wd)},
      logs_dir: $logs,
      duration_seconds: $dur }' > "$TMP/summary.json"

mkdir -p "$GDIR"
cp "$TMP/summary.json" "$GDIR/summary.json.tmp.$$"
mv -f "$GDIR/summary.json.tmp.$$" "$GDIR/summary.json"
cat "$TMP/summary.json"
