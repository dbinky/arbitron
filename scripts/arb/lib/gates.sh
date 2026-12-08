#!/bin/sh
# gates.sh: the ARB gates (design §6). Runs every deterministic check on one
# commit and emits ONE JSON summary; the pass/fail verdict of a pass comes only
# from here, and a failing gate is never waived.
#
#   gates.sh --init-key <key> [--slice-key <key>] [--shared-gate <path>]
#            [--only <gate>[,<gate>...]]                 check mode (default)
#   gates.sh --init-key <key> --record-baseline [--baseline-sha <sha>]
#            [--replace]                                 ARB-baseline
#   gates.sh --init-key <key> --record-judge --judge-key <key>
#            --doer-family <family> --judge-family <family>
#
# TRUST (trust.sh). Everything that decides the verdict is trusted: the
# arguments (owner-authored, in the manifest), the init node's output
# (--init-key: work_dir, workspace, base_sha, target, run_id, repo_url) and
# files under the trusted root ${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}. The
# slice object at --slice-key only NAMES the approved plan (plan_sha256);
# scope, root_tests and entry_point come from the record slice-check.sh
# wrote for this run (trust.sh arb_load_plan), which must be a pass. A slice
# with no such record fails tamper and wiring. Nothing else on stdin is trusted:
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
#                  test passes. Results must be complete: every package `go
#                  list ./...` names on the same snapshot has a final result
#                  (a failing go list, or none, fails), every started test
#                  finished, and the results agree with go test's exit
#                  status. A missing baseline is recorded first, from a
#                  snapshot of base_sha, into <trusted root>/baselines/<base>.json.
#   race           go test -race at R2/R3 on every package the change reaches:
#                  the directory of each added, modified or DELETED Go file,
#                  and every package when go.mod/go.sum changed or a
#                  package directory went away. Judged against the
#                  baseline's own race section (recorded per package, from
#                  base_sha, on first need; merged under flock so concurrent
#                  runs keep each other's coverage); the ordinary baseline
#                  never excuses a race failure
#   dashboard      when dashboard/ or the embedded dist changed: the
#                  dependencies are prepared ONCE, by npm ci --ignore-scripts
#                  --offline in a snapshot holding only package.json and the
#                  lock file, then made read-only; npx tsc --noEmit and npx
#                  vitest run each get a FRESH snapshot whose node_modules
#                  links into them (the runner mounts them read-only), so a
#                  check can change neither the sources nor the tools a later
#                  check uses
#   embedded-dist  the same prepared dependencies, a fresh snapshot, and npm
#                  run build from an empty dashboard/dist; the output must
#                  equal adapter/dashboard/dist as committed at the head
#                  (extracted separately, never mounted). Both trees hold
#                  only regular files and directories (a symlink or special
#                  file fails, and diff never dereferences); a comparison
#                  error fails
#   scripts        shellcheck on changed *.sh; bats on samples/**/*_test.bats
#                  and every tests/arb/*.bats (the Makefile's suites); sh on
#                  samples/**/*_test.sh; when samples/, scripts/ or tests/
#                  changed. The suites are listed from the commit itself; a
#                  listing error, or no suite at all, fails (shellcheck alone
#                  never passes)
#   format         gofmt -l on the changed Go files
#   layering       no domain/ package depends on adapter/ or cmd/
#   sqlc           adapter/sqlite/generated/ changes only in <q>.sql.go for a
#                  changed queries/<q>.sql, plus models.go and db.go when a
#                  migration or query changed
#   secrets        no credential-shaped string on a line ANY outgoing commit
#                  adds (each commit against its first parent, so text added
#                  and removed again is still caught), in any outgoing commit
#                  message, or in this run's logs (findings name
#                  file@commit:line, never the text)
#   tamper         the sibling tamper-gate.sh with the approved plan: a
#                  forced void fails; judgeable findings pass and set
#                  judge_required (resolved by --record-judge). Without
#                  --slice-key or a shared gate it fails closed.
#   wiring         each root test of the approved plan passed in ITS package
#                  and its function body, with comments and string literals
#                  removed, uses the plan's entry_point: called, or followed
#                  by "{", "." or "[". A qualified entry point pkg.Name must
#                  be written pkg.Name unless the test is in package pkg.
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
# RECORD-BASELINE MODE runs the full Go suite on a fresh snapshot of the init
# base_sha, or of --baseline-sha, which must equal the target branch's tip
# fetched from repo_url, and writes <trusted root>/baselines/<sha>.json. It
# never records the work tree's HEAD. An existing baseline is never
# overwritten without --replace (exit 3). stdout: {sha, path, packages,
# failed_packages, tests, failed_tests, semaphore_wait_seconds}. Exit 1 when
# the results are missing or incomplete.
#
# RECORD-JUDGE MODE reads the tamper judge's rulings ({rulings: [{id,
# legitimate}]}) from the node output --judge-key names, checks them against
# the evidence's tamper/findings.json for the HEAD commit, and writes
# evidence/<run_id>/<head>/judge.json {sha, verdict: pass|void, judgeable,
# rulings, findings_sha256, doer_family, judge_family, void_reason}.
# void_reason (null on pass) is same_family | force_void | incomplete |
# rejected: same_family and incomplete are faults of the judge. pass needs a
# legitimate ruling for every judgeable finding and no forced void. The two
# families are manifest arguments (required); finalize-pr.sh refuses a judge
# of the doer's own family. stdout: that object. Exit 3 when there is no
# evidence for HEAD. The rulings are an LLM verdict, trusted as such by
# design: a judge can only clear JUDGEABLE findings (or void a pass); no
# ruling waives a failing script gate or a forced void.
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
BL_SHA_ARG=""
REPLACE=false
DOER_FAM=""
JUDGE_FAM=""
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
    --baseline-sha) [ $# -ge 2 ] || die "--baseline-sha needs a commit"; BL_SHA_ARG="$2"; shift ;;
    --replace) REPLACE=true ;;
    --doer-family) [ $# -ge 2 ] || die "--doer-family needs a family"; DOER_FAM="$2"; shift ;;
    --judge-family) [ $# -ge 2 ] || die "--judge-family needs a family"; JUDGE_FAM="$2"; shift ;;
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
# The prepared dashboard dependencies are made read-only; restore write
# permission before removing them.
trap 'chmod -R u+w "$TMP" 2>/dev/null; rm -rf "$TMP"' EXIT HUP INT TERM

arb_sync || fail "$ARB_ERR"
H="$ARB_HEAD"
EV="$TR/evidence/$INIT_RUN/$H"
arb_evidence_lock || fail "$ARB_ERR"

# =========================================================================
# Record-judge mode
# =========================================================================
if [ "$MODE" = judge ]; then
  [ -n "$JUDGE_KEY" ] || die "--judge-key not given"
  [ -n "$DOER_FAM" ] && [ -n "$JUDGE_FAM" ] || die "--doer-family and --judge-family are required (manifest arguments)"
  [ -f "$EV/summary.json" ] && [ -f "$EV/tamper/findings.json" ] || refuse "no gate evidence for $H: run the gates first"
  FSHA="$(arb_sha256 < "$EV/tamper/findings.json")" || fail "cannot hash the findings"
  RULINGS="$(arb_getpath "$IN" "$JUDGE_KEY" | jq -c 'if type == "object" and (.rulings | type) == "array" then .rulings else null end')"
  jq -n --arg h "$H" --argjson r "$RULINGS" --slurpfile F "$EV/tamper/findings.json" \
     --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg fs "$FSHA" --arg df "$DOER_FAM" --arg jf "$JUDGE_FAM" '
    def fam: (. // "") | tostring | ascii_downcase | gsub("^\\s+|\\s+$"; "");
    ($F[0].findings // [] | map(select(.judgeable) | .id)) as $need
    # Every ruling must be {id: string, legitimate: boolean}; anything else
    # is a malformed reply (a fault of the judge), never read field by field.
    | ($r != null and all($r[]; type == "object" and (.id | type) == "string"
                                  and (.legitimate | type) == "boolean")) as $wellformed
    | (if $wellformed then $r else [] end) as $rs
    | { sha: $h, recorded_at: $at,
        verdict: (if $wellformed and ($F[0].force_void | not)
                     and ($df | fam) != "" and ($jf | fam) != "" and ($df | fam) != ($jf | fam)
                     and all($need[]; . as $id | any($rs[]; (.id == $id) and (.legitimate == true)))
                     and all($rs[]; . as $x | any($need[]; . == $x.id))
                  then "pass" else "void" end),
        judgeable: $need, rulings: $rs, findings_sha256: $fs,
        doer_family: $df, judge_family: $jf }
    # Why a void, so a workflow can tell a fault of the judge from one of
    # the doer: same_family and incomplete (no rulings, a judgeable finding
    # unruled, or a ruling for no judgeable finding) are the judge faults;
    # rejected (a judgeable finding ruled illegitimate) and force_void are
    # faults of the pass.
    | . + {void_reason: (if .verdict == "pass" then null
        elif $F[0].force_void then "force_void"
        elif ($df | fam) == "" or ($jf | fam) == "" or ($df | fam) == ($jf | fam) then "same_family"
        elif ($wellformed | not) or any($need[]; . as $id | all($rs[]; .id != $id))
             or any($rs[]; . as $x | all($need[]; . != $x.id)) then "incomplete"
        else "rejected" end)}' > "$TMP/judge.json"
  cp "$TMP/judge.json" "$EV/judge.json.tmp.$$"
  mv -f "$EV/judge.json.tmp.$$" "$EV/judge.json"
  cat "$TMP/judge.json"
  exit 0
fi

# run_files <list> <cmd> [args...]: run <cmd> [args...] <file>... in the
# snapshot, one argument per line of <list>, each passed literally: split on
# newlines only, never globbed. (Changed paths with a control character,
# newline included, are refused upstream.)
run_files() {
  _list="$1"; shift
  (
    set -f
    IFS='
'
    # shellcheck disable=SC2046 # split on newlines only, globbing off
    run_in "$SNAP" "$SNAP" "$@" $(cat "$_list")
  )
}

# run_in <root> <cwd> <cmd> [args...]: run branch code through the runner.
# Exit 127: tool missing (host). Exit 126: runner missing.
run_in() {
  _root="$1"; _cwd="$2"; shift 2
  if [ "$RUNNER_KIND" = host ]; then
    command -v "$1" >/dev/null 2>&1 || { echo "gates: $1: command not found" >&2; return 127; }
    (cd "$_cwd" && "$@") 9>&- 6>&-
  else
    [ -f "$RUNNER" ] || { echo "gates: gate runner not found: $RUNNER" >&2; return 126; }
    ARB_GATE_RO="${RO_MOUNT:-}" sh "$RUNNER" "$_root" "$_cwd" "$@" 9>&- 6>&-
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

# go_list <root> <out> <name>: the import path of every package of the module
# in a snapshot (go list ./...), one per line. Sets SUITE_ERR and returns 1
# when go list fails or finds none.
go_list() {
  _lrc=0
  run_in "$1" "$1" go list -f '{{.ImportPath}}' ./... > "$2.raw" 2> "$LOGS/go-list.$3.log" || _lrc=$?
  if [ "$_lrc" -ne 0 ]; then SUITE_ERR="go list ./...: $(why "$_lrc" "$LOGS/go-list.$3.log")"; return 1; fi
  grep -v '^[[:space:]]*$' "$2.raw" | sort -u > "$2" || true
  [ -s "$2" ] || { SUITE_ERR="go list ./... found no package"; return 1; }
}

# pkg_paths <dirs-file>: the import paths of ./dir lines.
pkg_paths() { awk -v m="$MOD" '{ d = $0; sub(/^\.\/?/, "", d); print (d == "" ? m : m "/" d) }' "$1"; }

# go_suite <root> <cwd> <name> <expected> <args...>: go test -json under the
# semaphore, logged to $LOGS/<name>.json; results in $TMP/<name>.res. Every
# package in the <expected> file (import paths) must have a final result.
# Sets SUITE_WAIT and SUITE_ERR. Returns 0 with complete, consistent
# results; 1 otherwise; 2 on a semaphore problem.
go_suite() {
  _r="$1"; _c="$2"; _n="$3"; _exp="$4"; shift 4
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
  jq -Rn --slurpfile r "$TMP/$_n.res" '[inputs | select(. != "") | select(($r[0].packages[.] // null) == null)]' \
    "$_exp" > "$TMP/$_n.missing"
  if [ "$(jq length "$TMP/$_n.missing")" -gt 0 ]; then
    SUITE_ERR="go test reported no result for expected package(s): $(jq -r '.[0:10] | join(", ")' "$TMP/$_n.missing") ($(why "$_rc" "$LOGS/$_n.stderr"))"
    return 1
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

# bl_lock <baseline-path> / bl_unlock: an exclusive flock on <path>.lock (fd 8)
# around every read-modify-write of a baseline.
bl_lock() {
  command -v flock >/dev/null 2>&1 || { BL_LOCK_ERR="flock not found (needed to update a baseline)"; return 1; }
  exec 8>>"$1.lock" || { BL_LOCK_ERR="cannot open $1.lock"; return 1; }
  flock 8 || { exec 8>&-; BL_LOCK_ERR="cannot lock $1"; return 1; }
}
bl_unlock() { exec 8>&-; }

# =========================================================================
# Record-baseline mode
# =========================================================================
if [ "$MODE" = record ]; then
  LOGS="$TMP/logs"
  mkdir -p "$LOGS" "$BL_DIR"
  if [ -n "$BL_SHA_ARG" ]; then
    arb_fetch_target || fail "$ARB_ERR"
    TIP="$(tg rev-parse --verify -q 'refs/arb/target^{commit}')" || fail "no tip for $INIT_TARGET"
    S="$(tg rev-parse --verify -q "$BL_SHA_ARG^{commit}" 2>/dev/null || true)"
    [ -n "$S" ] && [ "$S" = "$TIP" ] || refuse "--baseline-sha $BL_SHA_ARG is not the tip of $INIT_TARGET ($TIP)"
  else
    S="$(tg rev-parse --verify -q "$INIT_BASE^{commit}")" || refuse "the init base $INIT_BASE is not a commit"
  fi
  OUT="$BL_DIR/$S.json"
  [ "$REPLACE" = true ] || [ ! -e "$OUT" ] || refuse "a baseline of $S already exists (--replace to overwrite it)"
  MOD="$(tg show "$S:go.mod" 2>/dev/null | awk '$1 == "module" { print $2; exit }' || true)"
  fresh "$S" "$TMP/snap-base"
  go_list "$TMP/snap-base" "$TMP/baseline.pkgs" baseline || fail "$SUITE_ERR"
  set +e
  go_suite "$TMP/snap-base" "$TMP/snap-base" baseline "$TMP/baseline.pkgs" ./...
  rc=$?
  set -e
  [ "$rc" -eq 0 ] || fail "$SUITE_ERR"
  write_baseline "$TMP/baseline.res" "$S" "$TMP/new-baseline.json"
  bl_lock "$OUT" || fail "$BL_LOCK_ERR"
  if [ "$REPLACE" != true ] && [ -e "$OUT" ]; then bl_unlock; refuse "a baseline of $S appeared meanwhile (--replace to overwrite it)"; fi
  mv -f "$TMP/new-baseline.json" "$OUT"
  bl_unlock
  jq --arg p "$OUT" --argjson w "$SUITE_WAIT" \
    '{sha, path: $p, packages: .summary.packages, failed_packages: .summary.failed_packages,
      tests: .summary.tests, failed_tests: .summary.failed_tests, semaphore_wait_seconds: $w}' "$OUT"
  exit 0
fi

arb_dirty > "$TMP/dirty" || refuse "$ARB_ERR"
DIRTY="$(head -n 20 "$TMP/dirty" | tr '\n' ' ')"
[ -z "$DIRTY" ] || refuse "the work tree has uncommitted changes (commit or discard them): $DIRTY"

# =========================================================================
# Check mode
# =========================================================================
IN_TIER="$(get tier)"
case "$IN_TIER" in ''|R1|R2|R3) ;; *) die "tier must be R1, R2 or R3: $IN_TIER" ;; esac

# The approved plan (trust.sh): only a pass record of this run counts.
PLAN_OK=false; PLAN_ERR=""; PLAN_SHA=""
echo '{}' > "$TMP/plan.json"
if [ -n "$SLICE_KEY" ]; then
  SLICE="$(arb_getpath "$IN" "$SLICE_KEY")"
  if arb_load_plan "$SLICE" "$TMP"; then PLAN_OK=true; else PLAN_ERR="$ARB_ERR"; PLAN_SHA=""; fi
fi

arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$H" || refuse "$ARB_ERR"
B="$INIT_BASE"

rm -rf "$EV"
mkdir -p "$EV/logs"
LOGS="$EV/logs"
SNAP="$TMP/snap"

arb_names "$TMP/paths" --no-ext-diff --no-textconv --no-renames "$B" "$H" -- || die "$ARB_ERR"
arb_names "$TMP/paths.head" --no-ext-diff --no-textconv --no-renames --diff-filter=d "$B" "$H" -- || die "$ARB_ERR"

jq -Rn '{paths: [inputs]}' "$TMP/paths" | sh "$HERE/risk.sh" > "$TMP/risk.json" || die "risk.sh failed"
TIER="$(jq -r '.tier' "$TMP/risk.json")"
case "$IN_TIER$TIER" in R3*|*R3) TIER=R3 ;; R2*|*R2) TIER=R2 ;; esac

