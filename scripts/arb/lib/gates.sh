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
#   gates.sh --init-key <key> --slice-key <key> --repeat   test-defect plans
#
# REPEAT MODE (decision 0066) runs the approved test_defect plan's one root
# test REPEAT (20) times on the work tree's HEAD, each in a fresh snapshot,
# through the runner, under the semaphore, with check mode's refusals. A run
# is passed only on the root's own pass and the package's pass, failed only
# on the root's own fail; anything else (a skip, a package-only failure, an
# incomplete run, no semaphore slot) is incomplete. stdout and
# <evidence>/repeat.json: {head_sha, base_sha, run_id, runner, plan_sha256,
# root: {dir, name}, count, complete, passed, failed, incomplete,
# semaphore_wait_seconds}. An approved record with race: true (decision 0172;
# nothing on stdin or in the work tree) adds -race to every run, so
# ARB_RACE_TEST_TIMEOUT applies, and adds race: true to that object. It writes nothing else and removes nothing. It
# refuses (exit 3) without a test_defect record or a positive
# ARB_TEST_SEM_LIMIT from the environment (stdin never sets it here). Exit 0
# whatever the counts: repro-check.sh judges them.
# A bats root (decision 0203; the approved record's kind, nothing else) runs
# as bats --tap with the wiring gate's anchored filter, from the snapshot
# root. A run is passed only when its stdout is the plan 1..1, the line "ok 1
# <name>" and at most "#" diagnostic lines, with exit 0; failed only on the
# same with "not ok 1 <name>" and exit 1; anything else (a skip, no result or
# more than one, another name, a cut or malformed stream, a runner failure)
# is incomplete. The object is the same, with no race field: race: true is
# refused (-race is Go's).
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
#   failed, new_failures, flaky, judge_required, baseline, semaphore, evidence_dir,
#   duration_seconds}, and reused_from on a reused pass (REUSE). gates maps
#   each gate (fixed order below) to {status: pass|fail|skipped, reason,
#   detail}; reason is a code for a skip (not_selected, tier_r1, no_go_package, no_go_file, no_go_change,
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
# The gate container runs under the dev seccomp profile (gate-seccomp.json;
# see gate-container.sh). Go test time limits: TIME LIMITS below. A runner
# runs in the background and is waited for, so a TERM, INT or HUP ends
# gates.sh at once; on any exit it signals every runner still running, and
# the container runner then kills its container. A container whose runner
# died without that (a SIGKILL of the whole process group) is removed by
# gate-reaper.sh, which gates.sh runs before its first gate (and which cron
# or a systemd timer can run every minute).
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
#                  snapshot of base_sha, into <trusted root>/baselines/<base>.json,
#                  under the base's recording lock (rec_lock): a second gate
#                  on the same base waits, then reads what the first
#                  recorded, ordinary and race sections alike.
#                  A new failure of a test that passed in the baseline is
#                  re-run alone up to 3 times (decision 0063, isolate
#                  below); one that passes once in a complete run is
#                  flaky: kept out of new_failures, listed in flaky, and
#                  named in the gate's detail. The race gate does the same
#                  under -race. Incomplete results are never re-run.
#   race           go test -race at R2/R3 on every package the change reaches:
#                  the directory of each added, modified or DELETED Go file,
#                  and every package when go.mod/go.sum changed or a
#                  package directory went away. Judged against the
#                  baseline's own race section (recorded per package, from
#                  base_sha, on first need; merged under flock so concurrent
#                  runs keep each other's coverage); the ordinary baseline
#                  never excuses a race failure. Large packages run in
#                  shards (RACE SHARDS below)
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
#                  message, or in this run's logs. The target's own content
#                  is not charged to the branch: a merge line that is, exactly,
#                  a line of the target's tree at that path, and a log value
#                  that is a whole value the target's tree also holds (its
#                  tests print its fixtures). Private key markers are never
#                  excused. Findings name file@commit:line, never the text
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
# tries.
#
# TIME LIMITS. Every go test runs with exactly one -timeout, chosen from its
# arguments by one helper (go_test): ARB_RACE_TEST_TIMEOUT (default 120m)
# when they hold -race (the race baseline recording at the base, the head's
# race suite, the race gate's re-runs), ARB_GO_TEST_TIMEOUT (default 30m)
# for every other run. Package directories reach go test one argument each
# (race_suite), so none can add a flag. No package is left out of the race gate to fit a
# limit. Each must be 0 or one or more <number><unit> (ns, us, µs, ms, s, m,
# h; digits with an optional fraction of at most 9 digits), at most 1000h in
# total; anything else, including a set but empty value, exits 2 before any
# gate runs. An unset variable takes its default.
# ARB_BASELINE_OS (default linux) is the only OS a baseline is accepted from.
#
# RACE SHARDS. Go runs one package's tests one after another, so one large
# package sets the race gate's floor. A package whose _test.go files declare
# at least ARB_RACE_SHARD_MIN_TESTS (default 200) top-level tests runs as up
# to ARB_RACE_SHARDS (default 5; 1 = never) go test -race runs. The names
# come from the source at that commit (gofmt-form "func TestX(t
# *testing.T) {" and "func FuzzX(f *testing.F) {" lines of the _test.go
# files go list -race names for the race build), never from a run of the
# package. A test's shard is a
# hash of its name modulo ARB_RACE_SHARDS: shards 1 to ARB_RACE_SHARDS-1 run
# -run '^(A|B|...)$' (empty ones are skipped), and the last is a catch-all,
# -skip '^(every name of the others)$', which runs everything else: its own
# names, and the examples. Each runs on a fresh snapshot,
# with its own semaphore slot and its own race -timeout, all at once (and
# beside the run of the other packages). The files scanned are the ones go
# itself lists for the race build (src_files: go list -race in the gate
# container); a package whose declared names may not be every test go runs
# there runs unsharded (src_decl): go list failing, a name declared twice, a
# listed file that is not a regular file, a test declared in another form.
# A TestMain is allowed: every declared name, the catch-all's included,
# must report exactly one result, so one that stops tests early fails.
# Every race run, sharded or not, is judged whole first: an exit status other than 0 or 1, a line
# that is not a go test event, a panic:, fatal error:, *** Test killed or
# signal: line anywhere, a test run that never finished or ran twice with a
# failure, a package failure no failing test explains, or an exit status
# that disagrees with the results fails the race gate outright, before any
# baseline or re-run could excuse it. Then every declared name must have
# exactly one result, in its own shard, and none may run elsewhere; every
# scheduled run must give one record (by count and id); the
# runs' results merge into the shape one run gives (a package passes only if
# every run of it passed). Every count and query is checked: a step that
# fails fails the gate. The base's race baseline and the head's race suite
# are sharded alike; re-runs (isolate) already run one test, and their
# evidence is judged by the same rules. Both values are integers (1-99 and
# 1-99999); anything else exits 2.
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
# REUSE (decision 0166, item 1). A full check (no --only) with the container
# runner that asks for exactly what an earlier one passed gets that pass
# instead of running the suites. "Exactly" is reuse_match's object: both
# commits, the bytes of every tool this script runs (the shared tamper gate
# included), the image's id, the gates, the effective tier, the named tests,
# every limit, and the approved plan, whose task boxes alone may differ. The
# baseline the pass was judged against must also still say the same about the
# packages it depended on. The work tree, plan and base are checked first, as
# for any run.
#   Only this script stores a pass, from its own completed run with verdict
# pass, under <trusted root>/reuse/<head>/ (trust.sh REUSE), which no
# container is given. A record that is missing, unsafe, malformed, incomplete
# or revoked means a normal run, as does anything that cannot be established.
#   The run is given the recorded summary and tamper findings as its own
# evidence, with its own run id, evidence_dir, plan_sha256 and
# duration_seconds, and reused_from: the run that did the work (its logs are
# there). A fresh summary has no reused_from. reuse.json beside it is the
# provenance finalize-pr.sh and epic-cycle.sh check before they act. A judge's
# rulings and --repeat evidence are never carried over.
#   A failing secrets, tamper or wiring gate, in a part run too, a judge
# rejecting a change of the commit, and finalize-pr.sh's scan refusing it all
# revoke every pass of that commit, including those already given to a run.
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

die() { printf 'gates: %s\n' "$*" >&2; exit 2; }
refuse() { echo "gates: refusing: $*" >&2; exit 3; }
fail() { echo "gates: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"
# WORKING DIRECTORY. Everything this run works on (the snapshots, the staged
# results, its helpers' temporary files) is in one private directory under the
# trusted root, never in /tmp, which an agent's sandbox may let it write.
# .pid in it is this process. When it cannot be made safely the run uses the
# ordinary temporary directory, without reuse.
# PINNED TOOLS (REUSE above). A full check with the default runner first copies
# the library there and runs that copy, so the bytes hashed into the reuse
# version are the bytes that run, whatever happens to the installed library
# meanwhile. The copy knows itself by .pid (exec keeps the pid).
TOOLS="gates.sh trust.sh risk.sh tamper-gate.sh gate-container.sh gate-seccomp.json gate-reaper.sh"
PIN=""; TMP=""; WORK_OK=false
if arb_trusted_root; then
  case "$HERE" in "$TR"/work/*/lib) [ "$(cat "${HERE%/lib}/.pid" 2>/dev/null)" != "$$" ] || { PIN="$HERE"; TMP="${HERE%/lib}"; WORK_OK=true; } ;; esac
  if [ -z "$PIN" ]; then
    (umask 077; mkdir -p "$TR/work") 2>/dev/null || true
    chmod 700 "$TR" 2>/dev/null || true
    if arb_safe_dir work && TMP="$(mktemp -d "$TR/work/XXXXXXXX" 2>/dev/null)" && echo "$$" > "$TMP/.pid"; then WORK_OK=true; fi
  fi
fi
[ "$WORK_OK" = true ] || TMP="$(mktemp -d)"
mkdir -p "$TMP/run" "$TMP/tmp"
export TMPDIR="$TMP/tmp"
# cleanup: on any exit, first stop every runner (and race shard run) still
# running, each named by a file $TMP/run/<pid>: the container runner kills
# its container when signalled. Then the working files go; the prepared
# dashboard dependencies are read-only, so write permission comes back first.
cleanup() {
  set +f
  for _cl_p in "$TMP"/run/*; do
    [ ! -e "$_cl_p" ] || kill -TERM "${_cl_p##*/}" 2>/dev/null || true
  done
  chmod -R u+w "$TMP" 2>/dev/null; rm -rf "$TMP"
}
trap 'trap "" HUP INT TERM; cleanup' EXIT
trap 'exit 1' HUP INT TERM

if [ "$WORK_OK" = true ] && [ -z "$PIN" ]; then
  # What a killed gate left goes after two days; a live one's never does.
  find "$TR/work" -mindepth 1 -maxdepth 1 -type d -mtime +1 2>/dev/null | while IFS= read -r _w; do
    _wp="$(cat "$_w/.pid" 2>/dev/null)" || _wp=""
    case "$_wp" in ''|*[!0-9]*) ;; *) ! kill -0 "$_wp" 2>/dev/null || continue ;; esac
    chmod -R u+w "$_w" 2>/dev/null || true; rm -rf "$_w" 2>/dev/null || true
  done
  _full=true
  for _a in "$@"; do case "$_a" in --only|--record-baseline|--record-judge|--repeat) _full=false ;; esac; done
  # shellcheck disable=SC2086 # one argument per file name
  if [ "$_full" = true ] && [ -z "${ARB_GATE_RUNNER:-}" ] && mkdir "$TMP/lib" && (cd "$HERE" && cp $TOOLS "$TMP/lib/") 2>/dev/null; then
    exec sh "$TMP/lib/gates.sh" "$@"
  fi
fi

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
    --repeat) MODE=repeat ;;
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
# Repeat mode takes its limit from the environment only (a plain 1-999:
# "00", a leading zero or an overflowing value would pass a digits-only
# check and then never lock), and refuses before anything reads stdin's.
if [ "$MODE" = repeat ]; then
  case "${ARB_TEST_SEM_LIMIT:-}" in
    [1-9]|[1-9][0-9]|[1-9][0-9][0-9]) ;;
    *) refuse "repeat mode needs a positive ARB_TEST_SEM_LIMIT (1-999) in the environment" ;;
  esac
fi
SEM_LIMIT="${ARB_TEST_SEM_LIMIT:-$(get test_sem_limit)}"
[ -n "$SEM_LIMIT" ] || SEM_LIMIT=0
int_or_die "semaphore limit" "$SEM_LIMIT"
SEM_TIMEOUT="${ARB_TEST_SEM_TIMEOUT:-0}"
int_or_die ARB_TEST_SEM_TIMEOUT "$SEM_TIMEOUT"
SEM_POLL="${ARB_TEST_SEM_POLL:-1}"
# duration_ok <value>: a Go duration of at most 1000h: "0", or one or more
# <number><unit> (number: digits with an optional fraction of at most 9
# digits, ".5" and "1." included; unit ns, us, µs, ms, s, m or h). No sign.
# Exact integer nanoseconds; every product is bounded before it is formed.
DUR_MAX=3600000000000000
duration_ok() {
  [ "$1" != 0 ] || return 0
  _d_s="$1"; _d_tot=0
  [ -n "$_d_s" ] || return 1
  while [ -n "$_d_s" ]; do
    _d_i="${_d_s%%[!0-9]*}"; _d_s="${_d_s#"$_d_i"}"
    _d_f=""; _d_dot=""
    case "$_d_s" in .*) _d_dot=1; _d_s="${_d_s#.}"; _d_f="${_d_s%%[!0-9]*}"; _d_s="${_d_s#"$_d_f"}" ;; esac
    [ -n "$_d_i$_d_f" ] || return 1
    [ "${#_d_f}" -le 9 ] || return 1
    _d_unit="${_d_s%%[0-9.]*}"; _d_s="${_d_s#"$_d_unit"}"
    case "$_d_unit" in
      ns) _d_u=1 ;; us|µs) _d_u=1000 ;; ms) _d_u=1000000 ;; s) _d_u=1000000000 ;;
      m) _d_u=60000000000 ;; h) _d_u=3600000000000 ;; *) return 1 ;;
    esac
    while :; do case "$_d_i" in 0?*) _d_i="${_d_i#0}" ;; *) break ;; esac; done
    [ -n "$_d_i" ] || _d_i=0
    [ "${#_d_i}" -le 16 ] || return 1
    [ "$_d_i" -le $((DUR_MAX / _d_u)) ] || return 1
    _d_tot=$((_d_tot + _d_i * _d_u))
    if [ -n "$_d_dot" ] && [ -n "$_d_f" ]; then
      _d_p=1; _d_k=0
      while [ "$_d_k" -lt "${#_d_f}" ]; do _d_p=$((_d_p * 10)); _d_k=$((_d_k + 1)); done
      while :; do case "$_d_f" in 0?*) _d_f="${_d_f#0}" ;; *) break ;; esac; done
      # f / 10^k of a unit, truncated: f*q + f*r/10^k with u = q*10^k + r,
      # each term below u or 10^18.
      _d_tot=$((_d_tot + _d_f * (_d_u / _d_p) + _d_f * (_d_u % _d_p) / _d_p))
    fi
    [ "$_d_tot" -le "$DUR_MAX" ] || return 1
  done
}
# An unset limit takes its default; a set but empty one is bad input.
GO_TIMEOUT="${ARB_GO_TEST_TIMEOUT-30m}"
RACE_TIMEOUT="${ARB_RACE_TEST_TIMEOUT-120m}"
duration_ok "$GO_TIMEOUT" || die "ARB_GO_TEST_TIMEOUT is not a Go duration: $GO_TIMEOUT"
duration_ok "$RACE_TIMEOUT" || die "ARB_RACE_TEST_TIMEOUT is not a Go duration: $RACE_TIMEOUT"
BASELINE_OS="${ARB_BASELINE_OS:-linux}"
# Race shards (RACE SHARDS above): positive integers, set or not.
RACE_SHARDS="${ARB_RACE_SHARDS-5}"
RACE_SHARD_MIN="${ARB_RACE_SHARD_MIN_TESTS-200}"
case "$RACE_SHARDS" in [1-9]|[1-9][0-9]) ;; *) die "ARB_RACE_SHARDS must be an integer from 1 to 99: $RACE_SHARDS" ;; esac
case "$RACE_SHARD_MIN" in [1-9]|[1-9][0-9]|[1-9][0-9][0-9]|[1-9][0-9][0-9][0-9]|[1-9][0-9][0-9][0-9][0-9]) ;;
  *) die "ARB_RACE_SHARD_MIN_TESTS must be an integer from 1 to 99999: $RACE_SHARD_MIN" ;; esac

