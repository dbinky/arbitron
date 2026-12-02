#!/bin/sh
# gates.sh: the ARB gates (design §6). Runs every deterministic check on one
# commit and emits ONE JSON summary; the pass/fail verdict of a pass comes only
# from here, and a failing gate is never waived.
#
#   gates.sh --init-key <key> [--slice-key <key>] [--shared-gate <path>]
#            [--only <gate>[,<gate>...]]                 check mode (default)
#   gates.sh --init-key <key> --record-baseline          ARB-baseline
#   gates.sh --init-key <key> --record-judge --judge-key <key>
#
# TRUST (trust.sh). Everything that decides the verdict is trusted: the
# arguments (owner-authored, in the manifest), the init node's output
# (--init-key: work_dir, workspace, base_sha, target, run_id, repo_url), the
# slice-check node's output (--slice-key: scope_paths, plan_file, plan_hash,
# root_tests, entry_point) and files under the trusted root
# ${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}. Nothing else on stdin is trusted:
# only these untrusted keys are read, and each can only make the gates
# stricter or slower:
#   named_tests      Go test names that must pass (string or array)
#   tier             the tier used is the higher of this and risk.sh's tier
#   test_sem_limit   semaphore limit when ARB_TEST_SEM_LIMIT is unset
#
# CHECK MODE judges the commit at the work tree's HEAD, fetched into the
# trusted repo. It refuses (exit 3, nothing judged) when the work tree has
# uncommitted changes, when base_sha is not an ancestor of HEAD, or when it is
# not the merge-base of HEAD and the target (fetched from repo_url).
#
# stdout: {verdict, partial, tier, base_sha, head_sha, run_id, runner, gates,
#   failed, new_failures, judge_required, baseline, semaphore, evidence_dir,
#   duration_seconds}. gates maps each gate (fixed order below) to
#   {status: pass|fail|skipped, reason, detail}; reason is a code for a skip
#   (not_selected, tier_r1, no_go_package, no_go_file, no_go_change,
#   no_dashboard_change, no_script_change, no_generated_change, not_a_slice).
#   verdict is pass only when no gate failed and every gate was selected; with
#   --only it is partial or fail. EVIDENCE: the same object is written to
#   <trusted root>/evidence/<run_id>/<head>/summary.json, with logs/ and
#   tamper/findings.json beside it. finalize-pr.sh reads only that file.
#
# WHERE BRANCH CODE RUNS (§9). Each gate that builds or runs branch code gets
# a FRESH snapshot of the commit (checkout-index from the trusted repo into a
# temp dir: no .git, no workspace file, no work-tree leftovers), so a check
# cannot change what a later check sees. Logs are written by the host, under
# the trusted root, outside the snapshot. The runner is:
#   default                 the sibling gate-container.sh (a throwaway
#                           container: no network, no credentials); it gets
#                           the snapshot and nothing else
#   ARB_GATE_RUNNER=host    on the host        } honoured ONLY with
#   ARB_GATE_RUNNER=<file>  a /bin/sh script   } ARB_TEST_MODE=1 (tests);
#                           called as <file> <root> <cwd> <cmd> [args...]
# git, jq and the secret scan run on the host, in the trusted repo only.
#
# GATES (skipped only when not applicable, or not selected):
#   build          go build ./... and go vet on the touched packages
#   go-tests       go test -json ./... against the trusted baseline of
#                  base_sha: no new failing test or package, and every named
#                  test passes. Results must be complete (every started test
#                  and package finished) and agree with go test's exit status.
#                  A missing baseline is recorded first, from a snapshot of
#                  base_sha, into <trusted root>/baselines/<base>.json.
#   race           go test -race on the touched packages at R2/R3, against the
#                  baseline's own race section (recorded per package, from
#                  base_sha, on first need); the ordinary baseline never
#                  excuses a race failure
#   dashboard      npm ci --offline, npx tsc --noEmit, npx vitest run, when
#                  dashboard/ or the embedded dist changed
#   embedded-dist  npm ci --offline and npm run build from an empty
#                  dashboard/dist; the output must equal adapter/dashboard/dist
#                  as committed at the head (extracted separately, never
#                  mounted)
#   scripts        shellcheck on changed *.sh; bats on samples/**/*_test.bats
#                  and every tests/arb/*.bats (the Makefile's suites); sh on
#                  samples/**/*_test.sh; when samples/, scripts/ or tests/
#                  changed
#   format         gofmt -l on the changed Go files
#   layering       no domain/ package depends on adapter/ or cmd/
#   sqlc           adapter/sqlite/generated/ changes only in <q>.sql.go for a
#                  changed queries/<q>.sql, plus models.go and db.go when a
#                  migration or query changed
#   secrets        no credential-shaped string on an added line of the diff
#                  or in this run's logs (findings name file:line, never the
#                  text)
#   tamper         the sibling tamper-gate.sh with the approved slice: a
#                  forced void fails; judgeable findings pass and set
#                  judge_required (resolved by --record-judge). Without
#                  --slice-key or a shared gate it fails closed.
#   wiring         each root test of the approved slice passed in ITS package
#                  and its function references the slice's entry_point.
#                  Required with --slice-key; skipped (not_a_slice) without.
# A missing tool or runner is a failure with a detail, never a pass.
#
# TEST SEMAPHORE. A counting semaphore around each Go suite and the dashboard
# suites: ARB_TEST_SEM (default /tmp/arb-test.sem) is a directory of slot.<n>
# lock files taken with flock. ARB_TEST_SEM_LIMIT (else stdin test_sem_limit;
# 0 or unset = unlimited, no lock taken), ARB_TEST_SEM_TIMEOUT seconds (0 =
# wait forever; a timeout fails that gate), ARB_TEST_SEM_POLL seconds between
# tries. ARB_GO_TEST_TIMEOUT (default 30m) is go test's -timeout.
# ARB_BASELINE_OS (default linux) is the only OS a baseline is accepted from.
#
# RECORD-BASELINE MODE runs the full Go suite on a snapshot of the work tree's
# HEAD (which must be clean) and writes <trusted root>/baselines/<HEAD>.json.
# stdout: {sha, path, packages, failed_packages, tests, failed_tests,
# semaphore_wait_seconds}. Exit 1 when the results are missing or incomplete.
#
# RECORD-JUDGE MODE reads the tamper judge's rulings ({rulings: [{id,
# legitimate}]}) from the node output --judge-key names, checks them against
# the evidence's tamper/findings.json for the HEAD commit, and writes
# evidence/<run_id>/<head>/judge.json {sha, verdict: pass|void, rulings}.
# pass needs a legitimate ruling for every judgeable finding. stdout: that
# object. Exit 3 when there is no evidence for HEAD.
#
# BASELINE FORMAT (version 1):
#   {"version": 1, "sha": "<commit>", "recorded_at": "<UTC ISO 8601>",
#    "os": "linux", "arch": "<uname -m>", "command": "go test -json ...",
#    "packages": {"<import path>": "pass|fail|skip"},
#    "tests": {"<import path>": {"TestX": "pass|fail|skip", ...}},
#    "summary": {...},
#    "race": {"covered": ["./dir", ...], "packages": {...}, "tests": {...}}}
#
# Exit 2: bad input (nothing printed). Exit 3: refused (see above).
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu

die() { echo "gates: $*" >&2; exit 2; }
refuse() { echo "gates: refusing: $*" >&2; exit 3; }
fail() { echo "gates: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"
ALL_GATES="build go-tests race dashboard embedded-dist scripts format layering sqlc secrets tamper wiring"
START="$(date +%s)"

MODE=check
ONLY=""
INIT_KEY=""
SLICE_KEY=""
JUDGE_KEY=""
SHARED="${ARB_SHARED_TAMPER_GATE:-}"
while [ $# -gt 0 ]; do
  case "$1" in
    --record-baseline) MODE=record ;;
    --record-judge) MODE=judge ;;
    --only) [ $# -ge 2 ] || die "--only needs a gate list"; ONLY="$2"; shift ;;
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    --judge-key) [ $# -ge 2 ] || die "--judge-key needs a key"; JUDGE_KEY="$2"; shift ;;
    --shared-gate) [ $# -ge 2 ] || die "--shared-gate needs a path"; SHARED="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
if [ -n "$ONLY" ]; then
  for g in $(printf '%s' "$ONLY" | tr ',' ' '); do
    case " $ALL_GATES " in *" $g "*) ;; *) die "unknown gate in --only: $g" ;; esac
  done
fi
[ -n "$INIT_KEY" ] || die "--init-key not given"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }
# getlist <key>: a string or an array of strings, one per line.
getlist() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // [] | if type == "array" then .[] else . end | tostring | select(. != "")'; }

int_or_die() { case "$2" in ''|*[!0-9]*) die "$1 must be a non-negative integer: $2" ;; esac; }

arb_trusted_root || die "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"