grep -E '\.go$' "$TMP/paths.head" | grep -vE '(^|/)(testdata|vendor)/' > "$TMP/gofiles" || true
awk '{ d = $0; if (sub(/\/[^\/]*$/, "", d) == 0) d = "."; else d = "./" d; print d }' "$TMP/gofiles" | sort -u > "$TMP/pkgs"
# Race reaches every changed Go file's package, deleted files included; a
# module change, or a package directory gone at head, reaches every package.
grep -E '\.go$' "$TMP/paths" | grep -vE '(^|/)(testdata|vendor)/' |
  awk '{ d = $0; if (sub(/\/[^\/]*$/, "", d) == 0) d = "."; else d = "./" d; print d }' | sort -u > "$TMP/race.touched" || true
RACE_ALL=false
grep -qE '(^|/)go\.(mod|sum)$' "$TMP/paths" && RACE_ALL=true
: > "$TMP/race.dirs"
while IFS= read -r d; do
  if [ "$d" = . ] || [ "$(tg cat-file -t "$H:${d#./}" 2>/dev/null || true)" = tree ]; then
    printf '%s\n' "$d" >> "$TMP/race.dirs"
  else
    RACE_ALL=true
  fi
done < "$TMP/race.touched"
GO_CHANGED=false
grep -qE '(\.go|(^|/)go\.(mod|sum))$' "$TMP/paths" && GO_CHANGED=true
DASH_CHANGED=false
grep -qE '^(dashboard/|adapter/dashboard/dist/)' "$TMP/paths" && DASH_CHANGED=true
SCRIPTS_CHANGED=false
grep -qE '^(samples/|scripts/|tests/)' "$TMP/paths" && SCRIPTS_CHANGED=true
MOD="$(tg show "$H:go.mod" 2>/dev/null | awk '$1 == "module" { print $2; exit }' || true)"

# head_pkgs: $TMP/head.pkgs from go list on a fresh snapshot of the head
# (once). Returns 1 with SUITE_ERR set.
HEAD_PKGS_DONE=""
head_pkgs() {
  [ -z "$HEAD_PKGS_DONE" ] || return "$HEAD_PKGS_DONE"
  fresh "$H" "$TMP/snap-list"
  if go_list "$TMP/snap-list" "$TMP/head.pkgs" head; then HEAD_PKGS_DONE=0; else HEAD_PKGS_DONE=1; HEAD_PKGS_ERR="$SUITE_ERR"; fi
  return "$HEAD_PKGS_DONE"
}

: > "$TMP/gates.ndjson"
# set_gate <name> <status> <detail> [<reason>]
set_gate() { jq -nc --arg n "$1" --arg s "$2" --arg d "$3" --arg r "${4:-}" '{name:$n, status:$s, detail:$d, reason:(if $r == "" then null else $r end)}' >> "$TMP/gates.ndjson"; }
skip_gate() { set_gate "$1" skipped "$3" "$2"; }
selected() { [ -z "$ONLY" ] || case ",$ONLY," in *",$1,"*) return 0 ;; *) return 1 ;; esac; }
# want <gate>: selected; otherwise record it as skipped.
want() { if selected "$1"; then return 0; fi; skip_gate "$1" not_selected "not selected (--only)"; return 1; }