# Gate containers left by a gate that died without cleaning up go first
# (gate-reaper.sh; it spares every live gate's). Bounded, and advisory: what
# it cannot remove is no reason to stop this gate.
if [ "$RUNNER_KIND" != host ] && command -v timeout >/dev/null 2>&1; then
  timeout -s KILL 60 sh "$HERE/gate-reaper.sh" >/dev/null 2>&1 || echo "gates: gate-reaper.sh did not finish cleanly" >&2
fi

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
  # A fault of the commit (not of the judge) ends every reusable pass of it,
  # before the ruling that says so is recorded.
  if ! jq -e '.verdict == "pass" or .void_reason == "same_family" or .void_reason == "incomplete"' "$TMP/judge.json" >/dev/null; then
    arb_reuse_revoke "$H" || fail "$ARB_ERR"
  fi
  arb_put "$TMP/judge.json" "$EV/judge.json" || fail "cannot record the ruling"
  cat "$TMP/judge.json"
  exit 0
fi

# run_files <list> <cmd> [args...]: run <cmd> [args...] <file>... in the
# snapshot, one argument per line of <list>, each passed literally: split on
# newlines only, never globbed. (Changed paths with a control character,
# newline included, are refused upstream.) No subshell: a signal must reach
# gates.sh while it waits.
run_files() {
  _list="$1"; shift
  _rf_ifs="$IFS"; set -f
  IFS='
'
  _rf_rc=0
  # shellcheck disable=SC2046 # split on newlines only, globbing off
  run_in "$SNAP" "$SNAP" "$@" $(cat "$_list") || _rf_rc=$?
  IFS="$_rf_ifs"; set +f
  return "$_rf_rc"
}

# RO_MOUNT: a directory run_in mounts read-only (the prepared dashboard
# dependencies), set around the one call that needs it.
RO_MOUNT=""
# run_in <root> <cwd> <cmd> [args...]: run branch code through the runner.
# Exit 127: tool missing (host). Exit 126: runner missing. The runner runs
# in the background, named in $TMP/run, and is waited for: a signal then
# ends gates.sh at once, and cleanup stops the runner (and so its container).
run_in() {
  _root="$1"; _cwd="$2"; shift 2
  if [ "$RUNNER_KIND" = host ]; then
    command -v "$1" >/dev/null 2>&1 || { echo "gates: $1: command not found" >&2; return 127; }
    (cd "$_cwd" && "$@") 9>&- 6>&- 5>&- 4>&- &
  else
    [ -f "$RUNNER" ] || { echo "gates: gate runner not found: $RUNNER" >&2; return 126; }
    ARB_GATE_RO="$RO_MOUNT" sh "$RUNNER" "$_root" "$_cwd" "$@" 9>&- 6>&- 5>&- 4>&- &
  fi
  _ri_p=$!
  : > "$TMP/run/$_ri_p"
  _ri_rc=0
  wait "$_ri_p" || _ri_rc=$?
  rm -f "$TMP/run/$_ri_p"
  return "$_ri_rc"
}

# go_test <root> <cwd> [args...]: go test -json [args...] through the runner,
# with the one -timeout its arguments call for: RACE_TIMEOUT when they hold
# -race, GO_TIMEOUT otherwise, and one -count=1, so no result ever comes from
# go's test cache. Every go test of check, repeat and record mode goes through
# here, so no call site picks its own limit.
go_test() {
  _gt_r="$1"; _gt_c="$2"; shift 2
  _gt_lim="$GO_TIMEOUT"; _gt_n=-count=1
  for _gt_a in "$@"; do
    case "$_gt_a" in -race) _gt_lim="$RACE_TIMEOUT" ;; -count=1) _gt_n="" ;; esac
  done
  run_in "$_gt_r" "$_gt_c" go test -json -timeout "$_gt_lim" ${_gt_n:+"$_gt_n"} "$@"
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