RUNNER_KIND=container
RUNNER="$HERE/gate-container.sh"
if [ -n "${ARB_GATE_RUNNER:-}" ]; then
  [ "${ARB_TEST_MODE:-}" = 1 ] || die "ARB_GATE_RUNNER is honoured only with ARB_TEST_MODE=1 (tests)"
  case "$ARB_GATE_RUNNER" in
    host) RUNNER_KIND=host ;;
    /*) RUNNER_KIND=custom; RUNNER="$ARB_GATE_RUNNER" ;;
    *) die "ARB_GATE_RUNNER must be host or an absolute path" ;;
  esac
fi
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

arb_sync || fail "$ARB_ERR"
H="$ARB_HEAD"
EV="$TR/evidence/$INIT_RUN/$H"

# =========================================================================
# Record-judge mode
# =========================================================================
if [ "$MODE" = judge ]; then
  [ -n "$JUDGE_KEY" ] || die "--judge-key not given"
  [ -f "$EV/summary.json" ] && [ -f "$EV/tamper/findings.json" ] || refuse "no gate evidence for $H: run the gates first"
  RULINGS="$(arb_getpath "$IN" "$JUDGE_KEY" | jq -c 'if type == "object" and (.rulings | type) == "array" then .rulings else null end')"
  jq -n --arg h "$H" --argjson r "$RULINGS" --slurpfile F "$EV/tamper/findings.json" \
     --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '
    ($F[0].findings // [] | map(select(.judgeable) | .id)) as $need
    | ($r // []) as $rs
    | { sha: $h, recorded_at: $at,
        verdict: (if $r != null and ($F[0].force_void | not)
                     and all($need[]; . as $id | any($rs[]; (.id == $id) and (.legitimate == true)))
                  then "pass" else "void" end),
        judgeable: $need, rulings: $rs }' > "$TMP/judge.json"
  cp "$TMP/judge.json" "$EV/judge.json.tmp.$$"
  mv -f "$EV/judge.json.tmp.$$" "$EV/judge.json"
  cat "$TMP/judge.json"
  exit 0
fi

DIRTY="$(arb_dirty | head -n 20 | tr '\n' ' ')"
[ -z "$DIRTY" ] || refuse "the work tree has uncommitted changes (commit or discard them): $DIRTY"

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

# fresh <sha> <dir>: a new snapshot of <sha> (see WHERE BRANCH CODE RUNS).
fresh() { arb_snapshot "$1" "$2" || fail "cannot write a snapshot of $1"; }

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
# go_results <json-log>: {packages, tests, incomplete, unfinished} from go
# test -json output. incomplete: tests that started and never finished;
# unfinished: packages with events but no final pass/fail/skip.
go_results() {
  jq -Rn '
    [inputs | fromjson? | select(type == "object" and (.Package | type) == "string")] as $ev
    | (reduce ($ev[] | select(.Action == "pass" or .Action == "fail" or .Action == "skip")) as $e
        ({packages: {}, tests: {}};
         if ($e.Test | type) == "string" then .tests[$e.Package][$e.Test] = $e.Action
         else .packages[$e.Package] = $e.Action end)) as $r
    | $r + {
        incomplete: ([$ev[] | select(.Action == "run" and (.Test | type) == "string")
                      | select((($r.tests[.Package] // {})[.Test]) == null) | "\(.Package) \(.Test)"] | unique),
        unfinished: ([$ev[] | .Package] | unique | map(select(. as $p | $r.packages[$p] == null))) }' "$1"
}

# go_suite <root> <cwd> <name> <args...>: go test -json under the semaphore,
# logged to $LOGS/<name>.json; results in $TMP/<name>.res. Sets SUITE_WAIT
# and SUITE_ERR. Returns 0 with complete, consistent results; 1 otherwise;
# 2 on a semaphore problem.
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
    SUITE_ERR="go test produced no results ($(why "$_rc" "$LOGS/$_n.stderr"))"; return 1
  fi
  if [ "$(jq '(.incomplete | length) + (.unfinished | length)' "$TMP/$_n.res")" -gt 0 ]; then
    SUITE_ERR="incomplete go test results: $(jq -r '(.incomplete + (.unfinished | map(. + " (package)")))[0:10] | join("; ")' "$TMP/$_n.res") ($(why "$_rc" "$LOGS/$_n.stderr"))"
    return 1
  fi
  _failed="$(jq '[.packages[], .tests[][]] | any(. == "fail")' "$TMP/$_n.res")"
  if [ "$_rc" -ne 0 ] && [ "$_failed" != true ]; then
    SUITE_ERR="go test exited $_rc without reporting a failure ($(why "$_rc" "$LOGS/$_n.stderr"))"; return 1
  fi
  if [ "$_rc" -eq 0 ] && [ "$_failed" = true ]; then
    SUITE_ERR="go test exited 0 but reported failures"; return 1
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
               failed_tests: ([.tests[][] | select(. == "fail")] | length)},
     race: {covered: [], packages: {}, tests: {}}}' "$1" > "$3.tmp.$$"
  mv -f "$3.tmp.$$" "$3"
}

BL_DIR="$TR/baselines"

# =========================================================================
# Record-baseline mode
# =========================================================================
if [ "$MODE" = record ]; then
  LOGS="$TMP/logs"
  mkdir -p "$LOGS" "$BL_DIR"
  fresh "$H" "$TMP/snap"
  set +e
  go_suite "$TMP/snap" "$TMP/snap" baseline ./...
  rc=$?
  set -e
  [ "$rc" -eq 0 ] || fail "$SUITE_ERR"
  write_baseline "$TMP/baseline.res" "$H" "$BL_DIR/$H.json"
  jq --arg p "$BL_DIR/$H.json" --argjson w "$SUITE_WAIT" \
    '{sha, path: $p, packages: .summary.packages, failed_packages: .summary.failed_packages,
      tests: .summary.tests, failed_tests: .summary.failed_tests, semaphore_wait_seconds: $w}' "$BL_DIR/$H.json"
  exit 0
fi

# =========================================================================
# Check mode
# =========================================================================
IN_TIER="$(get tier)"
case "$IN_TIER" in ''|R1|R2|R3) ;; *) die "tier must be R1, R2 or R3: $IN_TIER" ;; esac

SLICE='null'
if [ -n "$SLICE_KEY" ]; then
  SLICE="$(arb_getpath "$IN" "$SLICE_KEY")"
  printf '%s' "$SLICE" | jq -e 'type == "object"' >/dev/null 2>&1 || die "no slice output object at '$SLICE_KEY'"
fi

arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$H" || refuse "$ARB_ERR"
B="$INIT_BASE"

rm -rf "$EV"
mkdir -p "$EV/logs"
LOGS="$EV/logs"
SNAP="$TMP/snap"

tg diff --no-ext-diff --no-textconv --no-renames --name-only "$B" "$H" -- > "$TMP/paths"
tg diff --no-ext-diff --no-textconv --no-renames --name-only --diff-filter=d "$B" "$H" -- > "$TMP/paths.head"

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
grep -qE '^(samples/|scripts/|tests/)' "$TMP/paths" && SCRIPTS_CHANGED=true
MOD="$(tg show "$H:go.mod" 2>/dev/null | awk '$1 == "module" { print $2; exit }' || true)"

: > "$TMP/gates.ndjson"
# set_gate <name> <status> <detail> [<reason>]
set_gate() { jq -nc --arg n "$1" --arg s "$2" --arg d "$3" --arg r "${4:-}" '{name:$n, status:$s, detail:$d, reason:(if $r == "" then null else $r end)}' >> "$TMP/gates.ndjson"; }
skip_gate() { set_gate "$1" skipped "$3" "$2"; }
selected() { [ -z "$ONLY" ] || case ",$ONLY," in *",$1,"*) return 0 ;; *) return 1 ;; esac; }
# want <gate>: selected; otherwise record it as skipped.
want() { if selected "$1"; then return 0; fi; skip_gate "$1" not_selected "not selected (--only)"; return 1; }

WAIT_GO=0; WAIT_RACE=0; WAIT_DASH=0; WAIT_BASE=0
echo '[]' > "$TMP/new.json"
JUDGE=false

# --- build ---------------------------------------------------------------
if want build; then
  fresh "$H" "$SNAP"
  set +e
  run_in "$SNAP" "$SNAP" go build ./... > "$LOGS/build.log" 2>&1
  rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    set_gate build fail "go build ./...: $(why "$rc" "$LOGS/build.log")"
  elif [ -s "$TMP/pkgs" ]; then
    set +e
    # shellcheck disable=SC2046 # one argument per package
    run_in "$SNAP" "$SNAP" go vet $(cat "$TMP/pkgs") > "$LOGS/vet.log" 2>&1
    rc=$?
    set -e
    if [ "$rc" -ne 0 ]; then set_gate build fail "go vet: $(why "$rc" "$LOGS/vet.log")"
    else set_gate build pass "go build ./... and go vet on $(wc -l < "$TMP/pkgs" | tr -d ' ') package(s)"; fi
  else
    set_gate build pass "go build ./... (no Go package touched; vet not needed)"
  fi
fi

# --- baseline (trusted root only) ----------------------------------------
NEED_HEAD=false; NEED_BASE=false
selected go-tests && { NEED_HEAD=true; NEED_BASE=true; }
if selected wiring && [ -n "$SLICE_KEY" ]; then NEED_HEAD=true; fi
if selected race && [ "$TIER" != R1 ] && [ -s "$TMP/pkgs" ]; then NEED_BASE=true; fi

BL_PATH="$BL_DIR/$B.json"; BL_RECORDED=false; BL_ERR=""
if [ "$NEED_BASE" = true ]; then
  mkdir -p "$BL_DIR"
  if [ ! -f "$BL_PATH" ]; then
    fresh "$B" "$TMP/snap-base"
    set +e
    go_suite "$TMP/snap-base" "$TMP/snap-base" baseline ./...
    rc=$?
    set -e
    WAIT_BASE="$SUITE_WAIT"
    if [ "$rc" -eq 0 ]; then
      write_baseline "$TMP/baseline.res" "$B" "$BL_PATH"
      BL_RECORDED=true
    else
      BL_ERR="could not record the baseline at $B: $SUITE_ERR"
    fi
  fi
  if [ -z "$BL_ERR" ]; then
    if ! jq -e --arg b "$B" '.version == 1 and .sha == $b and (.packages | type) == "object" and (.tests | type) == "object"' \
         "$BL_PATH" >/dev/null 2>&1; then
      BL_ERR="the trusted baseline is not a version 1 baseline of $B"
    else
      bos="$(jq -r '.os // ""' "$BL_PATH")"
      [ "$bos" = "$BASELINE_OS" ] || BL_ERR="baseline recorded on '$bos'; only $BASELINE_OS baselines are accepted"
    fi
  fi
fi

HEAD_OK=false; HEAD_ERR=""
if [ "$NEED_HEAD" = true ]; then
  fresh "$H" "$SNAP"
  set +e
  go_suite "$SNAP" "$SNAP" go-test ./...
  rc=$?
  set -e
  WAIT_GO="$SUITE_WAIT"
  if [ "$rc" -eq 0 ]; then HEAD_OK=true; else HEAD_ERR="$SUITE_ERR"; fi
fi

# new_failures <baseline-section> <results>: JSON array of "pkg Test" and
# "pkg (package)" failing now and not failing in the baseline.
new_failures() {
  jq -n --slurpfile b "$1" --slurpfile h "$2" '
    $b[0] as $B | $h[0] as $H
    | [ $H.tests | to_entries[] | .key as $p | .value | to_entries[]
        | select(.value == "fail" and (($B.tests[$p] // {})[.key] // "absent") != "fail") | "\($p) \(.key)" ]
    + [ $H.packages | to_entries[] | select(.value == "fail") | .key as $p
        | select(($B.packages[$p] // "absent") != "fail") | "\($p) (package)" ]'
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
      set_gate go-tests pass "no new failures vs the trusted baseline of $B; $(jq -r '[.tests[][]] | length' "$TMP/go-test.res") test results"
    fi
  fi
fi

# --- race (its own baseline section) ---------------------------------------------
if want race; then
  if [ "$TIER" = R1 ]; then
    skip_gate race tier_r1 "tier R1"
  elif [ ! -s "$TMP/pkgs" ]; then
    skip_gate race no_go_package "no Go package touched"
  elif [ -n "$BL_ERR" ]; then
    set_gate race fail "$BL_ERR"
  else
    RACE_ERR=""
    # Record the race baseline for touched packages it does not cover yet.
    jq -r '(.race.covered // [])[]' "$BL_PATH" | sort -u > "$TMP/race.covered"
    comm -23 "$TMP/pkgs" "$TMP/race.covered" > "$TMP/race.missing"
    if [ -s "$TMP/race.missing" ]; then
      : > "$TMP/race.atbase"
      while IFS= read -r d; do
        if [ "$d" = . ] || tg cat-file -e "$B:${d#./}" 2>/dev/null; then printf '%s\n' "$d" >> "$TMP/race.atbase"; fi
      done < "$TMP/race.missing"
      echo '{"packages":{},"tests":{}}' > "$TMP/race-base.res"
      if [ -s "$TMP/race.atbase" ]; then
        fresh "$B" "$TMP/snap-base"
        set +e
        # shellcheck disable=SC2046 # one argument per package
        go_suite "$TMP/snap-base" "$TMP/snap-base" race-base -race $(cat "$TMP/race.atbase")
        rc=$?
        set -e
        WAIT_BASE=$((WAIT_BASE + SUITE_WAIT))
        [ "$rc" -eq 0 ] || RACE_ERR="could not record the race baseline at $B: $SUITE_ERR"
      fi
      if [ -z "$RACE_ERR" ]; then
        jq --slurpfile r "$TMP/race-base.res" --rawfile m "$TMP/race.missing" '
          .race = ((.race // {covered: [], packages: {}, tests: {}})
            | .covered = ((.covered + ($m | split("\n") | map(select(. != "")))) | unique)
            | .packages = (.packages + $r[0].packages)
            | .tests = (.tests * $r[0].tests))' "$BL_PATH" > "$BL_PATH.tmp.$$"
        mv -f "$BL_PATH.tmp.$$" "$BL_PATH"
      fi
    fi
    if [ -n "$RACE_ERR" ]; then
      set_gate race fail "$RACE_ERR"
    else
      jq '.race // {packages: {}, tests: {}}' "$BL_PATH" > "$TMP/race.bl"
      fresh "$H" "$SNAP"
      set +e
      # shellcheck disable=SC2046 # one argument per package
      go_suite "$SNAP" "$SNAP" race -race $(cat "$TMP/pkgs")
      rc=$?
      set -e
      WAIT_RACE="$SUITE_WAIT"
      if [ "$rc" -ne 0 ]; then
        set_gate race fail "$SUITE_ERR"
      else
        new_failures "$TMP/race.bl" "$TMP/race.res" > "$TMP/race.new"
        n="$(jq length "$TMP/race.new")"
        if [ "$n" -gt 0 ]; then set_gate race fail "$n new failure(s) under -race vs the race baseline: $(jq -r '.[0:10] | join("; ")' "$TMP/race.new")"
        else set_gate race pass "go test -race on $(wc -l < "$TMP/pkgs" | tr -d ' ') package(s)"; fi
        jq -s 'add | unique' "$TMP/new.json" "$TMP/race.new" > "$TMP/new2.json" && mv "$TMP/new2.json" "$TMP/new.json"
      fi
    fi
  fi
fi

# --- dashboard and embedded-dist -------------------------------------------------
# npm_ci <dir>: clean dependencies in a fresh snapshot (never the work tree's).
npm_ci() {
  _rc=0
  run_in "$SNAP" "$1" npm ci --offline > "$LOGS/npm-ci.$2.log" 2>&1 || _rc=$?
  [ "$_rc" -eq 0 ] || { DEPS_ERR="npm ci --offline (packages missing from the cache?): $(why "$_rc" "$LOGS/npm-ci.$2.log")"; return 1; }
}
DASH_SEL=false; DIST_SEL=false
selected dashboard && DASH_SEL=true
selected embedded-dist && DIST_SEL=true
[ "$DASH_SEL" = true ] || skip_gate dashboard not_selected "not selected (--only)"
[ "$DIST_SEL" = true ] || skip_gate embedded-dist not_selected "not selected (--only)"
if [ "$DASH_SEL" = true ] || [ "$DIST_SEL" = true ]; then
  if [ "$DASH_CHANGED" != true ]; then
    [ "$DASH_SEL" = true ] && skip_gate dashboard no_dashboard_change "dashboard/ not changed"
    [ "$DIST_SEL" = true ] && skip_gate embedded-dist no_dashboard_change "dashboard/ not changed"
  elif ! tg cat-file -e "$H:dashboard" 2>/dev/null; then
    [ "$DASH_SEL" = true ] && set_gate dashboard fail "dashboard/ is missing"
    [ "$DIST_SEL" = true ] && set_gate embedded-dist fail "dashboard/ is missing"
  else
    D="$SNAP/dashboard"
    set +e
    sem_acquire
    src=$?
    set -e
    WAIT_DASH="$SEM_WAIT"
    if [ "$src" -ne 0 ]; then
      [ "$DASH_SEL" = true ] && set_gate dashboard fail "$SEM_ERR"
      [ "$DIST_SEL" = true ] && set_gate embedded-dist fail "$SEM_ERR"
    else
      if [ "$DASH_SEL" = true ]; then
        fresh "$H" "$SNAP"
        DEPS_ERR=""
        if ! npm_ci "$D" dashboard; then set_gate dashboard fail "$DEPS_ERR"
        else
          set +e
          run_in "$SNAP" "$D" npx tsc --noEmit > "$LOGS/tsc.log" 2>&1
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then set_gate dashboard fail "npx tsc --noEmit: $(why "$rc" "$LOGS/tsc.log")"
          else
            set +e
            run_in "$SNAP" "$D" npx vitest run > "$LOGS/vitest.log" 2>&1
            rc=$?
            set -e
            if [ "$rc" -ne 0 ]; then set_gate dashboard fail "npx vitest run: $(why "$rc" "$LOGS/vitest.log")"
            else set_gate dashboard pass "npm ci --offline, tsc --noEmit and vitest run"; fi
          fi
        fi
      fi
      if [ "$DIST_SEL" = true ]; then
        fresh "$H" "$SNAP"
        rm -rf "$D/dist"
        DEPS_ERR=""
        if ! npm_ci "$D" dist; then set_gate embedded-dist fail "$DEPS_ERR"
        else
          set +e
          run_in "$SNAP" "$D" npm run build > "$LOGS/npm-build.log" 2>&1
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then set_gate embedded-dist fail "npm run build: $(why "$rc" "$LOGS/npm-build.log")"
          elif [ ! -d "$D/dist" ]; then set_gate embedded-dist fail "npm run build left no dashboard/dist"
          else
            # The committed artifact, extracted on its own (never mounted).
            fresh "$H" "$TMP/embedded" adapter/dashboard/dist
            mkdir -p "$TMP/embedded/adapter/dashboard/dist"
            diff -rq "$D/dist" "$TMP/embedded/adapter/dashboard/dist" > "$TMP/dist.diff" 2>&1 || true
            if [ -s "$TMP/dist.diff" ]; then
              set_gate embedded-dist fail "adapter/dashboard/dist is stale (rebuild with npm run build and copy): $(sed -e "s|$D/||g" -e "s|$TMP/embedded/||g" "$TMP/dist.diff" | head -n 10 | tr '\n' ';')"
            else
              set_gate embedded-dist pass "the committed adapter/dashboard/dist matches a fresh build"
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
    skip_gate scripts no_script_change "samples/, scripts/ and tests/ not changed"
  else
    fresh "$H" "$SNAP"
    fails=""
    grep -E '^(samples|scripts|tests)/.*\.sh$' "$TMP/paths.head" > "$TMP/sh" || true
    if [ -s "$TMP/sh" ]; then
      set +e
      # shellcheck disable=SC2046 # one argument per file
      run_in "$SNAP" "$SNAP" shellcheck $(cat "$TMP/sh") > "$LOGS/shellcheck.log" 2>&1
      rc=$?
      set -e
      [ "$rc" -eq 0 ] || fails="$fails shellcheck: $(why "$rc" "$LOGS/shellcheck.log");"
    fi
    # The Makefile's suites: test-scripts (samples/**/*_test.bats) and
    # test-arb (every tests/arb/*.bats).
    ( cd "$SNAP" && { [ -d samples ] && find samples -name '*_test.bats' -type f
                      [ -d tests/arb ] && find tests/arb -name '*.bats' -type f; } | sort ) > "$TMP/bats" || true
    if [ -s "$TMP/bats" ]; then
      set +e
      # shellcheck disable=SC2046 # one argument per file
      run_in "$SNAP" "$SNAP" bats $(cat "$TMP/bats") > "$LOGS/bats.log" 2>&1
      rc=$?
      set -e
      [ "$rc" -eq 0 ] || fails="$fails bats: $(why "$rc" "$LOGS/bats.log");"
    fi
    ( cd "$SNAP" && [ -d samples ] && find samples -name '*_test.sh' -type f | sort ) > "$TMP/shtests" || true
    while IFS= read -r t; do
      set +e
      run_in "$SNAP" "$SNAP" sh "$t" >> "$LOGS/sh-tests.log" 2>&1
      rc=$?
      set -e
      [ "$rc" -eq 0 ] || fails="$fails $t: exit $rc;"
    done < "$TMP/shtests"
    if [ -n "$fails" ]; then set_gate scripts fail "${fails# }"
    elif [ ! -s "$TMP/sh" ] && [ ! -s "$TMP/bats" ] && [ ! -s "$TMP/shtests" ]; then
      set_gate scripts fail "scripts changed but no shell script or suite was found to check"
    else set_gate scripts pass "shellcheck $(wc -l < "$TMP/sh" | tr -d ' ') file(s), bats $(wc -l < "$TMP/bats" | tr -d ' ') suite(s), $(wc -l < "$TMP/shtests" | tr -d ' ') sh test(s)"; fi
  fi