WAIT_GO=0; WAIT_RACE=0; WAIT_DASH=0; WAIT_BASE=0
# The dashboard's per-check outcomes and per-file and per-case Vitest results
# (decision 0032), for the summary's dashboard_tests: tsc pass|fail|not_run;
# vitest pass|fail (exit 1: tests failed, reporters finished)|error (any
# other exit)|not_run; report present|missing|invalid; files {path: status};
# cases {path: {key: status|"duplicate"}}; typed [path], the committed
# dashboard test files a passing tsc checked (its --listFiles).
DT_TSC=not_run; DT_VITEST=not_run; DT_REPORT=missing
printf '{}\n' > "$TMP/dt-files.json"; printf '{}\n' > "$TMP/dt-cases.json"; echo '[]' > "$TMP/dt-typed.json"
printf '{}\n' > "$TMP/dt-uses.json"; echo null > "$TMP/dt-flags.json"; echo null > "$TMP/dt-inputs.json"; echo '[]' > "$TMP/dt-globs.json"; echo '{}' > "$TMP/dt-alone.json"; echo '{}' > "$TMP/dt-base.json"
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

# What wiring reads, from the approved plan's roots: a Go root needs HEAD's
# Go results, a Vitest root the dashboard evidence. With --only, selecting
# wiring for a plan with a Vitest root also runs the dashboard gate (its
# evidence is wiring's input); a plan with only Vitest roots runs no Go
# suite for wiring. An unreadable plan keeps the Go schedule (wiring then
# fails on the plan).
PLAN_VROOT=false; PLAN_GOROOT=false
if [ "$PLAN_OK" = true ]; then
  while IFS="$(printf '\t')" read -r _d _f; do
    _d="${_d#./}"; _d="${_d%/}"
    if arb_is_vitest_root "$_d" "$_f"; then PLAN_VROOT=true; else PLAN_GOROOT=true; fi
  done <<EOF_ROOTS