# EV_JQ: the jq definitions every judgement of a go test -json run shares
# (race_suite's runs and rerun_evidence's re-runs). evidence($rc), on the
# array of the raw lines of one run and its exit status, gives {fatal,
# packages, tests, top}. fatal lists why the run cannot be judged by its
# results at all (the run fails, and no baseline or re-run can excuse it):
# an exit status other than 0 or 1; a line that is not a go test event (a
# JSON object with a string Action; a Package and a Test, when present,
# strings); no package result; an exit status that disagrees with the
# reported failures; and, per package, other than one package result, a
# "panic: ", "fatal error: ", "*** Test killed" or "signal: " (or "SIGxxx: ")
# line in any output (a test's or not: each event's lines, and the lines of
# all the package's output events joined in order, so a diagnostic split
# across events counts), or the same text anywhere in the package's own
# output (its events with no Test, joined in order: go test writes a crash's
# diagnostic without first ending a line the binary left unfinished), a
# test run that never finished, a
# test with more than one result one of which is a failure, a package
# failure with no failing top-level test (a build failure, TestMain, a
# crash), or a package pass with a failing test. A data race is not fatal:
# it fails its test. packages and tests are each one's last result; top
# counts the results of each top-level test (race_suite's shard coverage).
# shellcheck disable=SC2016 # jq's own $variables
EV_JQ='
def ev_diag: test("^(panic: |fatal error: |\\*\\*\\* Test killed|signal: |SIG[A-Z0-9]+: )");
def ev_crash: test("panic: |fatal error: |\\*\\*\\* Test killed|signal: |SIG[A-Z0-9]+: ");
def ev_end: . == "pass" or . == "fail" or . == "skip";
def evidence($rc):
  map(select(. != "") | (try fromjson catch null)) as $ev
  | [$ev[] | select(type != "object" or (.Action | type) != "string"
                    or (has("Package") and (.Package | type) != "string")
                    or (has("Test") and ((.Test | type) != "string" or .Test == "" or (has("Package") | not))))] as $bad
  | (reduce ($ev[] | objects | select((.Package | type) == "string" and (.Action | type) == "string"
                                       and ((has("Test") | not) or ((.Test | type) == "string" and .Test != "")))) as $e ({};
       $e.Package as $p
       | (if $e.Action == "output" and (($e.Output // "") | tostring | split("\n") | any(.[]; ev_diag))
          then .[$p].diag = true else . end)
       | if ($e | has("Test")) then
           (if $e.Action == "run" then .[$p].t[$e.Test].runs += 1
            elif ($e.Action | ev_end) then .[$p].t[$e.Test].ends += [$e.Action]
            else .[$p].t[$e.Test].runs += 0 end)
         elif ($e.Action | ev_end) then .[$p].res += [$e.Action]
         else .[$p].res += [] end)) as $P
  | ([$ev[] | objects | select(.Action == "output" and (.Package | type) == "string")]
     | group_by(.Package)
     | map({key: .[0].Package,
            value: {all: (map((.Output // "") | tostring) | join("")),
                    pkg: (map(select(has("Test") | not) | (.Output // "") | tostring) | join(""))}})
     | from_entries) as $O
  | ([$ev[] | objects | select(.Action == "fail")] | length > 0) as $anyfail
  | { fatal: (
        [ (if ($rc == 0 or $rc == 1) | not then "exited \($rc)" else empty end),
          (if ($bad | length) > 0 then "\($bad | length) output line(s) not a go test event" else empty end),
          (if $P == {} then "no go test results" else empty end),
          (if $rc == 1 and ($anyfail | not) then "exited 1 without reporting a failure" else empty end),
          (if $rc == 0 and $anyfail then "exited 0 but reported a failure" else empty end) ]
        + [ $P | to_entries[] | .key as $p | .value as $s | ($s.t // {}) as $T | ($s.res // []) as $R
            | ([$T | to_entries[] | select(.key | contains("/") | not) | (.value.ends // [])[]] | any(. == "fail")) as $tf
            | (if ($R | length) != 1 then "\($p): \($R | length) package results" else empty end),
              (if $s.diag or ($O[$p].pkg // "" | ev_crash) or ($O[$p].all // "" | split("\n") | any(.[]; ev_diag)) then "\($p): panicked or crashed (a panic:, fatal error:, *** Test killed or signal: line)" else empty end),
              ([$T | to_entries[] | select((.value.runs // 0) > ((.value.ends // []) | length)) | .key]
               | if length > 0 then "\($p): unfinished test run(s): \(.[0:5] | join(", "))" else empty end),
              ([$T | to_entries[] | select(((.value.ends // []) | length) > 1 and any(.value.ends[]; . == "fail")) | .key]
               | if length > 0 then "\($p): ran more than once with a failure (ambiguous): \(.[0:5] | join(", "))" else empty end),
              (if $R == ["fail"] and ($tf | not) then "\($p): failed outside any test (a build failure, TestMain or a crash)" else empty end),
              (if $R == ["pass"] and ([$T[] | (.ends // [])[]] | any(. == "fail")) then "\($p): passed with a failing test" else empty end) ]),
    packages: ($P | with_entries(select((.value.res // []) | length > 0) | .value |= .res[-1])),
    tests: ($P | map_values((.t // {}) | with_entries(select((.value.ends // []) | length > 0) | .value |= .ends[-1]))),
    top: ($P | map_values((.t // {}) | with_entries(select(.key | contains("/") | not) | .value |= ((.ends // []) | length)))) };
'

# rerun_evidence <log> <pkg> <top> <rc>: the evidence of one re-run, or
# null when the run is not a complete, well-formed run of <top> alone in
# <pkg>, or anything in it is fatal (EV_JQ: the same checks as every race
# run, so a test that passes before its run panics, is killed or fails
# outside any test earns nothing). The raw events are read in order (the last of
# repeated events would otherwise win). Every line is a JSON object with Package <pkg>, a known
# Action, and, if it has a Test key, a string naming <top> or a subtest of
# it; a package event has no Test key. Each test has at most one run event,
# before its one result, and no event after that result. The package result
# is the last event, pass or fail, fail exactly when go test exited
# non-zero, and a passing package has no failing or unfinished test.
# A package event (no Test key) is start (once, first), output or the
# result; <top> itself must have a result, and no subtest event comes after
# it. The bar is the main suite's: complete and consistent, not a proof
# against a test that fakes its own output (it could in the main run too).
# Evidence: {pkg, root, tests}: tests maps each test that passed to true; pkg
# is "pass" only when the package passed AND <top> passed in this run; root is
# <top>'s own result (pass, fail or skip).
rerun_evidence() {
  jq -Rn --arg p "$2" --arg t "$3" --argjson rc "$4" "$EV_JQ"'
    def target: type == "string" and (. == $t or startswith($t + "/"));
    def result: . == "pass" or . == "fail" or . == "skip";
    [inputs] as $lines
    | [$lines[] | (try fromjson catch null)] as $ev
    | if ($lines | evidence($rc) | .fatal | length) > 0 then null
      elif any($ev[]; type != "object"
             or .Package != $p
             or ((.Action | type) != "string")
             or (.Action | IN("start", "run", "pause", "cont", "output", "attr", "bench", "pass", "fail", "skip") | not)
             or (has("Test") and (.Test | target | not))
             or ((has("Test") | not) and (.Action | IN("start", "output", "pass", "fail", "skip") | not)))
      then null
      else
        (reduce $ev[] as $e ({ok: true, pkg: null, seen: false, tests: {}};
          if (.ok | not) then .
          elif .pkg != null then .ok = false
          elif $e.Action == "start" then (if .seen then .ok = false else .seen = true end)
          elif ($e | has("Test")) then
            ($e.Test) as $n | (.tests[$n] // {runs: 0, res: null}) as $s
            | .seen = true
            | if $s.res != null then .ok = false
              elif $n != $t and .tests[$t].res != null then .ok = false
              elif $e.Action == "run" then (if $s.runs > 0 then .ok = false else .tests[$n] = ($s | .runs = 1) end)
              elif ($e.Action | result) then .tests[$n] = ($s | .res = $e.Action)
              else .tests[$n] = $s end
          elif ($e.Action | result) then .pkg = $e.Action
          else .seen = true end)) as $st
        | if ($st.ok | not) then null
          elif ($st.pkg != "pass" and $st.pkg != "fail") then null
          elif (($st.pkg == "fail") != ($rc != 0)) then null
          elif $st.pkg == "pass" and any($st.tests[]; .res != "pass" and .res != "skip") then null
          elif any($st.tests[]; .res == null) then null
          elif $st.tests[$t].res == null then null
          else {pkg: (if $st.pkg == "pass" and $st.tests[$t].res == "pass" then "pass" else "fail" end),
                root: $st.tests[$t].res,
                tests: ([$st.tests | to_entries[] | select(.value.res == "pass") | {key, value: true}] | from_entries)}
          end
      end' "$1"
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

# --- Bats roots ---------------------------------------------------------------
# bats_filter <title>: the anchored --filter regex matching <title> alone.
bats_filter() { printf '^%s$' "$(printf '%s' "$1" | sed 's/[][\.*^$+?(){}|/]/\\&/g')"; }

# bats_result <tap> <title> <rc>: passed, failed or incomplete (REPEAT MODE).
bats_result() {
  case "$3" in 0) _br="ok 1 $2" ;; 1) _br="not ok 1 $2" ;; *) echo incomplete; return 0 ;; esac
  # A last line without its newline is a cut stream.
  if [ -s "$1" ] && [ "$(tail -c 1 "$1" | wc -l)" -eq 1 ] && ARB_R="$_br" awk '
       NR == 1 { if ($0 != "1..1") bad = 1; next }
       NR == 2 { if ($0 != ENVIRON["ARB_R"]) bad = 1; next }
       !/^#( |$)/ { bad = 1 }
       END { exit (NR >= 2 && !bad) ? 0 : 1 }' "$1"; then
    if [ "$3" -eq 0 ]; then echo passed; else echo failed; fi
  else echo incomplete; fi
}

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
  go_test "$_r" "$_c" "$@" > "$LOGS/$_n.json" 2> "$LOGS/$_n.stderr" || _rc=$?
  sem_release
  go_results "$LOGS/$_n.json" > "$TMP/$_n.res"
  suite_check "$TMP/$_n.res" "$_exp" "$_rc" "$LOGS/$_n.stderr"
}

# suite_check <results> <expected> <rc> <stderr>: 0 when the results are
# complete and consistent: some result, a final result for every package in
# <expected>, no test or package left unfinished, and a failure reported
# exactly when go test exited non-zero (<rc>). Else 1 with SUITE_ERR set.
suite_check() {
  _sc_r="$1"; _sc_rc="$3"; _sc_e="$4"
  if ! jq -e '(.packages | length) + (.tests | length) > 0' "$_sc_r" >/dev/null; then
    SUITE_ERR="go test produced no results ($(why "$_sc_rc" "$_sc_e"))"; return 1
  fi
  if ! jq -Rn --slurpfile r "$_sc_r" '[inputs | select(. != "") | select(($r[0].packages[.] // null) == null)]' \
       "$2" > "$_sc_r.missing"; then
    SUITE_ERR="cannot check the go test results for the expected packages ($(why "$_sc_rc" "$_sc_e"))"; return 1
  fi
  if ! jq -e 'length == 0' "$_sc_r.missing" >/dev/null; then
    SUITE_ERR="go test reported no result for expected package(s): $(jq -r '.[0:10] | join(", ")' "$_sc_r.missing") ($(why "$_sc_rc" "$_sc_e"))"
    return 1
  fi
  if ! jq -e '(.incomplete | length) + (.unfinished | length) == 0' "$_sc_r" >/dev/null; then
    SUITE_ERR="incomplete go test results: $(jq -r '(.incomplete + (.unfinished | map(. + " (package)")))[0:10] | join("; ")' "$_sc_r") ($(why "$_sc_rc" "$_sc_e"))"
    return 1
  fi
  _failed="$(jq '[.packages[], .tests[][]] | any(. == "fail")' "$_sc_r")" || _failed=""
  case "$_failed" in true|false) ;; *) SUITE_ERR="cannot read the go test results"; return 1 ;; esac
  if [ "$_sc_rc" -ne 0 ] && [ "$_failed" != true ]; then
    SUITE_ERR="go test exited $_sc_rc without reporting a failure ($(why "$_sc_rc" "$_sc_e"))"; return 1
  fi
  if [ "$_sc_rc" -eq 0 ] && [ "$_failed" = true ]; then
    SUITE_ERR="go test exited 0 but reported failures"; return 1
  fi
  return 0
}

# race_suite <sha> <root> <name> <expected> <dirs-file>: go test -race on
# the package directories of <dirs-file> (a snapshot of <sha> in <root>);
# results in $TMP/<name>.res (go_results' shape), events in
# $LOGS/<name>.json. Directories are read one per line: split on newlines
# only, globbing off, and each reaches go test as one argument, so a
# directory name (always ./<path> or .) can never add a flag. (Paths with a
# control character, newline included, are refused upstream.)
# RACE SHARDS. A package whose _test.go files at <sha> declare at least
# RACE_SHARD_MIN top-level tests (src_decl: read from the source, never from
# a run of the package) runs as shards (shard_jobs): one go test -race -run
# '^(A|B|...)$' <dir> per non-empty shard 1..RACE_SHARDS-1, a declared
# test's shard being a hash of its name, and one catch-all go test -race
# -skip '^(every name of those shards)$' <dir>, which runs the rest: the
# names hashed to the last shard and the examples (src_files and src_decl
# leave nothing else undeclared: a package they cannot fully read runs
# unsharded). Each runs
# on its own fresh snapshot, under its own semaphore slot, all at once; the
# other packages run as one go test -race, as before, at the same time.
# Every run is judged whole first (EV_JQ's evidence): anything fatal in any
# run, sharded or not, fails the race gate before any baseline comparison or
# re-run could excuse it. Then the shards must cover the declared names
# exactly: each declared name has exactly one result, in its own shard, no
# declared name runs in another, and every expected package has a result.
# Before the merge, the collected records must match the schedule (the jobs
# file) one for one, by count and by job id.
# The runs' results merge into one: a package passes only if every run of
# it passed. TestMain runs once per shard; its output stays in the merged
# log. Every count is checked, and job ids come from a counter, each its own
# directory (a duplicate fails). Sets SUITE_WAIT (the longest run wait),
# SUITE_ERR and RACE_SHARDED (a note on the sharded packages). Returns 0
# with complete, consistent results; 1 otherwise; 2 on a semaphore problem.
race_suite() {
  _rs_sha="$1"; _rs_root="$2"; _rs_n="$3"; _rs_exp="$4"; _rs_dirs="$5"
  SUITE_ERR="incomplete: cannot prepare the go test -race runs"; SUITE_WAIT=0; RACE_SHARDED=""
  _rs_d="$TMP/$_rs_n.jobs"
  rm -rf "$_rs_d" && mkdir "$_rs_d" && : > "$_rs_d/plain" && : > "$_rs_d/jobs" || return 1
  RS_JOBS=0
  _rs_ifs="$IFS"; set -f
  IFS='
'
  # shellcheck disable=SC2013 # one directory per line, by design
  for _rs_dir in $(cat "$_rs_dirs"); do
    IFS="$_rs_ifs"; set +f
    _rs_st=3
    if [ "$RACE_SHARDS" -gt 1 ] && src_many "$_rs_sha" "$_rs_dir" \
       && src_files "$_rs_root" "$_rs_dir" "$_rs_d/files" && src_decl "$_rs_sha" "$_rs_dir" "$_rs_d/files" "$_rs_d/decl"; then
      _rs_st=0
      shard_jobs "$_rs_sha" "$_rs_root" "$_rs_n" "$_rs_dir" "$_rs_d" || _rs_st=$?
    fi
    case "$_rs_st" in
      0) ;;
      3) printf '%s\n' "$_rs_dir" >> "$_rs_d/plain" || { IFS="$_rs_ifs"; set +f; return 1; } ;;
      *) IFS="$_rs_ifs"; set +f; return 1 ;;
    esac
  done
  IFS="$_rs_ifs"; set +f
  if [ -s "$_rs_d/plain" ]; then
    new_job "$_rs_d" || return 1
    : > "$_rs_d/$JOB/names" || return 1
    printf '%s\t%s\t%s\tplain\t\n' "$JOB" "$_rs_root" "$LOGS/$_rs_n.stderr" >> "$_rs_d/jobs" || return 1
  fi
  # Launch every run, then wait for all of them.
  : > "$_rs_d/pids" || return 1
  while IFS="$(printf '\t')" read -r _rs_j _rs_r _rs_e _rs_k _rs_p; do
    job_run "$_rs_d/$_rs_j" "$_rs_r" "$_rs_e" &
    printf '%s\n' "$!" >> "$_rs_d/pids"
    : > "$TMP/run/$!"
  done < "$_rs_d/jobs"
  while IFS= read -r _rs_pid; do wait "$_rs_pid" || true; rm -f "$TMP/run/$_rs_pid"; done < "$_rs_d/pids"
  # The shards' own snapshots go (the plain run uses <root>, the caller's).
  while IFS="$(printf '\t')" read -r _rs_j _rs_r _rs_e _rs_k _rs_p; do
    [ "$_rs_k" = plain ] || { chmod -R u+w "$_rs_r" 2>/dev/null; rm -rf "$_rs_r"; }
  done < "$_rs_d/jobs"
  # Collect: the merged log, and each run's evidence, judged whole.
  : > "$LOGS/$_rs_n.json" && : > "$_rs_d/all.ndjson" || return 1
  _rs_jw=0; _rs_jn=0
  while IFS="$(printf '\t')" read -r _rs_j _rs_r _rs_e _rs_k _rs_p; do
    _rs_jd="$_rs_d/$_rs_j"
    if [ -f "$_rs_jd/semerr" ]; then
      SUITE_ERR="$(cat "$_rs_jd/semerr")"; _rs_w="$(cat "$_rs_jd/semwait")"
      is_count "$_rs_w" || _rs_w=0
      SUITE_WAIT=$((SUITE_WAIT + _rs_w)); return 2
    fi
    [ -f "$_rs_jd/done" ] || { SUITE_ERR="a go test -race run ($_rs_j) did not finish"; return 1; }
    SUITE_ERR="incomplete: cannot read the results of a go test -race run ($_rs_j)"
    read -r _rs_rc _rs_w < "$_rs_jd/done" || return 1
    is_count "$_rs_rc" && is_count "$_rs_w" || return 1
    [ "$_rs_w" -le "$_rs_jw" ] || _rs_jw="$_rs_w"
    cat "$_rs_jd/log" >> "$LOGS/$_rs_n.json" || return 1
    jq -Rn --argjson rc "$_rs_rc" "$EV_JQ"'[inputs] | evidence($rc)' "$_rs_jd/log" > "$_rs_jd/ev" || return 1
    jq -e '(.fatal | type) == "array" and (.packages | type) == "object" and (.tests | type) == "object"
           and (.top | type) == "object"' "$_rs_jd/ev" >/dev/null || return 1
    if ! jq -e '.fatal == []' "$_rs_jd/ev" >/dev/null; then
      _rs_why="$(jq -r '.fatal[0:3] | join("; ")' "$_rs_jd/ev")" || _rs_why="unreadable"
      SUITE_ERR="go test -race ($_rs_j${_rs_p:+, $_rs_p}): $_rs_why ($(why "$_rs_rc" "$_rs_e"))"; return 1
    fi
    jq -c --arg j "$_rs_j" --arg k "$_rs_k" --arg p "$_rs_p" --rawfile names "$_rs_jd/names" '
      {j: $j, kind: $k, pkg: $p, names: ($names | split("\n") | map(select(. != ""))), ev: .}' \
      "$_rs_jd/ev" >> "$_rs_d/all.ndjson" || return 1
    _rs_jn=$((_rs_jn + 1))
  done < "$_rs_d/jobs"
  [ "$_rs_jn" -eq "$RS_JOBS" ] || { SUITE_ERR="incomplete: not every go test -race run gave one result"; return 1; }
  # The records themselves, against the schedule (the jobs file, written
  # before any run): one record per scheduled run, by count and by id, or no
  # merge (a step that loses or mislabels a record and still succeeds must
  # never leave a run's results out).
  SUITE_ERR="incomplete: not every go test -race run gave one record"
  cut -f 1 "$_rs_d/jobs" > "$_rs_d/sched" || return 1
  _rs_sn="$(nlines "$_rs_d/sched")" && _rs_cn="$(nlines "$_rs_d/all.ndjson")" || return 1
  [ "$_rs_sn" -eq "$RS_JOBS" ] && [ "$_rs_cn" -eq "$_rs_sn" ] || return 1
  jq -e -s --rawfile s "$_rs_d/sched" \
    '([.[].j] | sort) == ($s | split("\n") | map(select(. != "")) | sort)' "$_rs_d/all.ndjson" >/dev/null || return 1
  SUITE_WAIT=$((SUITE_WAIT + _rs_jw))
  # Merge, and check the shards' coverage of the declared names.
  SUITE_ERR="incomplete: cannot merge the go test -race results"
  jq -s --rawfile exp "$_rs_exp" '
    def comb(a; b): if a == null then b elif a == "fail" or b == "fail" then "fail"
                    elif a == "pass" or b == "pass" then "pass" else b end;
    def set: map({key: ., value: true}) | from_entries;
    . as $J
    | ([$J[] | select(.kind != "plain") | .pkg] | unique) as $SP
    | {problems: (
         (if ([$J[].j] | length) != ([$J[].j] | unique | length) then ["a run id used twice"] else [] end)
         + [$SP[] as $p | [$J[] | select(.pkg == $p)] as $R
            | ([$R[] | .names[]]) as $all | ($all | set) as $D
            | (if ($all | length) != ($all | unique | length) then "\($p): a name in two shards" else empty end),
              (if ([$R[] | select(.kind == "catch")] | length) != 1 then "\($p): not one catch-all run" else empty end),
              ($R[] | . as $r | ($r.ev.top[$p] // {}) as $T | ($r.names | set) as $A
               | (if ($r.ev.packages[$p] // null) == null then "\($p): no package result from \($r.j)" else empty end),
                 ($r.names[] | select(($T[.] // 0) != 1) | "\($p) \(.): \($T[.] // 0) result(s) in its shard (\($r.j)), not 1"),
                 ($T | keys[] | select($A[.] != true) | select($r.kind != "catch" or $D[.] == true)
                  | "\($p) \(.): ran in \($r.j), not its shard"))]
         + [$exp | split("\n")[] | select(. != "") | . as $q
            | select(any($J[]; .ev.packages[$q] != null) | not) | "\(.): no package result"]),
       packages: (reduce ($J[] | .ev.packages | to_entries[]) as $e ({}; .[$e.key] = comb(.[$e.key]; $e.value))),
       tests: (reduce ($J[] | .ev.tests | to_entries[] | .key as $p | .value | to_entries[] | {p: $p, t: .key, v: .value}) as $e
                ({}; .[$e.p][$e.t] = comb(.[$e.p][$e.t]; $e.v))),
       incomplete: [], unfinished: []}' "$_rs_d/all.ndjson" > "$_rs_d/merged" || return 1
  jq -e '(.problems | type) == "array" and (.packages | type) == "object" and (.tests | type) == "object"' \
    "$_rs_d/merged" >/dev/null || return 1
  if ! jq -e '.problems == []' "$_rs_d/merged" >/dev/null; then
    SUITE_ERR="incomplete go test -race results: $(jq -r '.problems[0:10] | join("; ")' "$_rs_d/merged" || echo unreadable)"
    return 1
  fi
  jq '{packages, tests, incomplete, unfinished}' "$_rs_d/merged" > "$TMP/$_rs_n.res" || return 1
  SUITE_ERR=""
  return 0
}

# is_count <value>: a non-negative integer in decimal digits.
is_count() { case "$1" in ''|*[!0-9]*) return 1 ;; esac; }

# nlines <file>: its number of lines, checked (no output and status 1 when
# wc fails or says something else).
nlines() {
  _nl="$(wc -l < "$1")" || return 1
  _nl="$(printf '%s' "$_nl" | tr -d ' ')"
  is_count "$_nl" || return 1
  printf '%s\n' "$_nl"
}

# jlen <file>: the length of the JSON array or object in <file>, checked
# like nlines (a jq failure is never a zero).
jlen() {
  _jl="$(jq length "$1")" || return 1
  is_count "$_jl" || return 1
  printf '%s\n' "$_jl"
}

# new_job <jobs-dir>: the next job id (JOB), from race_suite's counter
# RS_JOBS, and its directory, made new (an existing one fails).
new_job() {
  RS_JOBS=$((RS_JOBS + 1)); JOB="j$RS_JOBS"
  mkdir "$1/$JOB"
}

# job_run <job-dir> <root> <stderr>: one go test -race run of race_suite,
# under its own semaphore slot (run in the background, named in $TMP/run so
# cleanup stops it, even while it waits for a slot). A shard runs
# <job-dir>/{mode,re,dir} (-run or -skip <re> <dir>); the plain run the
# directories of <job-dir>/../plain. Writes <job-dir>/log and, when it ran,
# <job-dir>/done ("<rc> <wait>"), or <job-dir>/semerr and semwait.
job_run() {
  _jr_d="$1"; _jr_r="$2"
  # The run's own copy of the evidence (6), recording (5) and reuse (4)
  # locks: closed, so a run outliving the gate can never hold them.
  exec 4>&- 5>&- 6>&-
  if sem_acquire; then :; else
    printf '%s\n' "$SEM_ERR" > "$_jr_d/semerr"; printf '%s\n' "$SEM_WAIT" > "$_jr_d/semwait"; return 0
  fi
  _jr_rc=0
  if [ -f "$_jr_d/mode" ]; then
    go_test "$_jr_r" "$_jr_r" -race "$(cat "$_jr_d/mode")" "$(cat "$_jr_d/re")" "$(cat "$_jr_d/dir")" > "$_jr_d/log" 2> "$3" || _jr_rc=$?
  else
    set -f
    IFS='
'
    # shellcheck disable=SC2046 # split on newlines only, globbing off
    go_test "$_jr_r" "$_jr_r" -race $(cat "$_jr_d/../plain") > "$_jr_d/log" 2> "$3" || _jr_rc=$?
  fi
  sem_release
  printf '%s %s\n' "$_jr_rc" "$SEM_WAIT" > "$_jr_d/done"
}

# src_many <sha> <dir>: 0 when the _test.go files of <dir> at <sha> hold at
# least RACE_SHARD_MIN lines starting "func Test" or "func Fuzz" (one git
# grep: a first look, so small packages skip src_decl's per-file read). Any
# failure is 1: the package runs unsharded.
src_many() {
  if [ "$2" = . ]; then _sm_spec=':(glob)*_test.go'; else _sm_spec=":(glob)${2#./}/*_test.go"; fi
  _sm_rc=0
  tg grep -h -E '^func (Test|Fuzz)' "$1" -- "$_sm_spec" > "$TMP/src_many" 2>/dev/null || _sm_rc=$?
  [ "$_sm_rc" -le 1 ] || return 1
  _sm_n="$(nlines "$TMP/src_many")" || return 1
  [ "$_sm_n" -ge "$RACE_SHARD_MIN" ]
}

# src_files <root> <dir> <out>: the _test.go files go builds for <dir>'s
# tests in the race run, one name per line, asked of go itself, never
# guessed from file names or build lines: go list -race (the race run's own
# build, so its GOOS, GOARCH, tags and environment) of TestGoFiles and
# XTestGoFiles, through the runner (the gate container: branch code never
# runs on the host) in the snapshot <root>, under its own semaphore slot.
# The answer is framed, since a go list that exits 0 can still be cut short
# (it does not check its last flush): first "<n> <m>" (the two lists'
# lengths), then the names, then the line ARB-END, and nothing after it.
# Returns 1 (the package runs unsharded) when no slot comes, go list fails,
# the frame is missing or broken (no or another count line, no end marker,
# a line after it, a name count other than n + m), or a name is not a plain
# *_test.go file name.
src_files() {
  sem_acquire || return 1
  _sf_rc=0
  run_in "$1" "$1" go list -race \
    -f '{{len .TestGoFiles}} {{len .XTestGoFiles}}{{"\n"}}{{range .TestGoFiles}}{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{.}}{{"\n"}}{{end}}ARB-END' \
    "$2" > "$3.raw" 2> "$3.err" || _sf_rc=$?
  sem_release
  [ "$_sf_rc" -eq 0 ] || return 1
  LC_ALL=C awk -v out="$3" '
    BEGIN { printf "" > out; bad = 0; fin = 0; n = 0; want = -1 }
    NR == 1 { if ($0 !~ /^[0-9]+ [0-9]+$/) bad = 1; split($0, c, " "); want = c[1] + c[2]; next }
    fin { bad = 1; next }
    $0 == "ARB-END" { fin = 1; next }
    !/^[A-Za-z0-9][A-Za-z0-9._+-]*_test\.go$/ { bad = 1 }
    { print > out; n++ }
    END { if (!fin || n != want) bad = 1; exit bad }' "$3.raw"
}

# src_decl <sha> <dir> <files> <out>: the top-level tests the _test.go files
# go builds for the race run (<files>, from src_files) declare at <sha>, one
# per line, sorted, read from the source alone (never from a run of branch
# code): every line "func TestX(t *testing.T) {" or "func FuzzX(f
# *testing.F) {" in gofmt's form (X empty or starting with an ASCII capital,
# digit or _, then ASCII letters, digits and _; the parameter named or
# not). Files go leaves out of this build are not read: their tests never
# run. The names must be every test go can run here (each must then report
# exactly one result, in the catch-all too, so a TestMain that stops early,
# -failfast or no m.Run, shows as a missing result and fails the gate), or
# the package runs unsharded: returns 1 when git fails; a listed file is not
# a regular file in the tree at <sha>; a line starting "func" declares a
# function named Test or Fuzz followed by anything but a lowercase ASCII
# letter (go's test rule) in any other form (TestMain(*testing.M) in
# gofmt's form is no test and is allowed; any other TestMain is not), or is
# not followed on its line by a name or a receiver; a line with no "//"
# ends in "func" or "func Name"; the count of "func Test.../func Fuzz...(" anywhere on any
# line (after a comment too) differs from the declarations accepted, or the
# count of the word TestMain (on lines not starting with //) from the gofmt
# TestMain declarations accepted;
# or a name is declared twice (an internal and an external test). Only
# examples are left for the catch-all to find.
src_decl() {
  if [ "$2" = . ]; then _sd_t="$1"; else _sd_t="$1:${2#./}"; fi
  tg ls-tree "$_sd_t" > "$4.tree" || return 1
  LC_ALL=C awk -F '\t' '
    NR == FNR { want[$0] = 1; next }
    ($2 in want) { split($1, m, " "); got[$2] = 1
      if (m[2] == "blob" && (m[1] == "100644" || m[1] == "100755")) print m[3]; else bad = 1 }
    END { for (f in want) if (!(f in got)) bad = 1; exit bad }' "$3" "$4.tree" > "$4.blobs" || return 1
  : > "$4.src" || return 1
  while IFS= read -r _sd_b; do
    printf '\001FILE\n' >> "$4.src" || return 1
    tg cat-file blob "$_sd_b" >> "$4.src" || return 1
    printf '\n' >> "$4.src" || return 1
  done < "$4.blobs"
  LC_ALL=C awk -v names="$4.names" '
    # count(s, re): the matches of re in s, left to right, none overlapping.
    function count(s, re,  k) { k = 0; while (match(s, re)) { k++; s = substr(s, RSTART + RLENGTH) }; return k }
    BEGIN { printf "" > names; bad = 0; acc = 0; raw = 0; mains = 0; mraw = 0 }
    /^\001FILE$/ { next }
    # Completeness: every "func Test.../func Fuzz...(" anywhere on any line
    # (after a comment too), and every TestMain outside a // comment line (a
    # doc comment names it), must be one accepted below;
    # a line (with no //) ending in func or func Name, the rest on the next
    # line, too.
    { raw += count($0, "func[ \t\r\f\v]*(Test|Fuzz)[A-Za-z0-9_]*[ \t\r\f\v]*[(]")
      if ($0 !~ /^[ \t]*\/\//) mraw += count($0, "(^|[^A-Za-z0-9_])TestMain([^A-Za-z0-9_]|$)") }
    $0 !~ /\/\// && /(^|[^A-Za-z0-9_])func([ \t]+[A-Za-z0-9_]*)?[ \t]*$/ { bad = 1 }
    /^func Test([A-Z0-9_][A-Za-z0-9_]*)?\(([A-Za-z_][A-Za-z0-9_]* )?\*testing\.T\) [{]/ ||
    /^func Fuzz([A-Z0-9_][A-Za-z0-9_]*)?\(([A-Za-z_][A-Za-z0-9_]* )?\*testing\.F\) [{]/ {
      x = $0; sub(/^func /, "", x); sub(/\(.*/, "", x); print x > names; acc++; next }
    /^func TestMain\(([A-Za-z_][A-Za-z0-9_]* )?\*testing\.M\) [{]/ { acc++; mains++; next }
    /^[ \t]*func([^A-Za-z0-9_]|$)/ {
      r = $0; sub(/^[ \t]*func[ \t]*/, "", r)
      if (r ~ /^\(/) next
      if (r !~ /^[A-Za-z_]/ || r ~ /^(Test|Fuzz)([^a-z]|$)/) bad = 1 }
    END { if (raw != acc || mraw != mains) bad = 1; exit bad }' "$4.src" || return 1
  LC_ALL=C sort "$4.names" > "$4" || return 1
  LC_ALL=C uniq -d "$4" > "$4.dup" || return 1
  [ ! -s "$4.dup" ]
}

# shard_of <shards>: each name on stdin as "<shard>\t<name>", <shard> in
# 1..<shards> by a hash of the name's bytes alone (never its position, so a
# new test moves no other).
shard_of() {
  LC_ALL=C awk -v n="$1" 'BEGIN { for (i = 1; i < 256; i++) o[sprintf("%c", i)] = i }
    { h = 0; for (i = 1; i <= length($0); i++) h = (h * 31 + o[substr($0, i, 1)]) % 2147483647
      print (h % n) + 1 "\t" $0 }'
}

# shard_jobs <sha> <root> <name> <dir> <jobs-dir>: the shards of <dir>, from
# its declared names in <jobs-dir>/decl: a -run job per non-empty shard
# 1..RACE_SHARDS-1 and the -skip catch-all (shard RACE_SHARDS's names, and
# the examples), each on its own fresh snapshot of <sha>:
# <jobs-dir>/<job>/{mode,re,dir,names} and a line in <jobs-dir>/jobs. The
# modulus is always RACE_SHARDS, so a test's shard depends on its name
# alone. Returns 0; 3 (run it unsharded) with fewer than RACE_SHARD_MIN
# names, no -run shard, or a pattern over RACE_RE_MAX bytes; 1 (SUITE_ERR)
# when a step fails or the shards' names are not exactly the declared ones.
RACE_RE_MAX=65536
shard_jobs() {
  SUITE_ERR="incomplete: cannot split the tests of $4 into shards"
  _sj_c="$(nlines "$5/decl")" || return 1
  [ "$_sj_c" -ge "$RACE_SHARD_MIN" ] || return 3
  _sj_p="$(printf '%s\n' "$4" | pkg_paths /dev/stdin)" || return 1
  [ -n "$_sj_p" ] || return 1
  shard_of "$RACE_SHARDS" < "$5/decl" > "$5/assigned" || return 1
  rm -rf "$5/plan" && mkdir "$5/plan" || return 1
  : > "$5/plan/skip" || return 1
  _sj_k=1; _sj_runs=0
  while [ "$_sj_k" -le "$RACE_SHARDS" ]; do
    awk -F '\t' -v k="$_sj_k" '$1 == k { print $2 }' "$5/assigned" > "$5/plan/$_sj_k" || return 1
    if [ "$_sj_k" -lt "$RACE_SHARDS" ] && [ -s "$5/plan/$_sj_k" ]; then
      cat "$5/plan/$_sj_k" >> "$5/plan/skip" || return 1
      _sj_runs=$((_sj_runs + 1))
    fi
    _sj_k=$((_sj_k + 1))
  done
  [ "$_sj_runs" -gt 0 ] || return 3
  # Every declared name in exactly one shard.
  _sj_k=1; : > "$5/plan/given" || return 1
  while [ "$_sj_k" -le "$RACE_SHARDS" ]; do cat "$5/plan/$_sj_k" >> "$5/plan/given" || return 1; _sj_k=$((_sj_k + 1)); done
  LC_ALL=C sort "$5/plan/given" > "$5/plan/given.sorted" || return 1
  cmp -s "$5/plan/given.sorted" "$5/decl" || return 1
  # The names are plain identifiers (src_decl): anchored whole, no escaping.
  _sj_k=1
  while [ "$_sj_k" -le "$RACE_SHARDS" ]; do
    if [ "$_sj_k" -lt "$RACE_SHARDS" ]; then _sj_f="$5/plan/$_sj_k"; else _sj_f="$5/plan/skip"; fi
    if [ -s "$_sj_f" ]; then
      awk 'BEGIN { printf "^(" } NR > 1 { printf "|" } { printf "%s", $0 } END { printf ")$" }' "$_sj_f" > "$5/plan/re.$_sj_k" || return 1
      _sj_b="$(wc -c < "$5/plan/re.$_sj_k")" || return 1
      _sj_b="$(printf '%s' "$_sj_b" | tr -d ' ')"
      is_count "$_sj_b" || return 1
      [ "$_sj_b" -le "$RACE_RE_MAX" ] || return 3
    fi
    _sj_k=$((_sj_k + 1))
  done
  _sj_k=1; _sj_n=0
  while [ "$_sj_k" -le "$RACE_SHARDS" ]; do
    if [ "$_sj_k" -lt "$RACE_SHARDS" ]; then
      if [ -s "$5/plan/$_sj_k" ]; then _sj_mode=-run; _sj_kind=shard; else _sj_k=$((_sj_k + 1)); continue; fi
    else
      _sj_mode=-skip; _sj_kind=catch
    fi
    new_job "$5" || return 1
    _sj_d="$5/$JOB"
    cp "$5/plan/$_sj_k" "$_sj_d/names" || return 1
    cp "$5/plan/re.$_sj_k" "$_sj_d/re" || return 1
    printf '%s' "$_sj_mode" > "$_sj_d/mode" || return 1
    printf '%s' "$4" > "$_sj_d/dir" || return 1
    fresh "$1" "$2.$JOB"
    printf '%s\t%s\t%s\t%s\t%s\n' "$JOB" "$2.$JOB" "$LOGS/$3.$JOB.stderr" "$_sj_kind" "$_sj_p" >> "$5/jobs" || return 1
    _sj_n=$((_sj_n + 1))
    _sj_k=$((_sj_k + 1))
  done
  SUITE_ERR=""
  RACE_SHARDED="$RACE_SHARDED; $4 in $_sj_n shards"
}

# write_baseline <res> <sha> <out-file>
write_baseline() {
  _os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  jq --arg sha "$2" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg os "$_os" --arg arch "$(uname -m)" \
     --arg cmd "go test -json -timeout $GO_TIMEOUT -count=1 ./..." '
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

# rec_lock <baseline-path> / rec_unlock: the base's recording lock (fd 5 on
# <path>.record.lock), held around "see what the baseline lacks, then record
# it", so two gates on one base never record the same thing at once: the
# second waits, then sees what the first recorded. --record-baseline takes it
# too. Waits without a limit (it would otherwise be recording the same
# thing), polling once a second, so a signal ends the wait at once. Branch
# code never inherits fd 5 (run_in closes it).
rec_lock() {
  command -v flock >/dev/null 2>&1 || { BL_LOCK_ERR="flock not found (needed to record a baseline)"; return 1; }
  exec 5>>"$1.record.lock" || { BL_LOCK_ERR="cannot open $1.record.lock"; return 1; }
  until flock -n 5; do
    [ "$?" -eq 1 ] || { exec 5>&-; BL_LOCK_ERR="cannot take the recording lock of $1"; return 1; }
    sleep 1
  done
}
rec_unlock() { exec 5>&-; }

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
  # Under the base's recording lock (held to the end): a gate or recorder
  # recording this base meanwhile finishes first, and nothing records into
  # it while this one runs (so --replace overwrites no coverage being added).
  rec_lock "$OUT" || fail "$BL_LOCK_ERR"
  [ "$REPLACE" = true ] || [ ! -e "$OUT" ] || refuse "a baseline of $S appeared meanwhile (--replace to overwrite it)"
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

if [ "$MODE" = repeat ]; then
  [ "$PLAN_OK" = true ] || refuse "no approved plan for this run: ${PLAN_ERR:-no --slice-key given}"
  jq -e '.test_defect == true and (.root_tests | length) == 1 and (.test_file | type) == "string"' "$TMP/plan.json" >/dev/null 2>&1 ||
    refuse "the approved plan is not a test_defect plan (decision 0066)"
  SEM_LIMIT="$ARB_TEST_SEM_LIMIT"
  R_DIR="$(jq -r '.root_tests[0].dir' "$TMP/plan.json")"
  R_NAME="$(jq -r '.root_tests[0].name' "$TMP/plan.json")"
  # The kind comes from the approved record alone; none means Go.
  R_KIND="$(jq -r '.root_tests[0].kind // "go"' "$TMP/plan.json")"
  R_RACE=""
  if [ "$R_KIND" = bats ]; then
    ! jq -e '.race == true' "$TMP/plan.json" >/dev/null 2>&1 || refuse "race is for Go tests; the approved root is a bats test"
    R_FILTER="$(bats_filter "$R_NAME")"
  else
    R_MOD="$(tg show "$B:go.mod" 2>/dev/null | awk '$1 == "module" { print $2; exit }' || true)"
    [ -n "$R_MOD" ] || refuse "no module path in the base go.mod"
    R_PKG="$R_MOD/$R_DIR"
    # Only the approved record opts into -race (JSON true, nothing else).
    if jq -e '.race == true' "$TMP/plan.json" >/dev/null 2>&1; then R_RACE=-race; fi
  fi
  REPEAT=20; R_PASS=0; R_FAIL=0; R_INC=0; R_WAIT=0; R_I=1
  SNAP="$TMP/snap"
  # Run logs stay temporary: only repeat.json is evidence (the secrets gate
  # never scans these).
  mkdir -p "$EV" "$TMP/repeat"
  while [ "$R_I" -le "$REPEAT" ]; do
    fresh "$H" "$SNAP"
    R_LOG="$TMP/repeat/$R_I"
    if sem_acquire; then
      R_WAIT=$((R_WAIT + SEM_WAIT))
      R_RC=0
      if [ "$R_KIND" = bats ]; then
        run_in "$SNAP" "$SNAP" bats --tap --filter "$R_FILTER" "$R_DIR" \
          > "$R_LOG.tap" 2> "$R_LOG.stderr" || R_RC=$?
        sem_release
        R_RES="$(bats_result "$R_LOG.tap" "$R_NAME" "$R_RC")"
      else
        go_test "$SNAP" "$SNAP" ${R_RACE:+"$R_RACE"} -count=1 -run "^($R_NAME)\$" "$R_PKG" \
          > "$R_LOG.json" 2> "$R_LOG.stderr" || R_RC=$?
        sem_release
        R_RES="$(rerun_evidence "$R_LOG.json" "$R_PKG" "$R_NAME" "$R_RC" |
          jq -r 'if . == null then "incomplete" elif .root == "fail" then "failed"
                 elif .root == "pass" and .pkg == "pass" then "passed" else "incomplete" end')"
      fi
      case "$R_RES" in
        passed) R_PASS=$((R_PASS + 1)) ;;
        failed) R_FAIL=$((R_FAIL + 1)) ;;
        *) R_INC=$((R_INC + 1)) ;;
      esac
    else
      R_WAIT=$((R_WAIT + SEM_WAIT)); R_INC=$((R_INC + 1))
    fi
    R_I=$((R_I + 1))
  done
  jq -n --arg h "$H" --arg b "$B" --arg run "$INIT_RUN" --arg runner "$RUNNER_KIND" --arg psha "$PLAN_SHA" \
    --arg d "$R_DIR" --arg n "$R_NAME" --argjson c "$REPEAT" --argjson p "$R_PASS" --argjson f "$R_FAIL" \
    --argjson i "$R_INC" --argjson w "$R_WAIT" --arg race "$R_RACE" '
    {head_sha: $h, base_sha: $b, run_id: $run, runner: $runner, plan_sha256: $psha,
     root: {dir: $d, name: $n}, count: $c, complete: ($p + $f), passed: $p, failed: $f,
     incomplete: $i, semaphore_wait_seconds: $w}
    + (if $race == "-race" then {race: true} else {} end)' > "$TMP/repeat.json"
  arb_put "$TMP/repeat.json" "$EV/repeat.json" || fail "cannot record the repeat evidence"
  cat "$TMP/repeat.json"
  exit 0
fi

# This run's earlier logs of a full pass of this commit are set aside: when
# that very pass is given back (reuse_give), they are its logs still.
if [ -d "$EV/logs" ] && jq -e '.verdict == "pass" and .partial == false' "$EV/summary.json" >/dev/null 2>&1; then
  mv "$EV/logs" "$TMP/logs.kept" 2>/dev/null || true
fi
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
echo '[]' > "$TMP/new.json"
echo '[]' > "$TMP/flaky.json"
JUDGE=false

# --- reuse (REUSE in the header) ------------------------------------------
# plan_norm <plan>: the plan with the ticked box of each real task step made
# open, by plan-progress.sh's own rule for a step (its box_of and analyze):
# after the front matter, inside a "Task" section. ARB-review approves the
# plan with its boxes ticked; nothing else may differ, and [n/a] is not a
# tick. The last line says whether the plan ended in a newline.
plan_norm() {
  [ "$(tr -d '\000' < "$1" | wc -c)" -eq "$(wc -c < "$1")" ] || return 1
  awk '
    { L[NR] = $0 "" }
    END {
      fm = 0
      if (NR >= 1 && L[1] == "---") for (i = 2; i <= NR; i++) if (L[i] == "---") { fm = i; break }
      for (i = 1; i <= NR; i++) {
        l = L[i]
        if (i > fm) {
          if (l ~ /^#{2,4}[ \t]+Task([^A-Za-z0-9_]|$)/) cur = 1
          else if (l ~ /^#{1,6}[ \t]/) cur = 0
          else if (cur && l ~ /^[ \t]*[-*] \[[xX]\]/ && l !~ /^[ \t]*[-*] \[[xX]\]\(/) sub(/\[[xX]\]/, "[ ]", l)
        }
        print l
      }
    }' "$1" && tail -c 1 "$1" | od -An -c
}

# reuse_match: $TMP/match.json, everything a pass must match exactly to stand
# for this run (docs/slices/GATES-reuse-identical-commit.md lists it), and
# REUSE_KEY, its SHA-256. A new input that can decide whether a gate passes
# belongs here. The shared tamper gate and the image are pinned on the way:
# the run uses the copy hashed here, and the image by its immutable id.
# Returns 1 when any of it cannot be established: no reuse for this run.
# The locale is matched because the tools here sort and compare by it.
reuse_match() {
  _rm_t='{}'
  for _rm_f in $TOOLS; do
    _rm_h="$(arb_sha256 < "$HERE"/"$_rm_f")" && [ "${#_rm_h}" -eq 64 ] || return 1
    _rm_t="$(printf '%s' "$_rm_t" | jq -c --arg k "$_rm_f" --arg v "$_rm_h" '.[$k] = $v')" || return 1
  done
  # tamper-gate.sh's own default when none is named.
  arb_shared_gate "${SHARED:-$TR/bin/tamper-gate.sh}" "$TR/evidence/$INIT_RUN" || return 1
  _rm_h="$(arb_sha256 < "$TR/evidence/$INIT_RUN/shared-gate.sh")" && [ "${#_rm_h}" -eq 64 ] || return 1
  _rm_t="$(printf '%s' "$_rm_t" | jq -c --arg v "$_rm_h" '.shared = $v')" || return 1
  _rm_e="${ARB_GATE_ENGINE:-docker}"
  case "$_rm_e:${ARB_GATE_IMAGE:-}" in docker:[!-]*|podman:[!-]*) ;; *) return 1 ;; esac
  _rm_i="$(timeout -s KILL 30 "$_rm_e" image inspect --format '{{.Id}}' "$ARB_GATE_IMAGE" 2>/dev/null)" || return 1
  printf '%s\n' "$_rm_i" | jq -Rse 'test("^(sha256:)?[0-9a-f]{64}\n$")' >/dev/null || return 1
  plan_norm "$TMP/plan.md" > "$TMP/plan.norm" || return 1
  _rm_p="$(arb_sha256 < "$TMP/plan.norm")" && [ "${#_rm_p}" -eq 64 ] || return 1
  getlist named_tests | jq -Rn '[inputs] | unique' > "$TMP/reuse.named" || return 1
  _rm_r=false
  if [ "$TIER" != R1 ] && { [ -s "$TMP/race.dirs" ] || [ "$RACE_ALL" = true ]; }; then _rm_r=true; fi
  jq -ncS --arg h "$H" --arg b "$B" --argjson tools "$_rm_t" --arg image "$_rm_i" --arg gates "$ALL_GATES" \
    --arg tier "$TIER" --argjson race "$_rm_r" --slurpfile named "$TMP/reuse.named" --arg p "$_rm_p" --slurpfile P "$TMP/plan.json" \
    --arg gt "$GO_TIMEOUT" --arg rt "$RACE_TIMEOUT" --arg rs "$RACE_SHARDS" --arg rm "$RACE_SHARD_MIN" --arg bos "$BASELINE_OS" \
    --arg sl "$SEM_LIMIT" --arg st "$SEM_TIMEOUT" --arg mem "${ARB_GATE_MEMORY:-}" --arg cpus "${ARB_GATE_CPUS:-}" \
    --arg lc "${LC_ALL:-}|${LC_COLLATE:-}|${LC_CTYPE:-}|${LANG:-}" \
    --arg engine "$_rm_e" --arg gomod "${ARB_GATE_GOMODCACHE:-}" --arg npm "${ARB_GATE_NPM_CACHE:-}" '
    { head: $h, base: $b, tools: $tools, image: $image, gates: ($gates | split(" ")), tier: $tier, race: $race,
      named_tests: $named[0],
      limits: {go_test: $gt, race_test: $rt, race_shards: $rs, race_shard_min: $rm, baseline_os: $bos,
               sem_limit: $sl, sem_timeout: $st, memory: $mem, cpus: $cpus, locale: $lc, engine: $engine, gomodcache: $gomod, npm_cache: $npm},
      plan: {normalized_sha256: $p, record: ($P[0] | del(.plan_sha256, .plan_hash, .plan_file, .run_id, .recorded_at))} }' \
    > "$TMP/match.json" || return 1
  REUSE_KEY="$(arb_sha256 < "$TMP/match.json")" && [ "${#REUSE_KEY}" -eq 64 ] || return 1
  SHARED="$TR/evidence/$INIT_RUN/shared-gate.sh"
  ARB_GATE_IMAGE="$_rm_i"; export ARB_GATE_IMAGE
}

# bl_digest <baseline> <race-dirs>: the SHA-256 of what a pass depends on in a
# baseline: its commit, its platform, the ordinary results, and the race
# results of the packages this diff reaches (race.dirs). Coverage another run
# adds for other packages changes nothing here.
bl_digest() {
  pkg_paths "$2" > "$TMP/digest.pkgs" || return 1
  jq -cS --rawfile d "$2" --rawfile p "$TMP/digest.pkgs" '
    def lines: split("\n") | map(select(. != ""));
    ($d | lines) as $D | ($p | lines) as $P
    | def raced: with_entries(select(.key as $k | $P | index([$k]) != null));
    {version, sha, os, arch, packages, tests,
     race: {covered: ((.race.covered // []) | map(select(. as $c | $D | index([$c]) != null)) | unique),
            packages: ((.race.packages // {}) | raced), tests: ((.race.tests // {}) | raced)}}' "$1" > "$TMP/digest.json" || return 1
  _bd="$(arb_sha256 < "$TMP/digest.json")" && [ "${#_bd}" -eq 64 ] || return 1
  printf '%s' "$_bd"
}

# pass_digest <record>: the SHA-256 of a record's content, but for the digest
# it carries itself.
pass_digest() { jq -cS 'del(.digest)' "$1" > "$TMP/digest.in" && arb_sha256 < "$TMP/digest.in"; }

# reuse_hit: gives this run the stored pass for REUSE_KEY, when there is one
# that is whole and still counts, as its own evidence: the findings, the
# provenance, then the summary (last: nothing reads evidence without it).
# A record counts only exactly as reuse_publish wrote it (its digest): what it
# says then needs no second judgement here, for the same tools judged the same
# commits (match). Runs under the reuse lock. Returns 1, no evidence left
# behind, on any doubt, with the reason in REUSE_WHY.
reuse_hit() {
  _rh="$TR/reuse/$H/$REUSE_KEY.json"
  if [ "$REUSE_NEW" = true ] && [ -e "$_rh" ]; then REUSE_WHY="the stored pass was revoked"; return 1; fi
  if [ ! -e "$_rh" ] && [ ! -L "$_rh" ]; then REUSE_WHY="no stored pass matches"; return 1; fi
  REUSE_WHY="the stored pass is not as this script wrote it"
  arb_owned "$_rh" f && cp "$_rh" "$TMP/pass.json" 2>/dev/null && arb_strict_json "$TMP/pass.json" || return 1
  _rh_d="$(pass_digest "$TMP/pass.json" 2>/dev/null)" && [ "${#_rh_d}" -eq 64 ] || return 1
  jq -e --arg d "$_rh_d" '.digest == $d' "$TMP/pass.json" >/dev/null 2>&1 || return 1
  jq -e --arg g "$REUSE_GEN" '.generation == $g' "$TMP/pass.json" >/dev/null || { REUSE_WHY="the stored pass was revoked"; return 1; }
  jq -e --slurpfile M "$TMP/match.json" --arg key "$REUSE_KEY" '
    .version == 1 and .key == $key and .match == $M[0]
    and .summary.verdict == "pass" and .summary.partial == false' "$TMP/pass.json" >/dev/null || return 1
  # The baseline the pass was judged against, as it is now.
  REUSE_WHY="the baseline differs from the stored pass's"
  jq -r '.baseline.race_dirs[]' "$TMP/pass.json" > "$TMP/pass.dirs" || return 1
  [ -f "$BL_DIR/$B.json" ] && cp "$BL_DIR/$B.json" "$TMP/pass.bl" 2>/dev/null && bl_valid "$TMP/pass.bl" || return 1
  _rh_d="$(bl_digest "$TMP/pass.bl" "$TMP/pass.dirs")" || return 1
  [ "$_rh_d" = "$(jq -r .baseline.digest "$TMP/pass.json")" ] || return 1
  if reuse_give; then return 0; fi
  REUSE_WHY="the stored pass could not be given to this run"
  rm -rf "$EV/tamper" "$EV/reuse.json" "$EV/summary.json"
  return 1
}
reuse_give() {
  mkdir -p "$EV/tamper" || return 1
  jq --arg p "$PLAN_SHA" '.findings | .plan_sha256 = $p' "$TMP/pass.json" > "$EV/tamper/findings.json" || return 1
  jq --arg run "$INIT_RUN" --arg ev "$EV" --arg p "$PLAN_SHA" --argjson dur "$(( $(date +%s) - START ))" '
    .run_id as $from | .summary
    | .run_id = $run | .evidence_dir = $ev | .plan_sha256 = $p | .duration_seconds = $dur | .baseline.recorded = false
    | . + {reused_from: $from}' "$TMP/pass.json" > "$TMP/summary.json" || return 1
  _rg_s="$(arb_sha256 < "$TMP/summary.json")" && _rg_t="$(arb_sha256 < "$EV/tamper/findings.json")" || return 1
  jq --arg run "$INIT_RUN" --arg s "$_rg_s" --arg t "$_rg_t" '
    {version: 1, head_sha: .match.head, run_id: $run, source_run_id: .run_id, generation, key,
     summary_sha256: $s, findings_sha256: $t}' "$TMP/pass.json" > "$EV/reuse.json" || return 1
  if [ -d "$TMP/logs.kept" ] && [ "$(jq -r .run_id "$TMP/pass.json")" = "$INIT_RUN" ]; then
    rmdir "$EV/logs" && mv "$TMP/logs.kept" "$EV/logs" || return 1
  fi
  arb_put "$TMP/summary.json" "$EV/summary.json"
}

# reuse_publish: stores this run's own completed pass for other runs, unless
# the commit was revoked since this run began (REUSE_GEN is no longer the
# current token). Returns 1 when it is not stored; the pass itself stands.
reuse_publish() {
  _rp="$TR/reuse/$H/$REUSE_KEY.json"
  _rp_d="$(bl_digest "$BLV" "$TMP/race.dirs")" || return 1
  jq -n --slurpfile M "$TMP/match.json" --slurpfile S "$TMP/summary.json" --slurpfile F "$EV/tamper/findings.json" \
    --rawfile dirs "$TMP/race.dirs" --arg d "$_rp_d" --arg key "$REUSE_KEY" --arg g "$REUSE_GEN" --arg run "$INIT_RUN" \
    --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '
    {version: 1, key: $key, generation: $g, run_id: $run, recorded_at: $at, match: $M[0],
     baseline: {race_dirs: ($dirs | split("\n") | map(select(. != ""))), digest: $d},
     summary: $S[0], findings: $F[0]}' > "$TMP/pass.body" &&
    _rp_d="$(pass_digest "$TMP/pass.body")" && jq --arg d "$_rp_d" '.digest = $d' "$TMP/pass.body" > "$TMP/pass.new" || return 1
  arb_reuse_lock "$H" || return 1
  _rp_rc=1
  # Under the lock no one else is storing: a staged file here is a dead one.
  rm -f "$TR/reuse/$H"/.put.* 2>/dev/null || true
  if [ "$(arb_reuse_generation "$H")" = "$REUSE_GEN" ] && arb_put "$TMP/pass.new" "$_rp"; then _rp_rc=0; fi
  arb_reuse_unlock
  return "$_rp_rc"
}

# bl_shape <file>: one JSON value, a version 1 baseline of B with results of
# the form write_baseline and the race gate record. bl_valid <file>: and
# recorded on BASELINE_OS.
bl_shape() {
  jq -se --arg b "$B" '
    def results: type == "object" and all(.[]; . == "pass" or . == "fail" or . == "skip");
    def tests: type == "object" and all(.[]; results);
    length == 1 and (.[0] | type == "object" and .version == 1 and .sha == $b and (.packages | results) and (.tests | tests)
      and ((has("race") | not) or (.race | type == "object" and (.packages | results) and (.tests | tests)
           and (.covered | type == "array" and all(.[]; type == "string")))))' "$1" >/dev/null 2>&1
}
bl_valid() { bl_shape "$1" && [ "$(jq -r .os "$1")" = "$BASELINE_OS" ]; }

REUSE=false; REUSE_WHY=""
if [ -z "$ONLY" ] && [ "$RUNNER_KIND" = container ]; then
  if [ -z "$PIN" ]; then REUSE_WHY="no private copy of the tools"
  elif [ "$PLAN_OK" != true ]; then REUSE_WHY="no approved plan"
  elif ! reuse_match; then REUSE_WHY="the tools, image or plan cannot be pinned"
  elif ! arb_reuse_begin "$H"; then REUSE_WHY="$ARB_ERR"
  elif reuse_hit; then cat "$EV/summary.json"; exit 0
  else arb_reuse_unlock; REUSE=true; fi
  echo "gates: no reuse: $REUSE_WHY" >&2
fi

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
if selected race && [ "$TIER" != R1 ] && { [ -s "$TMP/race.dirs" ] || [ "$RACE_ALL" = true ]; }; then NEED_BASE=true; fi

BL_PATH="$BL_DIR/$B.json"; BL_RECORDED=false; BL_ERR=""
# BLV: this run's own copy of the validated baseline. Every comparison and
# exemption reads it, never the shared file again, which another run may
# replace or extend at any time; without it nothing is excused.
BLV="$TMP/baseline.view"
if [ "$NEED_BASE" = true ]; then
  mkdir -p "$BL_DIR"
  if [ ! -f "$BL_PATH" ] && ! rec_lock "$BL_PATH"; then
    BL_ERR="$BL_LOCK_ERR"
  elif [ ! -f "$BL_PATH" ]; then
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
  # Captured before the recording lock goes: what was just recorded.
  if [ -z "$BL_ERR" ]; then
    if ! cp "$BL_PATH" "$BLV" 2>/dev/null || ! bl_shape "$BLV"; then
      BL_ERR="the trusted baseline is not a version 1 baseline of $B"
    else
      bos="$(jq -r '.os // ""' "$BLV")"
      [ "$bos" = "$BASELINE_OS" ] || BL_ERR="baseline recorded on '$bos'; only $BASELINE_OS baselines are accepted"
    fi
  fi
  rec_unlock
elif [ -f "$BL_PATH" ]; then
  # A part run that needs none may still excuse its logs' test names by one.
  cp "$BL_PATH" "$BLV" 2>/dev/null && bl_valid "$BLV" || rm -f "$BLV"
fi
[ -z "$BL_ERR" ] || rm -f "$BLV"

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


# isolate <new> <results> <baseline> <expected> <label> <flaky-suffix>
# [go test args]: decision 0063. A new test failure whose exact name PASSED
# in <baseline> is re-run alone, up to RERUNS times: one go test -count=1
# -run '^(Top)$' <package> per top-level test, each on a fresh snapshot of
# HEAD, through the runner and under the semaphore. A run is evidence only
# when rerun_evidence finds it a complete, consistent run of that test alone.
# A test with a pass by its exact name in such a run is flaky, not new. A
# package's own failure clears only when it passed in the baseline, every
# failing test of it in <results> is flaky, and the package passed in a
# re-run of each failing top-level test; a
# package failing with no failing test is never re-run. Re-run only: module
# packages from <expected> that are literal import paths (no go package
# pattern), Go identifiers as top-level names, at most RERUN_MAX tests. All
# else stays new, as does everything when the semaphore cannot be had.
# Rewrites <new>; adds "<pkg> <Test><flaky-suffix>" to $TMP/flaky.json; adds
# the semaphore wait to ISO_WAIT. Variables are _iso_*: sh has no locals, and
# sem_acquire uses _i and _t0.
RERUNS=3; RERUN_MAX=10
isolate() {
  _iso_new="$1"; _iso_res="$2"; _iso_bl="$3"; _iso_exp="$4"; _iso_lab="$5"; _iso_suf="$6"; shift 6
  ISO_WAIT=0
  jq -c --slurpfile b "$_iso_bl" --rawfile e "$_iso_exp" --arg m "$MOD" '
    ($e | split("\n") | map(select(. != "") | {key: ., value: true}) | from_entries) as $E
    | [.[] | select(endswith(" (package)") | not) | capture("^(?<p>[^ ]+) (?<n>.+)$")
       | select($E[.p] == true)
       | select(.p | test("^[A-Za-z0-9._~/-]+$") and (contains("...") | not))
       | select(.p == $m or (.p | startswith($m + "/")))
       | select(((($b[0].tests[.p] // {})[.n]) // "") == "pass")
       | {p, t: (.n | split("/")[0])}
       | select(.t | test("^[A-Za-z_][A-Za-z0-9_]*$"))]
    | unique | .[0:'"$RERUN_MAX"'] | .[]' "$_iso_new" > "$TMP/$_iso_lab.iso"
  echo '{"tests":{},"packages":{},"ptop":{}}' > "$TMP/$_iso_lab.ok"
  _iso_k=0
  while IFS= read -r _iso_g; do
    _iso_k=$((_iso_k + 1))
    _iso_pkg="$(printf '%s' "$_iso_g" | jq -r .p)"
    _iso_top="$(printf '%s' "$_iso_g" | jq -r .t)"
    _iso_try=1
    while [ "$_iso_try" -le "$RERUNS" ]; do
      _iso_log="$LOGS/$_iso_lab.rerun.$_iso_k.$_iso_try"
      fresh "$H" "$SNAP"
      if sem_acquire; then :; else ISO_WAIT=$((ISO_WAIT + SEM_WAIT)); return 0; fi
      ISO_WAIT=$((ISO_WAIT + SEM_WAIT))
      _iso_rc=0
      go_test "$SNAP" "$SNAP" -count=1 "$@" -run "^($_iso_top)\$" "$_iso_pkg" \
        > "$_iso_log.json" 2> "$_iso_log.stderr" || _iso_rc=$?
      sem_release
      rerun_evidence "$_iso_log.json" "$_iso_pkg" "$_iso_top" "$_iso_rc" > "$TMP/$_iso_lab.rr" || echo null > "$TMP/$_iso_lab.rr"
      jq --slurpfile r "$TMP/$_iso_lab.rr" --arg p "$_iso_pkg" --arg t "$_iso_top" '
        $r[0] as $R
        | if $R == null then . else
            .tests[$p] = ((.tests[$p] // {}) + $R.tests)
            | (if $R.pkg == "pass" then .packages[$p] = true | .ptop["\($p) \($t)"] = true else . end)
          end' "$TMP/$_iso_lab.ok" > "$TMP/$_iso_lab.ok2" && mv "$TMP/$_iso_lab.ok2" "$TMP/$_iso_lab.ok"
      # Stop once every new failure under this test, and its package, passed.
      if jq -e --slurpfile n "$_iso_new" --arg p "$_iso_pkg" --arg t "$_iso_top" '
           . as $ok
           | ($ok.ptop["\($p) \($t)"] == true)
             and all($n[0][] | select(startswith($p + " ") and (endswith(" (package)") | not))
                     | ltrimstr($p + " ") | select(. == $t or startswith($t + "/"));
                     ($ok.tests[$p] // {})[.] == true)' "$TMP/$_iso_lab.ok" >/dev/null; then break; fi
      _iso_try=$((_iso_try + 1))
    done
  done < "$TMP/$_iso_lab.iso"
  jq -n --slurpfile n "$_iso_new" --slurpfile ok "$TMP/$_iso_lab.ok" --slurpfile b "$_iso_bl" \
     --slurpfile r "$_iso_res" --arg suf "$_iso_suf" '
    $ok[0] as $OK | $b[0] as $B | $r[0] as $R
    | [$n[0][] | select(endswith(" (package)") | not) | capture("^(?<p>[^ ]+) (?<n>.+)$")
       | select(((($B.tests[.p] // {})[.n]) // "") == "pass" and (($OK.tests[.p] // {})[.n]) == true)] as $fl
    | ($fl | map({key: "\(.p) \(.n)", value: true}) | from_entries) as $FL
    | [$n[0][] | select(endswith(" (package)") | not) | select($FL[.] != true)] as $left
    | { new: ($left + [$n[0][] | select(endswith(" (package)")) | rtrimstr(" (package)") as $p
                        | select(
                            ((($B.packages[$p] // "") == "pass") and ($OK.packages[$p] == true)
                             and all(($R.tests[$p] // {}) | to_entries[] | select(.value == "fail"); $FL["\($p) \(.key)"] == true)
                             and all(($R.tests[$p] // {}) | to_entries[] | select(.value == "fail") | .key | split("/")[0];
                                     $OK.ptop["\($p) \(.)"] == true))
                            | not)
                        | "\($p) (package)"]),
        flaky: ($fl | map("\(.p) \(.n)" + $suf)) }' > "$TMP/$_iso_lab.iso.out"
  jq '.new' "$TMP/$_iso_lab.iso.out" > "$_iso_new"
  jq -s '.[0] + .[1].flaky | unique' "$TMP/flaky.json" "$TMP/$_iso_lab.iso.out" > "$TMP/flaky2.json" && mv "$TMP/flaky2.json" "$TMP/flaky.json"
}

# flaky_note <suffix>: "; N flaky (failed, then passed alone): ..." or "".
flaky_note() {
  jq -r --arg s "$1" '[.[] | select(if $s == "" then (endswith(" (race)") | not) else endswith($s) end)]
    | if length == 0 then "" else "; \(length) flaky (failed, then passed alone): \(.[0:10] | join("; "))" end' "$TMP/flaky.json"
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
    # Every count is checked: a jq that fails is never a zero.
    n=""; nb=""
    if new_failures "$BLV" "$TMP/go-test.res" > "$TMP/new.json" && n="$(jlen "$TMP/new.json")"; then
      if [ "$n" -gt 0 ]; then
        isolate "$TMP/new.json" "$TMP/go-test.res" "$BLV" "$TMP/head.pkgs" go-test ""
        WAIT_GO=$((WAIT_GO + ISO_WAIT))
        n="$(jlen "$TMP/new.json")" || n=""
      fi
    else
      n=""
    fi
    if not_passing "$TMP/go-test.res" "$TMP/named" > "$TMP/named.bad"; then nb="$(jlen "$TMP/named.bad")" || nb=""; fi
    if [ -z "$n" ] || [ -z "$nb" ]; then
      set_gate go-tests fail "cannot read the go test failures"
    elif [ "$n" -gt 0 ]; then
      set_gate go-tests fail "$n new failure(s) vs the baseline of $B: $(jq -r '.[0:10] | join("; ")' "$TMP/new.json")$(flaky_note "")"
    elif [ "$nb" -gt 0 ]; then
      set_gate go-tests fail "named test(s) did not pass: $(jq -r 'join(", ")' "$TMP/named.bad")$(flaky_note "")"
    else
      set_gate go-tests pass "no new failures vs the trusted baseline of $B; $(jq -r '[.tests[][]] | length' "$TMP/go-test.res") test results$(flaky_note "")"
    fi
  fi
fi

# race_missing: $TMP/race.missing, the race directories ($TMP/race.dirs)
# the base's race baseline does not cover yet, in $TMP/race.src: one capture
# of the baseline, checked. race_view uses that same capture, so the coverage
# found here is the coverage judged by. Returns 1 when it cannot be read.
race_missing() {
  cp "$BL_PATH" "$TMP/race.src" && bl_valid "$TMP/race.src" || return 1
  jq -r '(.race.covered // [])[]' "$TMP/race.src" > "$TMP/race.covered.raw" || return 1
  sort -u "$TMP/race.covered.raw" > "$TMP/race.covered" || return 1
  comm -23 "$TMP/race.dirs" "$TMP/race.covered" > "$TMP/race.missing"
}

# race_view: the captured race section: $TMP/race.bl, and into BLV.
race_view() {
  jq '.race // {covered: [], packages: {}, tests: {}}' "$TMP/race.src" > "$TMP/race.bl" &&
    jq --slurpfile r "$TMP/race.bl" '.race = $r[0]' "$BLV" > "$BLV.new" && mv -f "$BLV.new" "$BLV"
}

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
    # Record the race baseline for packages it does not cover yet, under the
    # base's recording lock, taken only when something is missing (a gate
    # the baseline already covers never waits on a recording): a gate that
    # waited on it looks again, and records only what is still missing.
    RACE_LOCKED=false
    if [ -z "$RACE_ERR" ] && ! race_missing; then RACE_ERR="cannot read the race baseline's coverage"; fi
    if [ -z "$RACE_ERR" ] && [ -s "$TMP/race.missing" ]; then
      if ! rec_lock "$BL_PATH"; then RACE_ERR="$BL_LOCK_ERR"
      else
        RACE_LOCKED=true
        race_missing || RACE_ERR="cannot read the race baseline's coverage"
      fi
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
        race_suite "$B" "$TMP/snap-base" race-base "$TMP/race-base.exp" "$TMP/race.atbase"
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
              | .tests = (.tests * $r[0].tests))' "$BL_PATH" > "$TMP/race.merged" &&
            arb_put "$TMP/race.merged" "$BL_PATH" || RACE_ERR="cannot update the race baseline"
          bl_unlock
          # The view must hold what was just recorded.
          if [ -z "$RACE_ERR" ] && { ! race_missing || [ -s "$TMP/race.missing" ]; }; then
            RACE_ERR="the race baseline lost its new coverage"
          fi
        else
          RACE_ERR="$BL_LOCK_ERR"
        fi
      fi
    fi
    [ "$RACE_LOCKED" != true ] || rec_unlock
    if [ -z "$RACE_ERR" ] && ! race_view; then
      RACE_ERR="cannot read the race baseline"
    fi
    if [ -n "$RACE_ERR" ]; then
      set_gate race fail "$RACE_ERR"
    else
      fresh "$H" "$SNAP"
      pkg_paths "$TMP/race.dirs" > "$TMP/race.exp"
      set +e
      race_suite "$H" "$SNAP" race "$TMP/race.exp" "$TMP/race.dirs"
      rc=$?
      set -e
      WAIT_RACE="$SUITE_WAIT"
      n=""
      if [ "$rc" -eq 0 ] && new_failures "$TMP/race.bl" "$TMP/race.res" > "$TMP/race.new" && n="$(jlen "$TMP/race.new")" &&
         [ "$n" -gt 0 ]; then
        # Only packages go list names at HEAD; none when it cannot list them.
        if head_pkgs; then grep -Fxf "$TMP/head.pkgs" "$TMP/race.exp" > "$TMP/race.iso.exp" || true
        else : > "$TMP/race.iso.exp"; fi
        isolate "$TMP/race.new" "$TMP/race.res" "$TMP/race.bl" "$TMP/race.iso.exp" race " (race)" -race
        WAIT_RACE=$((WAIT_RACE + ISO_WAIT))
        n="$(jlen "$TMP/race.new")" || n=""
      fi
      if [ "$rc" -ne 0 ]; then
        set_gate race fail "$SUITE_ERR"
      elif [ -z "$n" ]; then
        # Every count is checked: a jq that fails is never a zero.
        set_gate race fail "cannot read the race failures"
      else
        if [ "$n" -gt 0 ]; then set_gate race fail "$n new failure(s) under -race vs the race baseline: $(jq -r '.[0:10] | join("; ")' "$TMP/race.new")$(flaky_note " (race)")"
        else set_gate race pass "go test -race on $(wc -l < "$TMP/race.dirs" | tr -d ' ') package(s)$RACE_SHARDED$(flaky_note " (race)")"; fi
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
          case "$chk" in
            tsc) run_in "$SNAP" "$D" npx tsc --noEmit > "$LOGS/tsc.log" 2>&1 ;;
            vitest) run_in "$SNAP" "$D" npx vitest run > "$LOGS/vitest.log" 2>&1 ;;
          esac
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then
            case "$chk" in
              tsc) derr="npx tsc --noEmit: $(why "$rc" "$LOGS/tsc.log")" ;;
              vitest) derr="npx vitest run: $(why "$rc" "$LOGS/vitest.log")" ;;
            esac
            break
          fi
        done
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
        set +e
        run_files "$TMP/one" bats >> "$LOGS/bats.log" 2>&1
        rc=$?
        set -e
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

# bats_names_path <body file> <path>: a line of the body, without comments
# (a "#" at the start of a word: after the line start, a blank or one of
# ; & | ( ) ), names <path> as a whole word. One forward scan per line
# tracks quoting roughly (no escapes or nesting). Unquoted, the path must
# follow the line start, a blank, a shell metacharacter or a "/", and be
# followed by the line end, a blank or a metacharacter. Inside a quote, it
# must follow that opening quote or a "/", and be followed by the closing
# quote and then a word end.
bats_names_path() {
  ARB_P="$2" awk '
    function wend(c) { return c == "" || c ~ /[ \t;&|()<>]/ }
    function hit(t,   p, L, P, k, c, q, qb, b, a, a2) {
      p = ENVIRON["ARB_P"]; L = length(t); P = length(p); q = ""
      for (k = 1; k <= L; k++) {
        if (substr(t, k, P) == p) {
          b = (k == 1) ? "" : substr(t, k - 1, 1); a = substr(t, k + P, 1); a2 = substr(t, k + P + 1, 1)
          if (q == "" && (b == "" || b == "/" || b ~ /[ \t;&|()<>]/) && wend(a)) return 1
          if (q != "" && (b == "/" || (b == q && (qb == "" || qb ~ /[ \t;&|()<>]/))) && a == q && wend(a2)) return 1
        }
        c = substr(t, k, 1)
        if (q == "" && (c == "\"" || c == "\047")) { q = c; qb = (k == 1) ? "" : substr(t, k - 1, 1) }
        else if (q != "" && c == q) q = ""
      }
      return 0
    }
    {
      t = $0
      if (match(t, /(^|[ \t;&|()])#/)) t = substr(t, 1, RSTART)
      if (hit(t)) ok = 1
    }
    END { exit ok ? 0 : 1 }' "$1"
}

if want wiring; then
  if [ -z "$SLICE_KEY" ]; then
    skip_gate wiring not_a_slice "no --slice-key (not a slice run)"
  elif [ "$PLAN_OK" != true ]; then
    set_gate wiring fail "no approved plan: $PLAN_ERR"
  else
    jq -r '.root_tests // [] | .[]
      | if type == "object" then "\(.dir // "")\t\(.kind // "go")\t\(.name // "")"
        elif type == "string" and test(":") then (split(":") | "\(.[0])\tgo\t\(.[1:] | join(":"))")
        else "\tgo\t\(.)" end' "$TMP/plan.json" > "$TMP/roots"
    ENTRY="$(jq -r '.entry_point // "" | tostring' "$TMP/plan.json")"
    # A path entry point (decisions 0116, 0120) names a repository file the
    # root test runs or reads; any other is Name or pkg.Name.
    EKIND=name; EQ=""; EP="$ENTRY"
    case "$ENTRY" in
      */*) EKIND=path ;;
      *.*) EQ="${ENTRY%.*}"; EP="${ENTRY##*.}" ;;
    esac
    werr=""
    if [ ! -s "$TMP/roots" ]; then
      werr="the approved plan names no root test"
    elif [ -z "$EP" ]; then
      werr="the approved plan names no entry_point"
    elif [ "$EKIND" = path ] && { ! printf '%s\n' "$ENTRY" | grep -qE '^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$' ||
         printf '%s\n' "$ENTRY" | grep -qE '(^|/)\.{1,2}(/|$)'; }; then
      werr="the entry_point is not a clean relative path: $ENTRY"
    elif [ "$EKIND" = path ] && ! tg ls-tree "$H" -- "$ENTRY" 2>/dev/null |
         ARB_EP="$ENTRY" awk -F '\t' '$1 ~ /^100(644|755) blob / && $2 == ENVIRON["ARB_EP"] { ok = 1 } END { exit ok ? 0 : 1 }'; then
      werr="the entry path $ENTRY is not a regular file in the commit $H"
    elif [ "$EKIND" = name ] && { ! printf '%s\n' "$EP" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$' ||
         { [ -n "$EQ" ] && ! printf '%s\n' "$EQ" | grep -qE '^[A-Za-z_][A-Za-z0-9_]*$'; }; }; then
      werr="the entry_point is not Name or pkg.Name: $ENTRY"
    else
      while IFS="$(printf '\t')" read -r d k n; do
        d="${d#./}"; d="${d%/}"
        if [ -z "$d" ] || [ -z "$n" ]; then werr="$werr root test without its package: $n;"; continue; fi
        if [ "$k" = bats ]; then
          if [ "$EKIND" != path ]; then werr="$werr $d:$n: a bats root test needs a path entry point, not $ENTRY;"; continue; fi
          if ! bats_root_block "$H" "$d" "$n" > "$TMP/root.body"; then
            werr="$werr $d:$n is not one plain @test block in $d (defined once, at the start of a line, closed by a } at the start of a line);"; continue
          fi
          if ! bats_names_path "$TMP/root.body" "$ENTRY"; then
            werr="$werr $d:$n does not name the entry path $ENTRY in its body (outside comments);"; continue
          fi
          # The root runs alone, on a fresh snapshot of the head, whatever
          # else changed: its TAP must be exactly "1..1" and "ok 1 <name>".
          re="$(bats_filter "$n")"
          fresh "$H" "$SNAP"
          set +e
          run_in "$SNAP" "$SNAP" bats --tap --filter "$re" "$d" > "$TMP/root.tap" 2>> "$LOGS/wiring-bats.log"
          rc=$?
          set -e
          cat "$TMP/root.tap" >> "$LOGS/wiring-bats.log"
          if ! ARB_N="$n" awk 'NR == 1 { ok = ($0 == "1..1"); next } NR == 2 { ok = ok && ($0 == "ok 1 " ENVIRON["ARB_N"]); next } { ok = 0 }
                END { exit (ok && NR == 2) ? 0 : 1 }' "$TMP/root.tap"; then
            werr="$werr $d:$n did not run alone and pass (exit $rc; its TAP must be exactly 1..1 and ok 1 <name>; see logs/wiring-bats.log);"
          elif [ "$rc" -ne 0 ]; then
            werr="$werr $d:$n: bats exited $rc;"
          fi
          continue
        fi
        if [ "$EKIND" = path ]; then werr="$werr $d:$n: a path entry point needs a bats root test (decision 0120);"; continue; fi
        if [ "$HEAD_OK" != true ]; then werr="$werr $d:$n: no Go test results: $HEAD_ERR;"; continue; fi
        if [ -z "$MOD" ]; then werr="$werr no module path in go.mod;"; continue; fi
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
# SECRETS_PL: the one detector. Input lines are records (kind<TAB>where<TAB>
# line<TAB>text), or with the argument "plain" bare text. For each credential-
# shaped value it prints rec<TAB>kind<TAB>exempt<TAB>value<TAB>ctx<TAB>package
# <TAB>name (plain: exempt<TAB>value), rec being the input line number, ctx
# "name" when the value is inside go test name <name> of <package> (else
# "-", "-", "-"). Boundaries are
# lookarounds, so one match never consumes the next one's delimiter. exempt is
# 1 only when the value is provably whole (a quoted value, its quote escaped
# or not, followed by its own closing quote and then, in a record, the end of
# the line (in free text a quote, a space, or more of a shell word may be part
# of the value), or, in the target tree, the end, whitespace or , ; ) ] }; an unquoted one in a record only
# by the end of its line, since a space or a quote may be part of it; in the
# target tree (plain), where it is a source literal, by the end, a space or a
# quote) and it is not a private key marker (a format, not a key).
# shellcheck disable=SC2016 # Perl source: nothing in it is the shell's.
SECRETS_PL='
use JSON::PP;
my $plain = (@ARGV && $ARGV[0] eq "plain");
my @P = (
  [qr/(-----BEGIN [A-Z ]*PRIVATE KEY-----)/, 0],
  [qr/(?<![A-Za-z0-9])((?:AKIA|ASIA)[0-9A-Z]{16})(?![A-Za-z0-9])/, 1],
  [qr/(?<![A-Za-z0-9_])(gh[pousr]_[A-Za-z0-9]{30,})/, 1],
  [qr/(github_pat_[A-Za-z0-9_]{30,})/, 1],
  [qr/(?<![A-Za-z0-9_])(sk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,})/, 1],
  [qr/(?<![A-Za-z0-9_])(xox[abposr]-[A-Za-z0-9-]{10,})/, 1],
  [qr/(?<![A-Za-z0-9_])(lr_[A-Za-z0-9]{16,})/, 1],
  [qr/(AIza[0-9A-Za-z_-]{35})/, 1],
  [qr/(eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})/, 1],
  [qr/(?i)authorization:\s*bearer\s+([A-Za-z0-9._-]{16,})/, 1],
  [qr/(?i)(?<![A-Za-z0-9_])(?:api[_-]?key|apikey|secret|token|password|passwd|master[_-]?key|client[_-]?secret|access[_-]?key)["\x27]?\s*[:=]\s*((?:\\?["\x27])?)([A-Za-z0-9+\/_.-]{16,})(\()?/, 2],
);
# scan <text> <kind> [<package> <name> <from> <to>]: a match lying wholly in
# <text>[from, to), the span of go test name <name> of <package>, is in that
# name (a name with a control character never is).
# $frag: the text is a go test Output fragment without its newline: its end
# is not the end of a line or a word, so nothing in it is excused.
our $frag;
sub scan {
  my ($text, $kind, $pkg, $name, $from, $to) = @_;
  $name = undef if defined $name && ($name =~ /[\x00-\x1f\x7f]/ || $pkg =~ /[\x00-\x1f\x7f]/);
  for my $p (@P) {
    my ($re, $how) = @$p;
    while ($text =~ /$re/g) {
      my $ctx = (!$frag && defined $name && $-[0] >= $from && $+[0] <= $to) ? "name\t$pkg\t$name" : "-\t-\t-";
      my ($q, $v, $call, $end) = ("", $1, undef, $+[1]);
      if ($how == 2) {
        ($q, $v, $call, $end) = ($1, $2, $3, $+[2]);
        next if defined $call && $q eq "";                    # a call: key = f(...)
        next if $v =~ /^[A-Z][A-Z0-9_]*$/ && $v =~ /_/;       # an env var NAME
      }
      my $after = substr($text, $end);
      my $ex = (!$how || $frag) ? 0
             : $q ne "" ? ((substr($after, 0, length $q) eq $q && substr($after, length $q) =~ ($plain ? qr/^(?:$|[\s,;)\]}])/ : qr/^\r?\n?$/)) ? 1 : 0)
             : $plain ? ($after =~ /^(?:$|[\s"\x27])/ ? 1 : 0)
             : ($after =~ /^\r?\n?$/ ? 1 : 0);
      print $plain ? "$ex\t$v\n" : "$.\t$kind\t$ex\t$v\t$ctx\n";
    }
  }
}
# walk <decoded JSON> <kind>: each key and string value as text, and each
# key with its string value as "key=value", which ends where the value ends:
# the parser, not the punctuation around it, says where a JSON value ends.
sub walk {
  my ($d, $kind) = @_;
  if (ref $d eq "HASH") {
    for my $k (sort keys %$d) {
      my $v = $d->{$k};
      scan($k, $kind);
      if (!ref $v) { next if !defined $v; scan($v, $kind); scan("$k=$v", $kind); }
      else { walk($v, $kind); }
    }
  } elsif (ref $d eq "ARRAY") {
    for my $v (@$d) { if (ref $v) { walk($v, $kind) } elsif (defined $v) { scan($v, $kind) } }
  }
}
# scan_text <text> <kind>: a log text is scanned as printed, and one that is
# a JSON object or array is also walked (its decoded strings may hold what the
# printed escapes hide). Every hit counts on its own: a value hidden under a
# repeated key, or by an escaped quote, is met as printed.
sub scan_text {
  my ($text, $kind) = @_;
  scan($text, $kind);
  my $d = ($kind eq "log" && $text =~ /^\s*[\{\[]/) ? eval { JSON::PP->new->decode($text) } : undef;
  walk($d, $kind) if ref $d;
}
while (my $l = <STDIN>) {
  chomp $l;
  if ($plain) { scan($l, ""); next; }
  my @f = split /\t/, $l, 4;
  my ($kind, $text) = ($f[0], defined $f[3] ? $f[3] : "");
  # Only the go test -json output of go_suite holds go test events.
  my $go = ($kind eq "log" && $f[1] =~ /^log:(?:baseline|go-test|race-base|race)(?:\.rerun\.[0-9]+\.[0-9]+)?\.json$/);
  my $d = ($go && $text =~ /^\s*\{/) ? eval { JSON::PP->new->decode($text) } : undef;
  if (ref $d eq "HASH" && defined $d->{Action} && !ref $d->{Action}) {
    # A go test -json event: each string field as the test printed it. A
    # test name (the Test field, or the name in an "=== RUN" or "--- PASS:"
    # Output header) is a name of its package; the rest is text.
    my $pkg = defined $d->{Package} && !ref $d->{Package} ? $d->{Package} : "-";
    for my $k (sort keys %$d) {
      my $v = $d->{$k};
      next if !defined $v || ref $v;
      local $frag = ($k eq "Output" && $v !~ /\n\z/) ? 1 : 0;
      if ($k eq "Test") { scan($v, $kind, $pkg, $v, 0, length $v); next; }
      # A header names a test only when it names the test of the event and the
      # line ends with the name (a result header may add its duration).
      my $t = defined $d->{Test} && !ref $d->{Test} ? $d->{Test} : undef;
      if ($k eq "Output" && defined $t
          && ($v =~ /^(\s*=== (?:RUN|PAUSE|CONT|NAME)\s+)(\S+)\r?\n?\z/ || $v =~ /^(\s*--- (?:PASS|FAIL|SKIP): )(\S+)(?: \(\d+(?:\.\d+)?s\))?\r?\n?\z/)
          && $2 eq $t) {
        my ($pre, $n) = ($1, $2);
        scan($v, $kind, $pkg, $n, length $pre, length($pre) + length $n);
        next;
      }
      scan_text($v, $kind);
    }
  } else {
    scan_text($text, $kind);
  }
}
close STDOUT or exit 3;
'
# Lines of the target tree worth running SECRETS_PL over (a superset of what
# it matches, case-insensitive).
SECRETS_PREFILTER='private key|akia|asia|gh[pousr]_|github_pat_|sk-|xox|lr_|aiza|eyj|bearer|key|secret|token|passw'

# secrets_added <from> <commit> <short> <kind>: a record for each line
# <commit> adds against <from>, binary blobs read as text (a binary blob
# replaced by text still shows its lines). Header lines come only before a
# file's first hunk: an added line that reads "++ x" shows as "+++ x" and
# stays a line.
secrets_added() {
  tg diff --text --no-ext-diff --no-textconv --no-color --no-renames -U0 --diff-filter=d "$1" "$2" -- > "$TMP/c.diff" 2>/dev/null || return 1
  awk -v c="$3" -v k="$4" '/^diff --git / { hdr = 1; next }
       hdr && /^\+\+\+ / { f = substr($0, 5); sub(/\t$/, "", f); sub(/^b\//, "", f); next }
       /^@@ / { hdr = 0; split($3, a, ","); n = substr(a[1], 2) + 0; next }
       hdr { next }
       /^\+/ { printf "%s\t%s@%s\t%d\t%s\n", k, f, c, n, substr($0, 2); n++ }' "$TMP/c.diff"
}

if want secrets; then
  # Records: kind<TAB>where<TAB>line<TAB>text. kind is src (a line an outgoing
  # commit adds against its first parent), merge (the same, for a merge
  # commit), msg (a commit message line) or log (a line of this run's logs).
  : > "$TMP/rec.tsv"; : > "$TMP/merge.base"
  SECRETS_ERR=""
  tg rev-list --reverse "$B..$H" > "$TMP/commits" 2>/dev/null || SECRETS_ERR="cannot list the commits $B..$H"
  EMPTY_TREE="$(tg hash-object -t tree /dev/null)"
  while [ -z "$SECRETS_ERR" ] && IFS= read -r c; do
    sc="$(printf '%s' "$c" | cut -c1-12)"
    p="$(tg rev-parse --verify -q "$c^1" 2>/dev/null || printf '%s' "$EMPTY_TREE")"
    if tg rev-parse --verify -q "$c^2" > /dev/null 2>&1; then
      # A merge: its lines against its first parent, and against the target
      # history it incorporates (merge-base with B; a merge keeping a line the
      # target deleted adds nothing against its first parent, but does
      # against that). Its hits are excused only against that same tree.
      mb="$(tg merge-base "$c" "$B" 2>/dev/null || printf '%s' "$EMPTY_TREE")"
      printf '%s\t%s\n' "$sc" "$mb" >> "$TMP/merge.base"
      { secrets_added "$p" "$c" "$sc" merge && secrets_added "$mb" "$c" "$sc" merge; } > "$TMP/c.recs" ||
        { SECRETS_ERR="cannot diff $sc"; break; }
      LC_ALL=C sort -u "$TMP/c.recs" >> "$TMP/rec.tsv" || { SECRETS_ERR="cannot diff $sc"; break; }
    else
      secrets_added "$p" "$c" "$sc" src >> "$TMP/rec.tsv" || { SECRETS_ERR="cannot diff $sc"; break; }
    fi
    # A key body can change under an unchanged header: every private key
    # marker in a file this commit changes is a hit of that commit.
    if [ -z "$SECRETS_ERR" ]; then
      rc=0; tg grep -n -z -E -e '-----BEGIN [A-Z ]*PRIVATE KEY-----' "$c" -- > "$TMP/c.pem" 2>/dev/null || rc=$?
      if [ "$rc" -gt 1 ]; then SECRETS_ERR="cannot read the tree of $sc"; break; fi
      kind=src; tg rev-parse --verify -q "$c^2" > /dev/null 2>&1 && kind=merge
      tg diff --name-only --no-renames --diff-filter=d -z "$p" "$c" -- > "$TMP/c.names" 2>/dev/null ||
        { SECRETS_ERR="cannot diff $sc"; break; }
      if [ "$kind" = merge ]; then
        tg diff --name-only --no-renames --diff-filter=d -z "$mb" "$c" -- >> "$TMP/c.names" 2>/dev/null ||
          { SECRETS_ERR="cannot diff $sc"; break; }
      fi
      perl -0 -e 'my ($c, $k, $names) = @ARGV; open my $n, "<", $names or exit 3; my %ch; while (my $x = <$n>) { chomp $x; $ch{$x} = 1 }
        $/ = "\n"; while (my $l = <STDIN>) { chomp $l; my ($path, $ln, $t) = split /\0/, $l, 3; next unless defined $t;
          $path =~ s/^[^:]*://; print "$k\t$path\@$c\t$ln\t$t\n" if $ch{$path} }' "$sc" "$kind" "$TMP/c.names" < "$TMP/c.pem" >> "$TMP/rec.tsv" ||
        { SECRETS_ERR="the private key scan of $sc failed"; break; }
    fi
    { tg log -1 --format=%B "$c" > "$TMP/c.msg" 2>/dev/null &&
      awk -v c="$sc" '{ printf "msg\tmessage@%s\t%d\t%s\n", c, NR, $0 }' "$TMP/c.msg" >> "$TMP/rec.tsv"; } ||
      { SECRETS_ERR="cannot read the message of $sc"; break; }
  done < "$TMP/commits"
  if [ -z "$SECRETS_ERR" ]; then
    { find "$LOGS" -type f > "$TMP/logfiles.raw" && sort "$TMP/logfiles.raw" > "$TMP/logfiles"; } || SECRETS_ERR="cannot list this run's logs"
  fi
  if [ -z "$SECRETS_ERR" ]; then
    while IFS= read -r f; do
      awk -v w="log:${f#"$LOGS"/}" '{ printf "log\t%s\t%d\t%s\n", w, NR, $0 }' "$f" >> "$TMP/rec.tsv" ||
        { SECRETS_ERR="cannot read the log ${f#"$LOGS"/}"; break; }
    done < "$TMP/logfiles"
  fi
  [ -n "$SECRETS_ERR" ] || perl -e "$SECRETS_PL" < "$TMP/rec.tsv" > "$TMP/hits.all" || SECRETS_ERR="the credential scan failed"

  # The target's own content is not the branch's:
  # - a merge line is the branch's unless that exact line is in the target
  #   tree the merge incorporates, at the same path (a merge of the target
  #   brings the target's lines; one restoring a line the target deleted is
  #   still charged); a private key marker only when the merge's whole file
  #   is that tree's file (a header alone vouches for no key);
  # - a log value is the branch's unless it is a whole value (exempt 1) that
  #   the target's tree holds as a whole value too (the target's tests print
  #   the target's fixtures), or one inside a go test name that the target's
  #   own baseline run (ordinary, or -race for a package this change
  #   races) recorded, complete, for that package (a subtest name
  #   built from a fixture). src and msg hits always count; without a
  #   baseline no name is excused.
  : > "$TMP/trusted.vals"
  if [ -z "$SECRETS_ERR" ] && awk -F '\t' '$2 == "log" && $3 == 1 { f = 1 } END { exit !f }' "$TMP/hits.all"; then
    rc=0; tg grep -I -h -i -E -e "$SECRETS_PREFILTER" "$B" -- > "$TMP/tree.cand" 2>/dev/null || rc=$?
    if [ "$rc" -gt 1 ]; then SECRETS_ERR="cannot read the target's tree"
    elif ! perl -e "$SECRETS_PL" plain < "$TMP/tree.cand" > "$TMP/tree.hits"; then SECRETS_ERR="the credential scan of the target's tree failed"
    else awk -F '\t' '$1 == 1 { print $2 }' "$TMP/tree.hits" | LC_ALL=C sort -u > "$TMP/trusted.vals"; fi
  fi
  : > "$TMP/merge.ok"; : > "$TMP/trusted.names"
  TAB="$(printf '\t')"
  if [ -z "$SECRETS_ERR" ] && [ -f "$BLV" ] && awk -F '\t' '$2 == "log" && $5 == "name" { f = 1 } END { exit !f }' "$TMP/hits.all"; then
    # Race names only for the packages this change races: a pass depends on no
    # other part of the race section (bl_digest).
    pkg_paths "$TMP/race.dirs" > "$TMP/race.names.pkgs" &&
      jq -r --rawfile r "$TMP/race.names.pkgs" '($r | split("\n") | map(select(. != "") | {key: ., value: true}) | from_entries) as $R
        | [.tests, ((.race.tests // {}) | with_entries(select($R[.key] == true)))][]
        | to_entries[] | .key as $p | .value | keys[] | "\($p)\t\(.)"' "$BLV" > "$TMP/trusted.names" ||
      SECRETS_ERR="cannot read the baseline's test names"
  fi
  if [ -z "$SECRETS_ERR" ]; then
    awk -F '\t' 'FILENAME == ARGV[1] { if ($2 == "merge") m[$1] = 1; next }
         (FNR in m) { w = $2; sc = w; sub(/@[0-9a-f]+$/, "", w); sub(/^.*@/, "", sc)
                      t = $0; for (i = 1; i <= 3; i++) sub(/^[^\t]*\t/, "", t)
                      printf "%d\t%s\t%s\t%s\n", FNR, sc, w, t }' "$TMP/hits.all" "$TMP/rec.tsv" > "$TMP/merge.hits" ||
      SECRETS_ERR="cannot read the merge findings"
    awk -F '\t' '$2 == "merge" && $4 ~ /^-----BEGIN/ { print $1 }' "$TMP/hits.all" > "$TMP/merge.pem" ||
      SECRETS_ERR="cannot read the merge findings"
    while [ -z "$SECRETS_ERR" ] && IFS= read -r row; do
      n="${row%%"$TAB"*}"; rest="${row#*"$TAB"}"; msc="${rest%%"$TAB"*}"; rest="${rest#*"$TAB"}"
      path="${rest%%"$TAB"*}"; text="${rest#*"$TAB"}"
      mb="$(awk -F '\t' -v s="$msc" '$1 == s { print $2; exit }' "$TMP/merge.base")"
      mc="$(grep -E "^$msc" "$TMP/commits" | head -n 1)"
      [ -n "$mb" ] && [ -n "$mc" ] || continue
      if grep -qx "$n" "$TMP/merge.pem"; then
        a="$(tg rev-parse --verify -q "$mc:$path" 2>/dev/null)" || continue
        [ "$a" = "$(tg rev-parse --verify -q "$mb:$path" 2>/dev/null)" ] && printf '%s\n' "$n" >> "$TMP/merge.ok"
        continue
      fi
      printf '%s\n' "$text" > "$TMP/m.line"
      if tg show "$mb:$path" > "$TMP/m.blob" 2>/dev/null && grep -Fxq -f "$TMP/m.line" "$TMP/m.blob"; then
        printf '%s\n' "$n" >> "$TMP/merge.ok"
      fi
    done < "$TMP/merge.hits"
  fi
  if [ -z "$SECRETS_ERR" ]; then
    awk -F '\t' 'FILENAME == ARGV[1] { tv[$0] = 1; next }
         FILENAME == ARGV[2] { ok[$0] = 1; next }
         FILENAME == ARGV[3] { tn[$1, $2] = 1; next }
         $2 == "log" && $3 == 1 && ($4 in tv) { next }
         $2 == "log" && $5 == "name" && (($6 SUBSEP $7) in tn) { next }
         $2 == "merge" && ($1 in ok) { next }
         { print $1 }' "$TMP/trusted.vals" "$TMP/merge.ok" "$TMP/trusted.names" "$TMP/hits.all" > "$TMP/hits.kept" ||
      SECRETS_ERR="cannot sift the credential findings"
    [ -n "$SECRETS_ERR" ] || sort -un "$TMP/hits.kept" > "$TMP/hits" || SECRETS_ERR="cannot sort the credential findings"
  fi
  if [ -n "$SECRETS_ERR" ]; then
    set_gate secrets fail "$SECRETS_ERR"
  elif [ -s "$TMP/hits" ]; then
    awk -F '\t' 'FILENAME == ARGV[1] { hit[$1] = 1; next } (FNR in hit) { print $2 ":" $3 }' "$TMP/hits" "$TMP/rec.tsv" > "$TMP/hits.where"
    set_gate secrets fail "credential-shaped string at: $(head -n 20 "$TMP/hits.where" | tr '\n' ' ')"
  else
    set_gate secrets pass "no credential-shaped strings in any outgoing commit, its message, or this run's logs"
  fi
fi

# --- summary (the evidence) ----------------------------------------------------
END="$(date +%s)"
jq -n --slurpfile G "$TMP/gates.ndjson" --slurpfile N "$TMP/new.json" --slurpfile F "$TMP/flaky.json" --arg order "$ALL_GATES" \
  --arg only "$ONLY" --arg tier "$TIER" --arg b "$B" --arg h "$H" --arg runner "$RUNNER_KIND" --arg run "$INIT_RUN" \
  --argjson judge "$JUDGE" --arg blp "$BL_PATH" --argjson blr "$BL_RECORDED" --argjson bln "$NEED_BASE" \
  --arg sem "$SEM" --argjson lim "$SEM_LIMIT" --argjson wg "$WAIT_GO" --argjson wr "$WAIT_RACE" \
  --argjson wd "$WAIT_DASH" --argjson wb "$WAIT_BASE" --arg ev "$EV" --argjson dur "$((END - START))" \
  --arg slice "$SLICE_KEY" --arg psha "$PLAN_SHA" '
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
      flaky: $F[0],
      judge_required: $judge,
      baseline: {sha: $b, source: (if $bln then "trusted_root" else null end),
                 path: (if $bln then $blp else null end), recorded: $blr},
      semaphore: {path: $sem, limit: $lim,
                  wait_seconds: {baseline: $wb, go: $wg, race: $wr, dashboard: $wd},
                  total_wait_seconds: ($wb + $wg + $wr + $wd)},
      evidence_dir: $ev,
      duration_seconds: $dur }' > "$TMP/summary.json"

# These three judge the commit itself (its content, its scope, its wiring): a
# failure here, in a part run too, ends every reusable pass of the commit
# before anyone hears of the failure.
if ! jq -e '.failed | all(. != "secrets" and . != "tamper" and . != "wiring")' "$TMP/summary.json" >/dev/null; then
  arb_reuse_revoke "$H" || fail "$ARB_ERR"
fi
arb_put "$TMP/summary.json" "$EV/summary.json" || fail "cannot record the summary"
if [ "$REUSE" = true ] && [ "$(jq -r .verdict "$TMP/summary.json")" = pass ]; then
  reuse_publish || echo "gates: this pass was not stored for reuse" >&2
fi
cat "$TMP/summary.json"