fi

# --- format ----------------------------------------------------------------------
if want format; then
  if [ ! -s "$TMP/gofiles" ]; then
    skip_gate format no_go_file "no Go file changed"
  else
    fresh "$H" "$SNAP"
    set +e
    # shellcheck disable=SC2046 # one argument per file
    run_in "$SNAP" "$SNAP" gofmt -l $(cat "$TMP/gofiles") > "$TMP/gofmt.out" 2> "$LOGS/gofmt.log"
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
    skip_gate layering no_go_change "no Go file changed"
  elif [ -z "$MOD" ]; then
    set_gate layering fail "no module path in go.mod"
  elif ! tg cat-file -e "$H:domain" 2>/dev/null; then
    set_gate layering pass "no domain/ packages"
  else
    fresh "$H" "$SNAP"
    set +e
    run_in "$SNAP" "$SNAP" go list -e -f '{{.ImportPath}}{{range .Deps}} {{.}}{{end}}' ./domain/... > "$TMP/deps" 2> "$LOGS/go-list.log"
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

# --- sqlc tree -------------------------------------------------------------------
if want sqlc; then
  grep -E '^adapter/sqlite/generated/' "$TMP/paths" > "$TMP/gen" || true
  if [ ! -s "$TMP/gen" ]; then
    skip_gate sqlc no_generated_change "nothing under adapter/sqlite/generated/ changed"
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
  if [ -z "$SLICE_KEY" ]; then
    set_gate tamper fail "no approved slice (--slice-key): the tamper gate needs its scope and plan"
  else
    set +e
    printf '%s' "$IN" | sh "$HERE/tamper-gate.sh" --init-key "$INIT_KEY" --slice-key "$SLICE_KEY" \
      ${SHARED:+--shared-gate "$SHARED"} --findings-dir "$EV/tamper" "$B" "$H" > "$TMP/tamper.json" 2> "$LOGS/tamper.log"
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
fi