$(jq -r '.root_tests // [] | .[]
    | if type == "object" then "\(.dir // "")\t\(.name // "")"
      elif type == "string" and test(":") then (split(":") | "\(.[0])\t\(.[1:] | join(":"))")
      else "\t\(.)" end' "$TMP/plan.json")
EOF_ROOTS
fi
if [ -n "$ONLY" ] && [ -n "$SLICE_KEY" ] && [ "$PLAN_VROOT" = true ] && selected wiring && ! selected dashboard; then
  ONLY="$ONLY,dashboard"
fi

# --- baseline (trusted root only) ----------------------------------------
NEED_HEAD=false; NEED_BASE=false
selected go-tests && { NEED_HEAD=true; NEED_BASE=true; }
if selected wiring && [ -n "$SLICE_KEY" ] && { [ "$PLAN_GOROOT" = true ] || [ "$PLAN_OK" != true ]; }; then NEED_HEAD=true; fi
if selected race && [ "$TIER" != R1 ] && { [ -s "$TMP/race.dirs" ] || [ "$RACE_ALL" = true ]; }; then NEED_BASE=true; fi

BL_PATH="$BL_DIR/$B.json"; BL_RECORDED=false; BL_ERR=""
if [ "$NEED_BASE" = true ]; then
  mkdir -p "$BL_DIR"
  if [ ! -f "$BL_PATH" ]; then
    fresh "$B" "$TMP/snap-base"
    if ! go_list "$TMP/snap-base" "$TMP/baseline.pkgs" baseline; then
      BL_ERR="could not record the baseline at $B: $SUITE_ERR"
    else
      set +e
      go_suite "$TMP/snap-base" "$TMP/snap-base" baseline "$TMP/baseline.pkgs" ./...
      rc=$?
      set -e
      WAIT_BASE="$SUITE_WAIT"
      if [ "$rc" -ne 0 ]; then
        BL_ERR="could not record the baseline at $B: $SUITE_ERR"
      else
        write_baseline "$TMP/baseline.res" "$B" "$TMP/new-baseline.json"
        if bl_lock "$BL_PATH"; then
          # A concurrent run may have recorded it meanwhile: keep theirs.
          if [ ! -f "$BL_PATH" ]; then mv -f "$TMP/new-baseline.json" "$BL_PATH"; BL_RECORDED=true; fi
          bl_unlock
        else
          BL_ERR="$BL_LOCK_ERR"
        fi
      fi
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
  if ! head_pkgs; then
    HEAD_ERR="$HEAD_PKGS_ERR"
  else
    fresh "$H" "$SNAP"
    set +e
    go_suite "$SNAP" "$SNAP" go-test "$TMP/head.pkgs" ./...
    rc=$?
    set -e
    WAIT_GO="$SUITE_WAIT"
    if [ "$rc" -eq 0 ]; then HEAD_OK=true; else HEAD_ERR="$SUITE_ERR"; fi
  fi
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
  RACE_ERR=""
  if [ "$TIER" = R1 ]; then
    skip_gate race tier_r1 "tier R1"
  elif [ ! -s "$TMP/race.dirs" ] && [ "$RACE_ALL" != true ]; then
    skip_gate race no_go_package "no Go package touched"
  elif [ -n "$BL_ERR" ]; then
    set_gate race fail "$BL_ERR"
  else
    if [ "$RACE_ALL" = true ]; then
      if head_pkgs; then
        awk -v m="$MOD" '$0 == m { print "."; next } index($0, m "/") == 1 { print "./" substr($0, length(m) + 2) }' \
          "$TMP/head.pkgs" | sort -u > "$TMP/race.dirs"
        [ -s "$TMP/race.dirs" ] || RACE_ERR="no package of module $MOD to race"
      else
        RACE_ERR="$HEAD_PKGS_ERR"
      fi
    fi
    if [ -z "$RACE_ERR" ]; then
      # Record the race baseline for packages it does not cover yet.
      jq -r '(.race.covered // [])[]' "$BL_PATH" | sort -u > "$TMP/race.covered"
      comm -23 "$TMP/race.dirs" "$TMP/race.covered" > "$TMP/race.missing"
    fi
    if [ -z "$RACE_ERR" ] && [ -s "$TMP/race.missing" ]; then
      : > "$TMP/race.atbase"
      while IFS= read -r d; do
        if [ "$d" = . ] || [ "$(tg cat-file -t "$B:${d#./}" 2>/dev/null || true)" = tree ]; then printf '%s\n' "$d" >> "$TMP/race.atbase"; fi
      done < "$TMP/race.missing"
      echo '{"packages":{},"tests":{}}' > "$TMP/race-base.res"
      if [ -s "$TMP/race.atbase" ]; then
        fresh "$B" "$TMP/snap-base"
        pkg_paths "$TMP/race.atbase" > "$TMP/race-base.exp"
        set +e
        # shellcheck disable=SC2046 # one argument per package
        go_suite "$TMP/snap-base" "$TMP/snap-base" race-base "$TMP/race-base.exp" -race $(cat "$TMP/race.atbase")
        rc=$?
        set -e
        WAIT_BASE=$((WAIT_BASE + SUITE_WAIT))
        [ "$rc" -eq 0 ] || RACE_ERR="could not record the race baseline at $B: $SUITE_ERR"
      fi
      if [ -z "$RACE_ERR" ]; then
        # Read-merge-write under the lock: a concurrent run's coverage stays.
        if bl_lock "$BL_PATH"; then
          jq --slurpfile r "$TMP/race-base.res" --rawfile m "$TMP/race.missing" '
            .race = ((.race // {covered: [], packages: {}, tests: {}})
              | .covered = ((.covered + ($m | split("\n") | map(select(. != "")))) | unique)
              | .packages = (.packages + $r[0].packages)
              | .tests = (.tests * $r[0].tests))' "$BL_PATH" > "$BL_PATH.tmp.$$" &&
            mv -f "$BL_PATH.tmp.$$" "$BL_PATH" || RACE_ERR="cannot update the race baseline"
          bl_unlock
        else
          RACE_ERR="$BL_LOCK_ERR"
        fi
      fi
    fi
    if [ -n "$RACE_ERR" ]; then
      set_gate race fail "$RACE_ERR"
    else
      jq '.race // {packages: {}, tests: {}}' "$BL_PATH" > "$TMP/race.bl"
      fresh "$H" "$SNAP"
      pkg_paths "$TMP/race.dirs" > "$TMP/race.exp"
      set +e
      # shellcheck disable=SC2046 # one argument per package
      go_suite "$SNAP" "$SNAP" race "$TMP/race.exp" -race $(cat "$TMP/race.dirs")
      rc=$?
      set -e
      WAIT_RACE="$SUITE_WAIT"
      if [ "$rc" -ne 0 ]; then
        set_gate race fail "$SUITE_ERR"
      else
        new_failures "$TMP/race.bl" "$TMP/race.res" > "$TMP/race.new"
        n="$(jq length "$TMP/race.new")"
        if [ "$n" -gt 0 ]; then set_gate race fail "$n new failure(s) under -race vs the race baseline: $(jq -r '.[0:10] | join("; ")' "$TMP/race.new")"
        else set_gate race pass "go test -race on $(wc -l < "$TMP/race.dirs" | tr -d ' ') package(s)"; fi
        jq -s 'add | unique' "$TMP/new.json" "$TMP/race.new" > "$TMP/new2.json" && mv "$TMP/new2.json" "$TMP/new.json"
      fi
    fi
  fi
fi

# --- dashboard and embedded-dist -------------------------------------------------
# deps_prepare: npm ci --ignore-scripts --offline ONCE, in a snapshot holding
# only dashboard/package.json and the lock file; the result is made
# read-only. Sets DEPS (the node_modules) or DEPS_ERR.
DEPS=""; DEPS_ERR=""; DEPS_DONE=""
deps_prepare() {
  [ -z "$DEPS_DONE" ] || return "$DEPS_DONE"
  DEPS_DONE=1
  if ! arb_snapshot "$H" "$TMP/deps" dashboard/package.json dashboard/package-lock.json ||
     [ ! -f "$TMP/deps/dashboard/package.json" ]; then
    DEPS_ERR="cannot extract dashboard/package.json and its lock file"; return 1
  fi
  _drc=0
  run_in "$TMP/deps" "$TMP/deps/dashboard" npm ci --ignore-scripts --offline > "$LOGS/npm-ci.log" 2>&1 || _drc=$?
  if [ "$_drc" -ne 0 ]; then DEPS_ERR="npm ci --ignore-scripts --offline (packages missing from the cache?): $(why "$_drc" "$LOGS/npm-ci.log")"; return 1; fi
  if [ -L "$TMP/deps/dashboard/node_modules" ] || [ ! -d "$TMP/deps/dashboard/node_modules" ]; then
    DEPS_ERR="npm ci left no node_modules directory"; return 1
  fi
  chmod -R a-w "$TMP/deps" || { DEPS_ERR="cannot make the dependencies read-only"; return 1; }
  DEPS="$TMP/deps/dashboard/node_modules"
  DEPS_DONE=0
}
# deps_link <dashboard-dir>: a writable node_modules in a fresh snapshot whose
# every entry links into the read-only DEPS (tool caches may still be
# written beside them). The runner mounts $TMP/deps read-only (RO_MOUNT).
deps_link() {
  rm -rf "$1/node_modules" && mkdir -p "$1/node_modules" || return 1
  for _e in "$DEPS"/* "$DEPS"/.[!.]*; do
    [ -e "$_e" ] || [ -L "$_e" ] || continue
    ln -s "$_e" "$1/node_modules/$(basename "$_e")" || return 1
  done
}
# no_links <dir>...: prints the first symlink or special file under the dirs.
no_links() { find "$@" \( -type l -o \( ! -type f ! -type d \) \) -print 2>&1 | head -n 1; }

# dt_scan: every script file under HEAD's dashboard/src is read by
# vt-scan.cjs with the dashboard's own TypeScript, on a fresh snapshot (the
# script copied in after it is written). $TMP/dt-flags.json is {path:
# [flag]} for the flagged files, or null when the scan failed: repro-check
# and wiring treat null as no evidence.
dt_scan() {
  echo null > "$TMP/dt-flags.json"
  # A failed listing, or a name with a control character, leaves no scan.
  tg ls-tree -r -z --name-only "$H" -- dashboard/src > "$TMP/scanlist.z" 2>/dev/null || return 0
  [ "$(tr -d '\000' < "$TMP/scanlist.z" | LC_ALL=C tr -cd '[:cntrl:]' | wc -c)" -eq 0 ] || return 0
  tr '\000' '\n' < "$TMP/scanlist.z" | grep -E '\.(ts|tsx|js|jsx|mjs|cjs|mts|cts)$' | sed 's|^dashboard/||' > "$TMP/scanlist" || true
  fresh "$H" "$SNAP"
  deps_link "$D" || return 0
  rm -f "$D/.arb-vt-scan.cjs" "$D/.arb-vt-scan.list"
  cp "$HERE/vt-scan.cjs" "$D/.arb-vt-scan.cjs"; cp "$TMP/scanlist" "$D/.arb-vt-scan.list"
  set +e
  run_in "$SNAP" "$D" node .arb-vt-scan.cjs .arb-vt-scan.list > "$TMP/scan.out" 2> "$LOGS/vt-scan.log"
  _src=$?
  set -e
  [ "$_src" -eq 0 ] && [ "$(wc -l < "$TMP/scan.out" | tr -d ' ')" = 1 ] || return 0
  # A module the run saw call import.meta.glob is flagged "glob" too.
  jq -c --slurpfile g "$TMP/dt-globs.json" 'if type == "object" and all(.[]; type == "array" and all(.[]; type == "string"))
         then with_entries(.key |= "dashboard/" + .)
              | reduce $g[0][] as $f (.; .[$f] = (((.[$f] // []) + ["glob"]) | unique))
         else error("bad") end' "$TMP/scan.out" > "$TMP/dt-flags.n" 2>/dev/null &&
    mv "$TMP/dt-flags.n" "$TMP/dt-flags.json"
  return 0
}

# vt_trusted <dashboard dir>: the gates' own Vitest config, runner and
# reporter (vt-config.mjs, vt-runner.mjs, vt-reporter.mjs; decision 0033),
# copied into a fresh snapshot after it is written, so HEAD's tree cannot
# replace them; earlier outputs go first.
vt_trusted() {
  rm -f "$1/.arb-vitest.json" "$1/.arb-vt-tasks.json" "$1/.arb-vt-hits.jsonl" "$1/.arb-vt-runs.jsonl" \
        "$1/.arb-vt-config.mjs" "$1/.arb-vt-runner.mjs" "$1/.arb-vt-reporter.mjs"
  cp "$HERE/vt-config.mjs" "$1/.arb-vt-config.mjs"
  cp "$HERE/vt-runner.mjs" "$1/.arb-vt-runner.mjs"
  cp "$HERE/vt-reporter.mjs" "$1/.arb-vt-reporter.mjs"
}
# vt_tasks_ok <file>: the reporter's record has its shape (vt-reporter.mjs).
vt_tasks_ok() {
  jq -se 'length == 1 and (.[0] | type == "object" and .v == 4 and (.cases | type) == "array"
          and all(.cases[]; (.file | type) == "string" and (.titles | type) == "array"
                  and all(.titles[]; type == "string") and (.id | type) == "string"
                  and (.fails | type) == "boolean" and (.state | type) == "string"
                  and (.body == null or (.body | type) == "boolean") and (.hit | type) == "boolean"
                  and (.attempts | type) == "number" and (.concurrent | type) == "boolean")
          and (.edges | type) == "array" and all(.edges[]; type == "array" and length == 3 and all(.[]; type == "string"))
          and (.globs | type) == "array" and all(.globs[]; type == "string")
          and (.probed | type) == "number")' "$1" >/dev/null 2>&1
}
# dt_inputs <tasks>: $TMP/dt-globs.json, the modules whose source calls
# import.meta.glob or imports a computed specifier (from the full run's
# transform). What each root reads comes from its own run alone (dt_alone).
dt_inputs() {
  echo '[]' > "$TMP/dt-globs.json"
  jq -c '[.globs[] | select(startswith("src/")) | "dashboard/" + .] | unique' "$1" > "$TMP/dt-globs.n" 2>/dev/null &&
    mv "$TMP/dt-globs.n" "$TMP/dt-globs.json"
}

# dt_probe: for a slice run, each Vitest root of the approved plan runs
# again alone, on a fresh snapshot, with the plan's entry declaration probed
# (vt-config.mjs, vt-runner.mjs; decision 0033), --retry=0 and
# --maxConcurrency=1. $TMP/dt-uses.json maps each root to "uses" or why not:
#   no_entry_module       the plan names no entry_module
#   entry_not_production  entry_module is not a committed production module
#   probe_failed          the entry module has no one top-level function of
#                         that name (the run fails on it)
#   run_failed            the run did not exit 0
#   error                 no valid record of the run
#   no_cases              the root had no case
#   concurrent            a case ran concurrently (its probe window could
#                         overlap another's)
#   case_not_passed       a case did not pass as an ordinary case, in one
#                         attempt
#   no_hit                no passing case ran the entry declaration
# Wiring reads it; a root it lacks has no proven use.
dt_probe() {
  [ -n "$SLICE_KEY" ] && [ "$PLAN_OK" = true ] || return 0
  _ent="$(jq -r '.entry_point // "" | tostring' "$TMP/plan.json")"
  _n="${_ent##*.}"
  printf '%s\n' "$_n" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$' || return 0
  _em="$(jq -r '.entry_module // "" | tostring' "$TMP/plan.json")"
  jq -r '.root_tests // [] | .[]
    | if type == "object" then "\(.dir // "")\t\(.name // "")"
      elif type == "string" and test(":") then (split(":") | "\(.[0])\t\(.[1:] | join(":"))")
      else "\t\(.)" end' "$TMP/plan.json" > "$TMP/uroots"
  _sr="$(cd "$SNAP" && pwd -P)" || return 0
  while IFS="$(printf '\t')" read -r _d _f; do
    _d="${_d#./}"; _d="${_d%/}"
    arb_is_vitest_root "$_d" "$_f" || continue
    _res=error
    if [ -z "$_em" ]; then _res=no_entry_module
    elif ! arb_is_dash_production "$_em" || ! tg cat-file -e "$H:$_em" 2>/dev/null; then _res=entry_not_production
    else
      fresh "$H" "$SNAP"
      if deps_link "$D"; then
        vt_trusted "$D"
        set +e
        run_in "$SNAP" "$D" env ARB_ONLY="${_d#dashboard/}/$_f" ARB_ENTRY="${_em#dashboard/}" ARB_ENTRY_NAME="$_n" npx vitest run "${_d#dashboard/}/$_f" \
          --config ./.arb-vt-config.mjs --reporter=default --reporter=./.arb-vt-reporter.mjs \
          --includeTaskLocation --retry=0 --maxConcurrency=1 > "$LOGS/vitest-wiring.log" 2>&1
        _urc=$?
        set -e
        _k="$D/.arb-vt-tasks.json"
        if [ "$_urc" -ne 0 ]; then
          if grep -q 'arb-probe:' "$LOGS/vitest-wiring.log"; then _res=probe_failed; else _res=run_failed; fi
        elif [ -L "$_k" ] || [ ! -f "$_k" ] || ! vt_tasks_ok "$_k"; then _res=error
        else
          _res="$(jq -r --arg r1 "$SNAP/$_d/$_f" --arg r2 "$_sr/$_d/$_f" '
            [.cases[] | select(.file == $r1 or .file == $r2)] as $c
            # A case of any other file (a repository hook that widened the
            # include) ran in the same process: its state could have made
            # the hit, so the run is no evidence of the root alone.
            | if any(.cases[]; .file != $r1 and .file != $r2) then "foreign_cases"
              elif ($c | length) == 0 then "no_cases"
              elif any($c[]; .concurrent) then "concurrent"
              elif any($c[]; .state != "passed" or .fails or .attempts != 1) then "case_not_passed"
              elif any($c[]; .hit) then "uses"
              else "no_hit" end' "$_k" 2>/dev/null)" || _res=error
        fi
      fi
    fi
    jq --arg f "$_d/$_f" --arg r "$_res" '.[$f] = $r' "$TMP/dt-uses.json" > "$TMP/u.n" && mv "$TMP/u.n" "$TMP/dt-uses.json"
  done < "$TMP/uroots"
}

# dt_base: for a slice run, each Vitest root of the approved plan that
# exists at the base runs alone on a fresh base snapshot (the trusted
# config, runner and reporter). $TMP/dt-base.json maps each root to its
# cases' results at base ({titles-json: state}; a case recorded more than
# once, or retried, is "unverified"), {} for a root absent at base, or null
# when the base run gave no valid record. repro-check counts as reproduced
# only a case that did not already fail at base.
dt_base() {
  echo '{}' > "$TMP/dt-base.json"
  [ -n "$SLICE_KEY" ] && [ "$PLAN_OK" = true ] || return 0
  jq -r '.root_tests // [] | .[]
    | if type == "object" then "\(.dir // "")\t\(.name // "")"
      elif type == "string" and test(":") then (split(":") | "\(.[0])\t\(.[1:] | join(":"))")
      else "\t\(.)" end' "$TMP/plan.json" > "$TMP/broots"
  _sr="$(cd "$SNAP" && pwd -P)" || return 0
  while IFS="$(printf '\t')" read -r _d _f; do
    _d="${_d#./}"; _d="${_d%/}"
    arb_is_vitest_root "$_d" "$_f" || continue
    _bl="$(tg ls-tree "$B" -- "$_d/$_f")" || _bl=error
    if [ -z "$_bl" ]; then _v='{}'
    else
      _v=null
      if [ "$_bl" != error ]; then
        fresh "$B" "$SNAP"
        if deps_link "$D"; then
          vt_trusted "$D"
          set +e
          rm -f "$D/.arb-vitest-base.json"
          run_in "$SNAP" "$D" env ARB_ONLY="${_d#dashboard/}/$_f" npx vitest run "${_d#dashboard/}/$_f" --config ./.arb-vt-config.mjs --reporter=default \
            --reporter=json --outputFile.json=.arb-vitest-base.json \
            --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --maxConcurrency=1 > "$LOGS/vitest-base.log" 2>&1
          _brc=$?
          set -e
          _k="$D/.arb-vt-tasks.json"
          _bj="$D/.arb-vitest-base.json"
          if { [ "$_brc" -eq 0 ] || [ "$_brc" -eq 1 ]; } && [ ! -L "$_k" ] && [ -f "$_k" ] && vt_tasks_ok "$_k" &&
             [ ! -L "$_bj" ] && [ -f "$_bj" ]; then
            # Vitest's own report must hold exactly the cases the trusted
            # reporter recorded (a collected case without a record, a
            # focused one under CI say, proves nothing): else unknown.
            _jn="$(jq --arg r1 "$SNAP/$_d/$_f" --arg r2 "$_sr/$_d/$_f" '[.testResults[] | select(.name == $r1 or .name == $r2) | .assertionResults[]?] | length' "$_bj" 2>/dev/null)" || _jn=x
            _v="$(jq -c --arg r1 "$SNAP/$_d/$_f" --arg r2 "$_sr/$_d/$_f" --arg jn "$_jn" '
              # A case of any other file ran beside the root: no isolated
              # base run, unknown.
              if any(.cases[]; .file != $r1 and .file != $r2) then null else
              [.cases[] | select(.file == $r1 or .file == $r2)]
              # A root present at the base that yields no case (it failed to
              # collect) proves nothing about any case: unknown.
              | if length == 0 or ($jn | tostring) != (length | tostring) then null else
                  group_by(.titles | tojson)
                  # An expected failure (fails) reports the inverse of its
                  # assertion: unverified, never passed or failed.
                  | map({key: (.[0].titles | tojson), value: (if length != 1 or .[0].attempts != 1 or .[0].fails then "unverified" else .[0].state end)})
                  | from_entries end end' "$_k" 2>/dev/null)" || _v=null
            [ -n "$_v" ] || _v=null
          fi
        fi
      fi
    fi
    jq --arg f "$_d/$_f" --argjson v "$_v" '.[$f] = $v' "$TMP/dt-base.json" > "$TMP/b.n" && mv "$TMP/b.n" "$TMP/dt-base.json"
  done < "$TMP/broots"
}

# dt_alone: for a slice run, each Vitest root of the approved plan runs alone
# at HEAD on a fresh snapshot (trusted config, runner and reporter,
# --retry=0, --maxConcurrency=1), and everything that run loads is the
# root's: its setup files, helpers and data included (decision 0034: what
# the run reads is judged whole, never by who imports it).
# $TMP/dt-alone.json maps each root to
#   {loaded: [every dashboard/ module the run resolved, either end of an
#             edge], inputs: [every loaded module that is not a script, or
#             that something loads with a raw, url or inline query],
#    outside: [every resolved target outside dashboard/, other than
#              node_modules, and every directory the config listed],
#    cases: {titles as JSON: the case's reconciled state in this run}}
# or null when the run gave no valid record (exit other than 0 or 1).
dt_alone() {
  echo '{}' > "$TMP/dt-alone.json"
  [ -n "$SLICE_KEY" ] && [ "$PLAN_OK" = true ] || return 0
  [ -s "$TMP/broots" ] || return 0
  while IFS="$(printf '\t')" read -r _d _f; do
    _d="${_d#./}"; _d="${_d%/}"
    arb_is_vitest_root "$_d" "$_f" || continue
    _v=null
    fresh "$H" "$SNAP"
    if deps_link "$D"; then
      vt_trusted "$D"
      set +e
      run_in "$SNAP" "$D" env ARB_ONLY="${_d#dashboard/}/$_f" npx vitest run "${_d#dashboard/}/$_f" --config ./.arb-vt-config.mjs --reporter=default \
        --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --maxConcurrency=1 > "$LOGS/vitest-alone.log" 2>&1
      _arc=$?
      set -e
      _k="$D/.arb-vt-tasks.json"
      # The root itself ran: at least one case, every case from exactly
      # that file, by its absolute path in the snapshot (as given, or
      # resolved; a collection failure records none). A path that merely
      # ends the same way is another file.
      _sr="$(cd "$SNAP" && pwd -P)" || _sr="$SNAP"
      if { [ "$_arc" -eq 0 ] || [ "$_arc" -eq 1 ]; } && [ ! -L "$_k" ] && [ -f "$_k" ] && vt_tasks_ok "$_k" &&
         jq -e --arg r1 "$SNAP/$_d/$_f" --arg r2 "$_sr/$_d/$_f" '(.cases | length) > 0 and all(.cases[]; .file == $r1 or .file == $r2)' "$_k" >/dev/null 2>&1; then
        # With the run's own cases, reconciled as at base (the key is the
        # titles as JSON): one record in one attempt, its fails option
        # unset, a failure inside the case's own body; else "unverified" or
        # "failed_outside_body". Red compares this isolated run with the
        # isolated base run, like with like.
        _v="$(jq -c "($ARB_VT_ALONE_JQ) + {cases: ([.cases[] | select(.file == \$r1 or .file == \$r2)]
              | group_by(.titles | tojson)
              | map({key: (.[0].titles | tojson),
                     value: (if length != 1 or .[0].attempts != 1 or .[0].fails then \"unverified\"
                             elif .[0].state == \"failed\" and .[0].body != true then \"failed_outside_body\"
                             else .[0].state end)})
              | from_entries)}" --arg r1 "$SNAP/$_d/$_f" --arg r2 "$_sr/$_d/$_f" "$_k" 2>/dev/null)" || _v=null
        [ -n "$_v" ] || _v=null
      fi
    fi
    jq --arg f "$_d/$_f" --argjson v "$_v" '.[$f] = $v' "$TMP/dt-alone.json" > "$TMP/al.n" && mv "$TMP/al.n" "$TMP/dt-alone.json"
  done < "$TMP/broots"
}

# tsc_files: the committed dashboard test files in a passing tsc's file list
# ($LOGS/tsc.log, --listFiles: one absolute path a line), matched exactly
# under the snapshot (as given, or resolved). A root TypeScript never
# checked (an unimported file it excludes, which Vitest still collects)
# earns neither red nor wiring.
tsc_files() {
  _sr="$(cd "$SNAP" && pwd -P)" || return 0
  tg ls-tree -r --name-only "$H" -- dashboard/ 2>/dev/null | while IFS= read -r _f; do
    if arb_is_dash_test_file "$_f"; then printf '%s\n' "$_f"; fi
  done > "$TMP/dt-committed"
  jq -Rn '[inputs | select(. != "")]' < "$TMP/dt-committed" > "$TMP/dt-committed.json" 2>/dev/null || echo '[]' > "$TMP/dt-committed.json"
  jq -Rn --arg p1 "$SNAP/" --arg p2 "$_sr/" --slurpfile c "$TMP/dt-committed.json" '
    [ inputs | (if startswith($p2) then ltrimstr($p2) elif startswith($p1) then ltrimstr($p1) else null end)
      | . as $x | select($x != null and ($c[0] | index([$x])) != null) ] | unique' < "$LOGS/tsc.log" > "$TMP/dt-typed.json" 2>/dev/null ||
    echo '[]' > "$TMP/dt-typed.json"
}

# vitest_files <dashboard-dir>: reads the Vitest JSON report this run wrote
# into $TMP/dt-files.json. The report must resolve to exactly
# <snapshot>/dashboard/.arb-vitest.json (no link anywhere on the path; the
# run starts with none). A result counts only when its name is the snapshot
# path of a committed dashboard test file (arb_is_dash_test_file), matched
# exactly. Each such file is fail (a failed assertion), error (failed
# without one), pass (every case passed, at least one; a skipped or todo
# case is not a pass), or other. A file reported more than once (several
# projects) takes the worst: fail, then error, then other, then pass.
# DT_REPORT is present, missing or invalid; with no usable report the files
# are {}.
vitest_files() {
  _r="$1/.arb-vitest.json"
  printf '{}\n' > "$TMP/dt-files.json"; printf '{}\n' > "$TMP/dt-cases.json"
  _sr="$(cd "$SNAP" && pwd -P)" || { DT_REPORT=missing; return 0; }
  if [ -L "$_r" ] || [ ! -f "$_r" ] ||
     [ "$(cd "$1" 2>/dev/null && pwd -P)" != "$_sr/dashboard" ]; then
    DT_REPORT=missing; return 0
  fi
  _r="$_sr/dashboard/.arb-vitest.json"
  cp "$_r" "$LOGS/vitest.json" 2>/dev/null || true
  tg ls-tree -r --name-only "$H" -- dashboard/ 2>/dev/null | while IFS= read -r _f; do
    if arb_is_dash_test_file "$_f"; then printf '%s\n' "$_f"; fi
  done > "$TMP/dt-committed"
  jq -Rn '[inputs | select(. != "")]' < "$TMP/dt-committed" > "$TMP/dt-committed.json" 2>/dev/null || echo '[]' > "$TMP/dt-committed.json"
  if jq --slurpfile c "$TMP/dt-committed.json" \
        --arg p1 "$SNAP/" --arg p2 "$_sr/" '
      def rank: {"fail": 3, "error": 2, "other": 1, "pass": 0}[.];
      [ .testResults[] | . as $r
        | select(($r.name | type) == "string")
        | (if ($r.name | startswith($p2)) then ($r.name | ltrimstr($p2))
           elif ($r.name | startswith($p1)) then ($r.name | ltrimstr($p1))
           else null end) as $f
        | select($f != null and ($c[0] | index([$f])) != null)
        | ([$r.assertionResults[]?] ) as $a
        | {key: $f, value: (
            if ([$a[] | select(.status == "failed")] | length) > 0 then "fail"
            elif $r.status == "failed" then "error"
            elif $r.status == "passed" and ($a | length) > 0 and ($a | all(.status == "passed")) then "pass"
            else "other" end)} ]
      | group_by(.key) | map({key: .[0].key, value: (map(.value) | max_by(rank))})
      | from_entries' "$_r" > "$TMP/dt-files.new" 2>/dev/null; then
    mv "$TMP/dt-files.new" "$TMP/dt-files.json"; DT_REPORT=present
    # Per case: {file: {key: status}}, the key the case's suite titles and
    # title as a JSON array (Vitest's fullName joins them with spaces, so two
    # cases can share one); a key seen more than once in a file (or in two
    # reports of it) is "duplicate", so it cannot stand for the case red
    # recorded.
    jq --slurpfile c "$TMP/dt-committed.json" \
       --arg p1 "$SNAP/" --arg p2 "$_sr/" '
      [ .testResults[] | . as $r
        | select(($r.name | type) == "string")
        | (if ($r.name | startswith($p2)) then ($r.name | ltrimstr($p2))
           elif ($r.name | startswith($p1)) then ($r.name | ltrimstr($p1))
           else null end) as $f
        | select($f != null and ($c[0] | index([$f])) != null)
        | $r.assertionResults[]? | select((.title | type) == "string")
        | {f: $f, n: (((.ancestorTitles // []) | map(tostring)) + [.title] | tojson), s: (.status | tostring)} ]
      | group_by(.f)
      | map({key: .[0].f, value: (group_by(.n)
          | map({key: .[0].n, value: (if length > 1 then "duplicate" else .[0].s end)}) | from_entries)})
      | from_entries' "$_r" > "$TMP/dt-cases.new" 2>/dev/null &&
      mv "$TMP/dt-cases.new" "$TMP/dt-cases.json"
    # The trusted reporter's record joins every case (vt-reporter.mjs,
    # decision 0033). A case stands as reported only with exactly one record
    # of the same file and titles, and the same state: anything else (a
    # focused test Vitest failed without running it, a duplicate, a
    # disagreement) is "unverified". A case whose effective fails option is
    # set is "expected_fail" (Vitest inverts its result). A failed case whose
    # errors have no frame inside its own test callback (a fixture or hook
    # failure, or a callback the reporter could not find) is
    # "failed_outside_body". A file's verdict is then derived from its
    # reconciled cases, never from the report's file status alone. Without a
    # valid record nothing is read.
    _k="$_sr/dashboard/.arb-vt-tasks.json"
    if [ ! -L "$_k" ] && [ -f "$_k" ] && vt_tasks_ok "$_k" && jq --slurpfile k "$_k" --arg p1 "$SNAP/" --arg p2 "$_sr/" '
         ([$k[0].cases[]
             | (if (.file | startswith($p2)) then (.file | ltrimstr($p2))
                elif (.file | startswith($p1)) then (.file | ltrimstr($p1)) else null end) as $f
             | select($f != null) | {k: ($f + "\u0000" + (.titles | tojson)), fails, state, body, attempts}]
            | group_by(.k) | map({key: .[0].k, value: .}) | from_entries) as $ix
         | with_entries(.key as $f | .value |= with_entries(.key as $n | ($ix[$f + "\u0000" + $n] // []) as $m
             | .value |= (if . == "duplicate" then .
                          elif ($m | length) != 1 then "unverified"
                          elif $m[0].fails then "expected_fail"
                          elif $m[0].state != . or $m[0].attempts != 1 then "unverified"
                          elif . == "failed" and $m[0].body != true then "failed_outside_body"
                          else . end)))' \
         "$TMP/dt-cases.json" > "$TMP/dt-cases.new" 2>/dev/null &&
       jq --slurpfile c "$TMP/dt-cases.new" '
         with_entries(.key as $f | ([($c[0][$f] // {})[]]) as $v
           | .value |= (if any($v[]; . == "failed") then "fail"
                        elif . == "error" then "error"
                        elif ($v | length) > 0 and all($v[]; . == "passed") then "pass"
                        else "other" end))' "$TMP/dt-files.json" > "$TMP/dt-files.new" 2>/dev/null; then
      mv "$TMP/dt-cases.new" "$TMP/dt-cases.json"; mv "$TMP/dt-files.new" "$TMP/dt-files.json"
      dt_inputs "$_k"
    else
      printf '{}\n' > "$TMP/dt-files.json"; printf '{}\n' > "$TMP/dt-cases.json"; DT_REPORT=invalid
    fi
  else
    DT_REPORT=invalid
  fi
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
    elif ! deps_prepare; then
      [ "$DASH_SEL" = true ] && set_gate dashboard fail "$DEPS_ERR"
      [ "$DIST_SEL" = true ] && set_gate embedded-dist fail "$DEPS_ERR"
      sem_release
    else
      RO_MOUNT="$TMP/deps"
      if [ "$DASH_SEL" = true ]; then
        derr=""
        for chk in tsc vitest; do
          fresh "$H" "$SNAP"
          deps_link "$D" || { derr="cannot link the dependencies"; break; }
          set +e
          vt_trusted "$D"
          case "$chk" in
            # --noCheck false: a listed file is a checked file, whatever the
            # repository's tsconfig sets (noCheck lists files it never checks).
            tsc) run_in "$SNAP" "$D" npx tsc --noEmit --noCheck false --listFiles > "$LOGS/tsc.log" 2>&1 ;;
            vitest) run_in "$SNAP" "$D" npx vitest run --config ./.arb-vt-config.mjs --reporter=default --reporter=json \
                      --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --outputFile.json=.arb-vitest.json > "$LOGS/vitest.log" 2>&1 ;;
          esac
          rc=$?
          set -e
          if [ "$rc" -eq 0 ]; then _o=pass; else _o=fail; fi
          # Vitest exits 1 when tests failed and its reporters finished; any
          # other failure (a crash, a signal) is an error, not a test result.
          if [ "$chk" = vitest ] && [ "$rc" -ne 0 ] && [ "$rc" -ne 1 ]; then _o=error; fi
          # Only a run that ended as Vitest ends (0 or 1) has its report read;
          # after any other exit the file and case maps stay empty.
          case "$chk" in tsc) DT_TSC="$_o"; [ "$_o" != pass ] || tsc_files ;; vitest) DT_VITEST="$_o"; [ "$_o" = error ] || vitest_files "$D" ;; esac
          if [ "$rc" -ne 0 ]; then
            case "$chk" in
              tsc) grep -v '^/' "$LOGS/tsc.log" > "$LOGS/tsc.errors" || true
                   derr="npx tsc --noEmit: $(why "$rc" "$LOGS/tsc.errors")" ;;
              vitest) derr="npx vitest run: $(why "$rc" "$LOGS/vitest.log")" ;;
            esac
            break
          fi
        done
        dt_probe
        dt_base
        dt_alone
        dt_scan
        if [ -n "$derr" ]; then set_gate dashboard fail "$derr"
        else set_gate dashboard pass "npm ci --ignore-scripts once; tsc --noEmit and vitest run, each on a fresh snapshot"; fi
      fi
      if [ "$DIST_SEL" = true ]; then
        fresh "$H" "$SNAP"
        rm -rf "$D/dist"
        if ! deps_link "$D"; then set_gate embedded-dist fail "cannot link the dependencies"
        else
          set +e
          run_in "$SNAP" "$D" npm run build > "$LOGS/npm-build.log" 2>&1
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then set_gate embedded-dist fail "npm run build: $(why "$rc" "$LOGS/npm-build.log")"
          elif [ -L "$D/dist" ] || [ ! -d "$D/dist" ]; then set_gate embedded-dist fail "npm run build left no dashboard/dist"
          else
            # The committed artifact, extracted on its own (never mounted).
            fresh "$H" "$TMP/embedded" adapter/dashboard/dist
            mkdir -p "$TMP/embedded/adapter/dashboard/dist"
            E="$TMP/embedded/adapter/dashboard/dist"
            bad="$(no_links "$D/dist" "$E")"
            if [ -n "$bad" ]; then
              set_gate embedded-dist fail "a symlink or special file in the build or the committed dist: $(printf '%s' "$bad" | sed -e "s|$D/||" -e "s|$TMP/embedded/||")"
            else
              set +e
              diff -rq --no-dereference "$D/dist" "$E" > "$TMP/dist.diff" 2>&1
              rc=$?
              set -e
              if [ "$rc" -eq 0 ]; then
                set_gate embedded-dist pass "the committed adapter/dashboard/dist matches a fresh build"
              elif [ "$rc" -eq 1 ]; then
                set_gate embedded-dist fail "adapter/dashboard/dist is stale (rebuild with npm run build and copy): $(sed -e "s|$D/||g" -e "s|$TMP/embedded/||g" "$TMP/dist.diff" | head -n 10 | tr '\n' ';')"
              else
                set_gate embedded-dist fail "the comparison failed (exit $rc): $(sed -e "s|$D/||g" -e "s|$TMP/embedded/||g" "$TMP/dist.diff" | head -n 3 | tr '\n' ';')"
              fi
            fi
          fi
        fi
      fi
      RO_MOUNT=""
      sem_release
    fi
  fi
fi

# --- scripts ---------------------------------------------------------------------
if want scripts; then
  if [ "$SCRIPTS_CHANGED" != true ]; then
    skip_gate scripts no_script_change "samples/, scripts/ and tests/ not changed"
  else
    fails=""
    # The suites, listed from the commit (the Makefile's test-scripts and
    # test-arb, plus the sample sh tests). A listing error fails.
    # NUL-delimited, so no path is quoted; a control character fails.
    if ! tg ls-tree -r -z --name-only "$H" -- samples tests/arb > "$TMP/suite.z" 2> "$TMP/suite.err"; then
      fails="cannot list the test suites at $H: $(head -n 1 "$TMP/suite.err");"
    elif tr -d '\000' < "$TMP/suite.z" | LC_ALL=C grep -q '[[:cntrl:]]'; then
      fails="a test suite path holds a control character;"
    fi
    tr '\000' '\n' < "$TMP/suite.z" > "$TMP/suite.files" 2>/dev/null || : > "$TMP/suite.files"
    grep -E '^samples/(.*/)?[^/]*_test\.bats$|^tests/arb/[^/]*\.bats$' "$TMP/suite.files" | sort > "$TMP/bats" || true
    grep -E '^samples/(.*/)?[^/]*_test\.sh$' "$TMP/suite.files" | sort > "$TMP/shtests" || true
    grep -E '^(samples|scripts|tests)/.*\.sh$' "$TMP/paths.head" > "$TMP/sh" || true
    if [ -z "$fails" ] && [ ! -s "$TMP/bats" ] && [ ! -s "$TMP/shtests" ]; then
      fails="no test suite found for a script change (samples/**/*_test.bats, tests/arb/*.bats or samples/**/*_test.sh): shellcheck alone never passes;"
    fi
    if [ -z "$fails" ]; then
      fresh "$H" "$SNAP"
      if [ -s "$TMP/sh" ]; then
        set +e
        run_files "$TMP/sh" shellcheck > "$LOGS/shellcheck.log" 2>&1
        rc=$?
        set -e
        [ "$rc" -eq 0 ] || fails="$fails shellcheck: $(why "$rc" "$LOGS/shellcheck.log");"
      fi
      # Each suite runs on its own fresh snapshot, so one suite cannot
      # change what a later one checks.
      : > "$LOGS/bats.log"
      while IFS= read -r t; do
        fresh "$H" "$SNAP"
        printf '%s\n' "$t" > "$TMP/one"
        # A suite that runs the dashboard's own tools (it names
        # dashboard/node_modules) gets the dependencies npm ci installs from
        # HEAD's lock, linked read-only into its fresh snapshot, as the
        # dashboard gate does.
        RO_MOUNT=""
        if grep -q 'dashboard/node_modules' "$SNAP/$t" 2>/dev/null; then
          if ! deps_prepare; then fails="$fails bats $t: $DEPS_ERR;"; continue; fi
          deps_link "$SNAP/dashboard" || { fails="$fails bats $t: cannot link the dashboard dependencies;"; continue; }
          RO_MOUNT="$TMP/deps"
        fi
        set +e
        run_files "$TMP/one" bats >> "$LOGS/bats.log" 2>&1
        rc=$?
        set -e
        RO_MOUNT=""
        [ "$rc" -eq 0 ] || fails="$fails bats $t: $(why "$rc" "$LOGS/bats.log");"
      done < "$TMP/bats"
      while IFS= read -r t; do
        fresh "$H" "$SNAP"
        set +e
        run_in "$SNAP" "$SNAP" sh "$t" >> "$LOGS/sh-tests.log" 2>&1
        rc=$?
        set -e
        [ "$rc" -eq 0 ] || fails="$fails $t: exit $rc;"
      done < "$TMP/shtests"
    fi
    if [ -n "$fails" ]; then set_gate scripts fail "${fails# }"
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
    # "--": a file whose name starts with a dash is a file, not a flag.
    run_files "$TMP/gofiles" gofmt -l -- > "$TMP/gofmt.out" 2> "$LOGS/gofmt.log"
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
    run_in "$SNAP" "$SNAP" go list -e -f '{{.ImportPath}}{{range .Deps}} {{.}}{{end}}' ./domain/... > "$TMP/go-deps" 2> "$LOGS/go-list.log"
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
        }' "$TMP/go-deps" > "$TMP/layer.bad"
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
  elif [ "$PLAN_OK" != true ]; then
    set_gate tamper fail "no approved plan: $PLAN_ERR"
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
# uses_entry <file-at-H> <test> <name> <qualifier>: the test function's body,
# with comments and string/rune literals removed, uses the entry point:
# <name> (or <q>.<name>) followed by "(", "{", "." or "[". A qualified entry
# point must be written <q>.<name> unless the test's package is <q>.
uses_entry() {
  tg show "$H:$1" | awk -v fn="$2" -v n="$3" -v q="$4" -v sq="'" '
    {
      line = $0; out = ""; i = 1; L = length(line)
      while (i <= L) {
        if (inblk) { j = index(substr(line, i), "*/"); if (j == 0) { i = L + 1 } else { i += j + 1; inblk = 0; out = out " " }; continue }
        if (inraw) { j = index(substr(line, i), "`"); if (j == 0) { i = L + 1 } else { i += j; inraw = 0; out = out "\"\"" }; continue }
        c = substr(line, i, 1); c2 = substr(line, i, 2)
        if (c2 == "//") break
        if (c2 == "/*") { inblk = 1; i += 2; continue }
        if (c == "`") { inraw = 1; i++; continue }
        if (c == "\"" || c == sq) {
          k = i + 1
          while (k <= L) { d = substr(line, k, 1); if (d == "\\") { k += 2; continue }; if (d == c) break; k++ }
          out = out "\"\""; i = k + 1; continue
        }
        out = out c; i++
      }
      S[NR] = out
    }
    END {
      pkg = ""
      for (r = 1; r <= NR; r++) if (match(S[r], /^package[ \t]+[A-Za-z_][A-Za-z0-9_]*/)) {
        pkg = S[r]; sub(/^package[ \t]+/, "", pkg); sub(/[^A-Za-z0-9_].*$/, "", pkg); sub(/_test$/, "", pkg); break
      }
      body = ""; depth = 0; started = 0; inf = 0
      for (r = 1; r <= NR; r++) {
        if (!inf && index(S[r], "func " fn "(") == 1) inf = 1
        if (!inf) continue
        t = S[r]
        for (i = 1; i <= length(t); i++) {
          c = substr(t, i, 1)
          if (c == "{") { depth++; started = 1 } else if (c == "}") depth--
        }
        body = body " " t
        if (started && depth <= 0) break
      }
      if (!started) exit 1
      tail = "[ \t]*[[({.]"
      qual = "(^|[^A-Za-z0-9_.])" q "[ \t]*\\.[ \t]*" n tail
      bare = "(^|[^A-Za-z0-9_.])" n tail
      anyq = "[A-Za-z0-9_)][ \t]*\\.[ \t]*" n tail
      if (q != "") ok = (body ~ qual) || (pkg == q && body ~ bare)
      else ok = (body ~ bare) || (body ~ anyq)
      exit ok ? 0 : 1
    }'
}


if want wiring; then
  if [ -z "$SLICE_KEY" ]; then
    skip_gate wiring not_a_slice "no --slice-key (not a slice run)"
  elif [ "$PLAN_OK" != true ]; then
    set_gate wiring fail "no approved plan: $PLAN_ERR"
  else
    jq -r '.root_tests // [] | .[]
      | if type == "object" then "\(.dir // "")\t\(.name // "")"
        elif type == "string" and test(":") then (split(":") | "\(.[0])\t\(.[1:] | join(":"))")
        else "\t\(.)" end' "$TMP/plan.json" > "$TMP/roots"
    ENTRY="$(jq -r '.entry_point // "" | tostring' "$TMP/plan.json")"
    case "$ENTRY" in *.*) EQ="${ENTRY%.*}"; EP="${ENTRY##*.}" ;; *) EQ=""; EP="$ENTRY" ;; esac
    werr=""
    if [ ! -s "$TMP/roots" ]; then
      werr="the approved plan names no root test"
    elif [ -z "$EP" ]; then
      werr="the approved plan names no entry_point"
    elif ! printf '%s\n' "$EP" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$' ||
         { [ -n "$EQ" ] && ! printf '%s\n' "$EQ" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$'; }; then
      werr="the entry_point is not Name or pkg.Name: $ENTRY"
    else
      while IFS="$(printf '\t')" read -r d n; do
        d="${d#./}"; d="${d%/}"
        if [ -z "$d" ] || [ -z "$n" ]; then werr="$werr root test without its package: $n;"; continue; fi
        if arb_is_vitest_root "$d" "$n"; then
          st="$(jq -r --arg f "$d/$n" '.[$f] // "absent"' "$TMP/dt-files.json")"
          if [ "$st" != pass ]; then werr="$werr $d:$n $st in the dashboard tests;"; continue; fi
          if ! jq -e --arg f "$d/$n" 'index([$f]) != null' "$TMP/dt-typed.json" >/dev/null; then
            werr="$werr $d:$n was not type-checked by tsc;"; continue
          fi
          if tg cat-file -e "$H:$(arb_vitest_root_sibling "$d/$n")" 2>/dev/null; then
            werr="$werr $d:$n has a same-stem .ts/.tsx sibling (TypeScript checks only one);"; continue
          fi
          # Setup hooks, globs and file reads are fine in a passing root; what
          # hides a result, or names the gates' own recorder, is not.
          _fl="$(jq -r --arg f "$d/$n" 'if type == "object" then ((.[$f] // [])
                   | map(select(IN("suppresses", "expected_fail", "file_snapshot", "unreadable", "reserved"))) | join(","))
                 else "@unscanned" end' "$TMP/dt-flags.json")"
          if [ "$_fl" = "@unscanned" ]; then werr="$werr $d:$n could not be scanned (vt-scan);"; continue; fi
          if [ -n "$_fl" ]; then
            werr="$werr $d:$n is flagged ($_fl): a root may not suppress type checking, expect a failure, match a file snapshot or name the gates' recorder;"; continue
          fi
          ur="$(jq -r --arg f "$d/$n" '.[$f] // "not_checked"' "$TMP/dt-uses.json")"
          if [ "$ur" != uses ]; then
            werr="$werr $d:$n did not run the entry point $ENTRY during a passing case ($ur; the plan's entry_module declaration, probed in a run of the root alone);"
          fi
          continue
        fi
        if [ "$HEAD_OK" != true ]; then werr="$werr $d:$n: no Go test results: $HEAD_ERR;"; continue; fi
        if [ -z "$MOD" ]; then werr="$werr $d:$n: no module path in go.mod;"; continue; fi
        if ! printf '%s\n' "$n" | grep -qE '^Test[A-Za-z0-9_]*$'; then werr="$werr $d:$n is not a Go test name;"; continue; fi
        if [ "$d" = . ]; then pkg="$MOD"; else pkg="$MOD/$d"; fi
        st="$(jq -r --arg p "$pkg" --arg n "$n" '(.tests[$p] // {})[$n] // "absent"' "$TMP/go-test.res")"
        if [ "$st" != pass ]; then werr="$werr $d:$n $st in $pkg;"; continue; fi
        if [ "$d" = . ]; then spec=':(glob)*_test.go'; else spec=":(glob)$d/*_test.go"; fi
        f="$(tg grep -l -E "^func $n\\(" "$H" -- "$spec" 2>/dev/null | head -n 1 | sed "s|^$H:||")" || true
        if [ -z "$f" ]; then werr="$werr $d:$n has no func in $d;"; continue; fi
        if ! uses_entry "$f" "$n" "$EP" "$EQ"; then
          werr="$werr $d:$n does not call the entry point $ENTRY (outside comments and strings);"
        fi
      done < "$TMP/roots"
    fi
    if [ -n "$werr" ]; then set_gate wiring fail "${werr# }"
    else set_gate wiring pass "root test(s) passed in their packages and drive $ENTRY: $(tr '\t\n' ': ' < "$TMP/roots")"; fi
  fi
fi

# --- secrets (last: it scans this run's logs) ------------------------------------
if want secrets; then
  # Records: where<TAB>line<TAB>text for the lines EVERY outgoing commit adds
  # (against its first parent), every commit message, and every log line.
  : > "$TMP/rec.tsv"
  SECRETS_ERR=""
  tg rev-list --reverse "$B..$H" > "$TMP/commits" 2>/dev/null || SECRETS_ERR="cannot list the commits $B..$H"
  EMPTY_TREE="$(tg hash-object -t tree /dev/null)"
  while IFS= read -r c; do
    sc="$(printf '%s' "$c" | cut -c1-12)"
    p="$(tg rev-parse --verify -q "$c^1" 2>/dev/null || printf '%s' "$EMPTY_TREE")"
    tg diff --no-ext-diff --no-textconv --no-color --no-renames -U0 --diff-filter=d "$p" "$c" -- > "$TMP/c.diff" 2>/dev/null ||
      { SECRETS_ERR="cannot diff $sc"; break; }
    awk -v c="$sc" '/^\+\+\+ / { f = substr($0, 5); sub(/^b\//, "", f); next }
         /^--- / { next }
         /^@@ / { split($3, a, ","); n = substr(a[1], 2) + 0; next }
         /^\+/ { printf "%s@%s\t%d\t%s\n", f, c, n, substr($0, 2); n++ }' "$TMP/c.diff" >> "$TMP/rec.tsv"
    tg log -1 --format=%B "$c" 2>/dev/null | awk -v c="$sc" '{ printf "message@%s\t%d\t%s\n", c, NR, $0 }' >> "$TMP/rec.tsv"
  done < "$TMP/commits"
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
  if [ -n "$SECRETS_ERR" ]; then
    set_gate secrets fail "$SECRETS_ERR"
  elif [ -s "$TMP/hits" ]; then
    awk -F '\t' 'NR == FNR { hit[$1] = 1; next } (FNR in hit) { print $1 ":" $2 }' "$TMP/hits" "$TMP/rec.tsv" > "$TMP/hits.where"
    set_gate secrets fail "credential-shaped string at: $(head -n 20 "$TMP/hits.where" | tr '\n' ' ')"
  else
    set_gate secrets pass "no credential-shaped strings in any outgoing commit, its message, or this run's logs"
  fi
fi

# --- summary (the evidence) ----------------------------------------------------
END="$(date +%s)"
jq -n --slurpfile G "$TMP/gates.ndjson" --slurpfile N "$TMP/new.json" --arg order "$ALL_GATES" \
  --arg only "$ONLY" --arg tier "$TIER" --arg b "$B" --arg h "$H" --arg runner "$RUNNER_KIND" --arg run "$INIT_RUN" \
  --argjson judge "$JUDGE" --arg blp "$BL_PATH" --argjson blr "$BL_RECORDED" --argjson bln "$NEED_BASE" \
  --arg sem "$SEM" --argjson lim "$SEM_LIMIT" --argjson wg "$WAIT_GO" --argjson wr "$WAIT_RACE" \
  --argjson wd "$WAIT_DASH" --argjson wb "$WAIT_BASE" --arg ev "$EV" --argjson dur "$((END - START))" \
  --arg slice "$SLICE_KEY" --arg psha "$PLAN_SHA" \
  --arg dtt "$DT_TSC" --arg dtv "$DT_VITEST" --arg dtr "$DT_REPORT" --slurpfile DTF "$TMP/dt-files.json" --slurpfile DTC "$TMP/dt-cases.json" --slurpfile DTY "$TMP/dt-typed.json" --slurpfile DTS "$TMP/dt-flags.json" --slurpfile DTA "$TMP/dt-alone.json" --slurpfile DTB "$TMP/dt-base.json" '
  ($G | map({key: .name, value: {status, reason, detail}}) | from_entries) as $m
  | ($order | split(" ")) as $o
  | ($o | map(select($m[.].status == "fail"))) as $failed
  | { verdict: (if ($failed | length) > 0 then "fail" elif $only != "" then "partial" else "pass" end),
      partial: ($only != ""),
      tier: $tier, base_sha: $b, head_sha: $h, run_id: $run, runner: $runner,
      slice_run: ($slice != ""),
      plan_sha256: (if $psha == "" then null else $psha end),
      gates: (reduce $o[] as $k ({}; .[$k] = ($m[$k] // {status: "skipped", reason: "not_selected", detail: "not run"}))),
      failed: $failed,
      new_failures: $N[0],
      dashboard_tests: {tsc: $dtt, vitest: $dtv, report: $dtr, files: $DTF[0], cases: $DTC[0], typed: $DTY[0], flags: $DTS[0], inputs: (if ($DTA[0] | type) == "object" and all($DTA[0][]; type == "object") then [$DTA[0][].inputs[]] | unique else null end), alone: $DTA[0], base: $DTB[0]},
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