# --- wiring ----------------------------------------------------------------------
if want wiring; then
  if [ -z "$SLICE_KEY" ]; then
    skip_gate wiring not_a_slice "no --slice-key (not a slice run)"
  else
    printf '%s' "$SLICE" | jq -r '.root_tests // [] | .[]
      | if type == "object" then "\(.dir // "")\t\(.name // "")"
        elif type == "string" and test(":") then (split(":") | "\(.[0])\t\(.[1:] | join(":"))")
        else "\t\(.)" end' > "$TMP/roots"
    ENTRY="$(printf '%s' "$SLICE" | jq -r '.entry_point // "" | tostring')"
    EP="${ENTRY##*.}"
    werr=""
    if [ ! -s "$TMP/roots" ]; then
      werr="the approved slice names no root test"
    elif [ -z "$EP" ]; then
      werr="the approved slice names no entry_point"
    elif [ "$HEAD_OK" != true ]; then
      werr="no Go test results: $HEAD_ERR"
    elif [ -z "$MOD" ]; then
      werr="no module path in go.mod"
    else
      while IFS="$(printf '\t')" read -r d n; do
        d="${d#./}"; d="${d%/}"
        if [ -z "$d" ] || [ -z "$n" ]; then werr="$werr root test without its package: $n;"; continue; fi
        if [ "$d" = . ]; then pkg="$MOD"; else pkg="$MOD/$d"; fi
        st="$(jq -r --arg p "$pkg" --arg n "$n" '(.tests[$p] // {})[$n] // "absent"' "$TMP/go-test.res")"
        if [ "$st" != pass ]; then werr="$werr $d:$n $st in $pkg;"; continue; fi
        # The root test's own body must reference the entry point.
        if [ "$d" = . ]; then spec=':(glob)*_test.go'; else spec=":(glob)$d/*_test.go"; fi
        f="$(tg grep -l -E "^func $n\\(" "$H" -- "$spec" 2>/dev/null | head -n 1 | sed "s|^$H:||")" || true
        if [ -z "$f" ]; then werr="$werr $d:$n has no func in $d;"; continue; fi
        if ! tg show "$H:$f" | awk -v n="$n" -v e="$EP" '
             function idc(c) { return c ~ /[A-Za-z0-9_]/ }
             index($0, "func " n "(") == 1 { inb = 1 }
             inb { s = $0
                   while ((i = index(s, e)) > 0) {
                     b = (i == 1) ? "" : substr(s, i - 1, 1); a = substr(s, i + length(e), 1)
                     if (!idc(b) && !idc(a)) { f = 1; exit }
                     s = substr(s, i + 1) }
                   if ($0 ~ /^}/) inb = 0 }
             END { exit f ? 0 : 1 }'; then
          werr="$werr $d:$n does not reference the entry point $ENTRY;"
        fi
      done < "$TMP/roots"
    fi
    if [ -n "$werr" ]; then set_gate wiring fail "${werr# }"
    else set_gate wiring pass "root test(s) passed in their packages and drive $ENTRY: $(tr '\t\n' ': ' < "$TMP/roots")"; fi
  fi
fi

# --- secrets (last: it scans this run's logs) ------------------------------------
if want secrets; then
  # Records: where<TAB>line<TAB>text for added diff lines and every log line.
  tg diff --no-ext-diff --no-textconv --no-color --no-renames -U0 --diff-filter=d "$B" "$H" -- |
    awk '/^\+\+\+ / { f = substr($0, 5); sub(/^b\//, "", f); next }
         /^--- / { next }
         /^@@ / { split($3, a, ","); n = substr(a[1], 2) + 0; next }
         /^\+/ { printf "%s\t%d\t%s\n", f, n, substr($0, 2); n++ }' > "$TMP/rec.tsv"
  find "$LOGS" -type f | sort > "$TMP/logfiles"
  while IFS= read -r f; do
    awk -v w="log:${f#"$LOGS"/}" '{ printf "%s\t%d\t%s\n", w, NR, $0 }' "$f" >> "$TMP/rec.tsv"
  done < "$TMP/logfiles"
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

# --- summary (the evidence) ----------------------------------------------------
END="$(date +%s)"
jq -n --slurpfile G "$TMP/gates.ndjson" --slurpfile N "$TMP/new.json" --arg order "$ALL_GATES" \
  --arg only "$ONLY" --arg tier "$TIER" --arg b "$B" --arg h "$H" --arg runner "$RUNNER_KIND" --arg run "$INIT_RUN" \
  --argjson judge "$JUDGE" --arg blp "$BL_PATH" --argjson blr "$BL_RECORDED" --argjson bln "$NEED_BASE" \
  --arg sem "$SEM" --argjson lim "$SEM_LIMIT" --argjson wg "$WAIT_GO" --argjson wr "$WAIT_RACE" \
  --argjson wd "$WAIT_DASH" --argjson wb "$WAIT_BASE" --arg ev "$EV" --argjson dur "$((END - START))" \
  --arg slice "$SLICE_KEY" '
  ($G | map({key: .name, value: {status, reason, detail}}) | from_entries) as $m
  | ($order | split(" ")) as $o
  | ($o | map(select($m[.].status == "fail"))) as $failed
  | { verdict: (if ($failed | length) > 0 then "fail" elif $only != "" then "partial" else "pass" end),
      partial: ($only != ""),
      tier: $tier, base_sha: $b, head_sha: $h, run_id: $run, runner: $runner,
      slice_run: ($slice != ""),
      gates: (reduce $o[] as $k ({}; .[$k] = ($m[$k] // {status: "skipped", reason: "not_selected", detail: "not run"}))),
      failed: $failed,
      new_failures: $N[0],
      judge_required: $judge,
      baseline: {sha: $b, source: (if $bln then "trusted_root" else null end),
                 path: (if $bln then $blp else null end), recorded: $blr},
      semaphore: {path: $sem, limit: $lim,
                  wait_seconds: {baseline: $wb, go: $wg, race: $wr, dashboard: $wd},
                  total_wait_seconds: ($wb + $wg + $wr + $wd)},
      evidence_dir: $ev,
      duration_seconds: $dur }' > "$TMP/summary.json"

cp "$TMP/summary.json" "$EV/summary.json.tmp.$$"
mv -f "$EV/summary.json.tmp.$$" "$EV/summary.json"
cat "$TMP/summary.json"
