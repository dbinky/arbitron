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
# semaphore_wait_seconds}. It writes nothing else and removes nothing. It
# refuses (exit 3) without a test_defect record or a positive
# ARB_TEST_SEM_LIMIT from the environment (stdin never sets it here). Exit 0
# whatever the counts: repro-check.sh judges them.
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
# The gate container runs under the dev seccomp profile (gate-seccomp.json;
# see gate-container.sh). Go test time limits: TIME LIMITS below.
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
# arguments by one helper (go_test): ARB_RACE_TEST_TIMEOUT (default 300m)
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
# GATE RESULT CACHE. One commit's suites run once. A PASS of build, go-tests,
# race, dashboard, embedded-dist or scripts is kept in ARB_GATE_CACHE (an
# absolute directory, default <trusted root>/gate-cache; "off" disables it;
# environment only, never stdin), under <head>/<gate>.<sha256 of its key>.
# The key is the head and base commits, the tier, a hash of everything else
# that decides a result (gates.sh, trust.sh and risk.sh; ENV_ID: the runner
# script and seccomp profile, the gate image's pinned id, the module and npm
# cache paths, memory and cpu limits, ARB_BASELINE_OS), and per gate:
# go-tests its limit, a hash of the baseline's packages and tests and the
# named tests; race its limit, its packages and a hash of the race baseline
# of exactly those packages. Every hash is taken of a file its producer
# wrote with a checked status, by a hash command whose own status is
# checked (hash_file), never of a pipeline; any failure means no reuse and
# no entry. An entry holds the gate's logs (every log a pass of that gate
# on this commit always leaves: gc_needs), each with its SHA-256; a pass
# with a flaky test is never kept. A go-tests or race entry stands for
# nothing by itself: its go test log is parsed and judged again
# (cached_judge) against this run's go list (go-tests) or race packages and
# this run's private baseline: results for exactly those packages, none
# incomplete, no failure the baseline does not hold, named tests passing.
# A reused gate says so (reused: true, detail "reused (recorded by run
# ...)"), and its logs are copied into this run's logs (each copy checked),
# so the secrets gate still scans them; a reused go-tests still feeds
# wiring. A failure is never cached, nor anything not complete. Entries are
# built aside and renamed into place, read from a private copy, and trusted
# only whole (entry.json exactly one strict JSON document for this key,
# every file listed and none else, each a regular file with its hash);
# anything else is a miss. Commit directories unused for
# ARB_GATE_CACHE_DAYS (default 14) are removed. The race baseline at a base
# is always raced at the base (never taken from a cached pass). Never
# cached: format, layering and sqlc (cheap), secrets (it scans this run's
# logs and the outgoing commits), tamper (its findings are this run's
# evidence for --record-judge) and wiring (it reads the approved plan). The
# module and npm caches are keyed by path, not content: after repairing one
# in place, run with ARB_GATE_FRESH=1.
#
# GENERATIONS. Each head directory holds .gen (0 when absent), read under
# the head's lock (.lock) when a run begins; a pass is published, under the
# same lock, only while it is unchanged. A fresh run that fails a gate moves
# it on and removes that gate's passes, so no run that began before a fresh
# failure publishes a pass after it.
#
# FRESH RUNS. ARB_GATE_FRESH=1 is an authoritative run from scratch: no
# cache entry is read or written, the baseline (and race baseline) of the
# base is recorded privately for this run and the persistent one is neither
# read nor written (the secrets gate's test-name exemptions too come only
# from this run's baseline), and a gate that fails moves the head's
# generation on and removes every cached pass of that gate at this head.
#
# GO. Every go test runs with -count=1: no result of Go's test cache is
# ever reused. Go's build cache is the container's own (thrown away with
# it). The gate image must resolve to an immutable id (docker/podman image
# inspect), which every container of the run starts from; one that cannot
# be pinned exits 2.
#
# CACHE ROOT. ARB_GATE_CACHE must be a plain absolute path with no control
# character, through no symbolic link, not /; its physical path outside the
# physical workspace and work tree and not holding them or the trusted root;
# owned by this user and writable by no one else, and so must everything in
# it (no symbolic link, nothing another user owns or can write), readable
# whole; and either new, empty, or marked by gates.sh (.arb-cache);
# otherwise exit 2. gates.sh makes everything in it under umask 077. Only
# directories named by a full commit id (found by a glob, never parsed
# output) are ever pruned.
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
#    "provenance": {"env": "<ENV_ID>", "go_timeout": "<limit>"},
#    "packages": {"<import path>": "pass|fail|skip"},
#    "tests": {"<import path>": {"TestX": "pass|fail|skip", ...}},
#    "summary": {...},
#    "race": {"covered": ["./dir", ...], "packages": {...}, "tests": {...},
#             "provenance": {"./dir": {"env": "<ENV_ID>", "race_timeout": "<limit>"}}}}
# A check reads a private copy of the baseline taken under its lock, and
# derives its judgments and cache keys from that copy only. A valid baseline
# whose provenance is not this run's environment and go test limit is
# recorded again (and replaced); a race package counts as covered only with
# this environment and race limit, and is raced at the base again otherwise.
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
RACE_TIMEOUT="${ARB_RACE_TEST_TIMEOUT-300m}"
duration_ok "$GO_TIMEOUT" || die "ARB_GO_TEST_TIMEOUT is not a Go duration: $GO_TIMEOUT"
duration_ok "$RACE_TIMEOUT" || die "ARB_RACE_TEST_TIMEOUT is not a Go duration: $RACE_TIMEOUT"
BASELINE_OS="${ARB_BASELINE_OS:-linux}"
# The gate result cache (GATE RESULT CACHE): an absolute directory, or off.
# ARB_GATE_FRESH=1 is an authoritative fresh run (FRESH RUNS): no entry is
# read or written, baselines are this run's own, and a failure removes the
# passes it contradicts.
FRESH="${ARB_GATE_FRESH:-0}"
case "$FRESH" in 0|1) ;; *) die "ARB_GATE_FRESH must be 0 or 1: $FRESH" ;; esac
GCACHE="${ARB_GATE_CACHE-$TR/gate-cache}"
case "$GCACHE" in
  off) GCACHE="" ;;
  /*) ;;
  *) die "ARB_GATE_CACHE must be an absolute directory or off: $GCACHE" ;;
esac
GCACHE_DAYS="${ARB_GATE_CACHE_DAYS:-14}"
int_or_die ARB_GATE_CACHE_DAYS "$GCACHE_DAYS"
# A fresh run reads and writes no cache entry; it only removes entries a
# failing gate of it contradicts (GC_INVAL).
GC_INVAL=""
[ "$FRESH" = 0 ] || { GC_INVAL="$GCACHE"; GCACHE=""; }
# The gate image, resolved once to its immutable id, which every container of
# this run is started from: a tag moved meanwhile changes nothing. An image
# that cannot be pinned to an id refuses the run (exit 2): baselines and
# cached results are keyed by what ran, and a bare tag says nothing.
GATE_IMAGE="${ARB_GATE_IMAGE:-}"; IMAGE_ID=""
if [ "$MODE" != judge ] && [ "$RUNNER_KIND" = container ]; then
  [ -n "$GATE_IMAGE" ] || die "ARB_GATE_IMAGE is not set: no gate container image to pin"
  case "${ARB_GATE_ENGINE:-docker}" in
    docker|podman) IMAGE_ID="$("${ARB_GATE_ENGINE:-docker}" image inspect --format '{{.Id}}' -- "$GATE_IMAGE" 2>/dev/null)" || IMAGE_ID="" ;;
  esac
  case "${IMAGE_ID#sha256:}" in *[!0-9a-f]*) IMAGE_ID="" ;; esac
  [ "${#IMAGE_ID}" -eq 64 ] || [ "${#IMAGE_ID}" -eq 71 ] || IMAGE_ID=""
  [ -n "$IMAGE_ID" ] || die "cannot pin the gate image $GATE_IMAGE to an id (image inspect failed)"
  GATE_IMAGE="$IMAGE_ID"
fi
TMP="$(mktemp -d)"
# The prepared dashboard dependencies are made read-only; restore write
# permission before removing them.
trap 'trap "" HUP INT TERM; chmod -R u+w "$TMP" 2>/dev/null; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

# hash_file <file>: its SHA-256, checked: 1 (nothing printed) unless the hash
# ran and printed 64 hex digits. Every key and identity is hashed from a file
# its producer wrote with a checked status, never from a pipeline (whose
# status is its last command's: a failed producer would hash as empty).
# The hash command's own status is checked (no pipe into cut).
hash_file() {
  [ -f "$1" ] && [ -r "$1" ] || return 1
  if command -v sha256sum >/dev/null 2>&1; then _hfo="$(sha256sum < "$1")" || return 1
  elif command -v shasum >/dev/null 2>&1; then _hfo="$(shasum -a 256 < "$1")" || return 1
  else return 1; fi
  _hfo="${_hfo%% *}"
  case "$_hfo" in *[!0-9a-f]*|'') return 1 ;; esac
  [ "${#_hfo}" -eq 64 ] || return 1
  printf '%s' "$_hfo"
}
# ENV_ID: everything besides the commit and the time limits that decides a
# test result: the runner (kind, script and seccomp profile), the image id,
# the module and npm cache paths, memory and cpus, the baseline OS. Baselines
# record it (provenance); the result cache keys on it.
hash_file_or_die() { _hf="$(hash_file "$1")" || die "cannot hash $2"; printf '%s' "$_hf"; }
case "$RUNNER_KIND" in
  container|custom)
    # A runner that is not there fails every gate that runs code (run_in);
    # one that is there but cannot be read is bad input.
    if [ -e "$RUNNER" ]; then
      { cat "$RUNNER" && { [ "$RUNNER_KIND" = custom ] || cat "$HERE/gate-seccomp.json"; }; } > "$TMP/env.rs" 2>/dev/null ||
        die "cannot read the gate runner: $RUNNER"
    else
      printf 'missing\n' > "$TMP/env.rs"
    fi ;;
  *) : > "$TMP/env.rs" ;;
esac
_env_rs="$(hash_file_or_die "$TMP/env.rs" "the gate runner")"
jq -nc --arg rk "$RUNNER_KIND" --arg rs "$_env_rs" --arg img "$IMAGE_ID" \
  --arg engine "${ARB_GATE_ENGINE:-}" --arg gomod "${ARB_GATE_GOMODCACHE:-}" --arg npm "${ARB_GATE_NPM_CACHE:-}" \
  --arg mem "${ARB_GATE_MEMORY:-}" --arg cpus "${ARB_GATE_CPUS:-}" --arg os "$BASELINE_OS" '
  {v: 1, runner: $rk, runner_sha: $rs, image_id: $img,
   engine: $engine, gomodcache: $gomod, npm_cache: $npm, memory: $mem, cpus: $cpus, baseline_os: $os}' \
  > "$TMP/env.json" || die "cannot write the environment identity"
ENV_ID="$(hash_file_or_die "$TMP/env.json" "the environment identity")"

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

# --- The result cache root (GATE RESULT CACHE) -----------------------------------
# under <a> <b>: <a> is <b> or lies inside it.
under() { case "$1/" in "$2"/*) return 0 ;; *) return 1 ;; esac; }
# is_sha <name>: a full commit id (40 or 64 lowercase hex digits).
is_sha() {
  case "$1" in ''|*[!0-9a-f]*) return 1 ;; esac
  [ "${#1}" -eq 40 ] || [ "${#1}" -eq 64 ]
}
# canon <dir>: the directory's physical path (every symbolic link resolved),
# or 1 when it does not exist.
canon() { (cd "$1" 2>/dev/null && pwd -P); }
# cache_root <var> <dir> <kind>: <dir> made (or checked) as a dedicated
# cache root of <kind>, or exit 2. It must be a plain absolute path (no
# empty, . or .. component, no trailing slash, no control character, not /)
# that is its own physical path (no symbolic link on the way); its physical
# path must lie outside the physical workspace and work tree (and not hold
# either) and must not hold the physical trusted root; it must be a
# directory of this user that no one else can write, holding no symbolic
# link anywhere; and either new, empty, or marked as a root of <kind> by its
# .arb-cache file. Nothing in an unmarked directory is ever used or pruned.
cache_root() {
  _cr_v="$1"; _cr_d="$2"; _cr_k="$3"
  case "$_cr_d" in
    /|*//*|*/./*|*/.|*/../*|*/..|*/) die "$_cr_v must be a plain absolute directory, not / : $_cr_d" ;;
  esac
  case "$_cr_d" in *[[:cntrl:]]*) die "$_cr_v must not hold a control character" ;; esac
  _cr_a="$_cr_d"
  while [ ! -e "$_cr_a" ] && [ ! -L "$_cr_a" ]; do _cr_a="${_cr_a%/*}"; [ -n "$_cr_a" ] || _cr_a=/; done
  if [ -L "$_cr_a" ] || [ ! -d "$_cr_a" ] || [ "$(canon "$_cr_a")" != "$_cr_a" ]; then
    die "$_cr_v must not pass through a symbolic link or a file: $_cr_d"
  fi
  for _cr_w in "${INIT_WS:-}" "${INIT_WORK:-}" "$TR"; do
    [ -n "$_cr_w" ] || continue
    _cr_p="$(canon "$_cr_w")" || _cr_p="$_cr_w"
    if under "$_cr_p" "$_cr_d"; then die "$_cr_v must not hold the workspace, the work tree or the trusted root: $_cr_d"; fi
    [ "$_cr_w" = "$TR" ] && continue
    if under "$_cr_d" "$_cr_p"; then die "$_cr_v must lie outside the workspace: $_cr_d"; fi
  done
  if [ ! -d "$_cr_d" ]; then
    (umask 077 && mkdir -p "$_cr_d") 2>/dev/null && chmod 700 "$_cr_d" || die "$_cr_v cannot be made: $_cr_d"
  fi
  [ -n "$(find "$_cr_d" -maxdepth 0 -type d -user "$(id -u)" ! -perm -020 ! -perm -002 2>/dev/null)" ] ||
    die "$_cr_v must be a directory of this user that no one else can write: $_cr_d"
  _cr_ls="$(ls -A "$_cr_d")" || die "$_cr_v cannot be listed: $_cr_d"
  if [ -f "$_cr_d/.arb-cache" ] && [ ! -L "$_cr_d/.arb-cache" ]; then
    [ "$(cat "$_cr_d/.arb-cache")" = "$_cr_k" ] || die "$_cr_v is marked as another kind of cache: $_cr_d"
  elif [ -z "$_cr_ls" ]; then
    (umask 077 && printf '%s\n' "$_cr_k" > "$_cr_d/.arb-cache") || die "$_cr_v cannot be marked: $_cr_d"
  else
    die "$_cr_v is not empty and not marked as a $_cr_k root (.arb-cache): $_cr_d"
  fi
  # Nothing in it may be a symbolic link, or anyone else's, or writable by
  # anyone else; and all of it must be readable.
  find "$_cr_d" -type l > "$TMP/cr.links" 2> "$TMP/cr.err" || die "$_cr_v cannot be read whole: $_cr_d"
  [ ! -s "$TMP/cr.err" ] || die "$_cr_v cannot be read whole: $_cr_d"
  [ ! -s "$TMP/cr.links" ] || die "$_cr_v holds a symbolic link (refusing to use or prune it): $_cr_d"
  find "$_cr_d" \( ! -user "$(id -u)" -o -perm -020 -o -perm -002 \) -print > "$TMP/cr.open" 2> "$TMP/cr.err" &&
    [ ! -s "$TMP/cr.err" ] || die "$_cr_v cannot be read whole: $_cr_d"
  [ ! -s "$TMP/cr.open" ] || die "$_cr_v holds something another user owns or can write: $_cr_d"
}
# prune_old <root> <days>: remove the commit directories of <root> (named by
# a full commit id, real directories) unused for more than <days> days.
# Names come from a glob, never from parsed output, and anything else in the
# root is left alone.
prune_old() {
  for _po_p in "$1"/*; do
    _po_n="${_po_p##*/}"
    is_sha "$_po_n" && [ -d "$_po_p" ] && [ ! -L "$_po_p" ] || continue
    [ -n "$(find "$_po_p" -maxdepth 0 -mtime +"$2" 2>/dev/null)" ] || continue
    rm -rf "${1:?}/$_po_n"
  done
}
# A result cache entry is checked whole when read and renamed into place
# when written, so pruning needs no lock: a pruned entry is a miss. A fresh
# run checks the root only when it exists (it may remove entries from it).
if [ -n "$GCACHE" ]; then
  cache_root ARB_GATE_CACHE "$GCACHE" gate-cache
  prune_old "$GCACHE" "$GCACHE_DAYS"
elif [ -n "$GC_INVAL" ] && [ -e "$GC_INVAL" ]; then
  cache_root ARB_GATE_CACHE "$GC_INVAL" gate-cache
fi
# A head's generation (<root>/<head>/.gen, 0 when absent) moves on whenever a
# fresh run fails a gate there. A run reads it when it begins and publishes
# a pass only while it is unchanged (both under the head's lock, fd 7), so
# no run that began before a fresh failure can publish a pass afterwards.
# gc_gen: the generation of $H in the cache root; 1 when it cannot be read.
gc_gen() {
  _gg_d="${GCACHE:-$GC_INVAL}/$H"
  if [ ! -e "$_gg_d/.gen" ] && [ ! -L "$_gg_d/.gen" ]; then printf 0; return 0; fi
  [ -f "$_gg_d/.gen" ] && [ ! -L "$_gg_d/.gen" ] || return 1
  _gg="$(cat "$_gg_d/.gen")" || return 1
  case "$_gg" in ''|*[!0-9]*) return 1 ;; esac
  [ "${#_gg}" -le 15 ] || return 1
  printf '%s' "$_gg"
}
# gc_head_lock <root>: the head's directory made (privately) and its lock
# held on fd 7; 1 (fd 7 closed) when it cannot be.
gc_head_lock() {
  is_sha "$H" && command -v flock >/dev/null 2>&1 || return 1
  (umask 077 && mkdir -p "$1/$H") 2>/dev/null && [ -d "$1/$H" ] && [ ! -L "$1/$H" ] || return 1
  (umask 077 && : >> "$1/$H/.lock") 2>/dev/null || return 1
  command exec 7>>"$1/$H/.lock" || return 1
  flock 7 || { exec 7>&-; return 1; }
}
GC_GEN0=""
if [ -n "$GCACHE" ]; then
  if gc_head_lock "$GCACHE"; then
    GC_GEN0="$(gc_gen)" || GC_GEN0=""
    exec 7>&-
  fi
  # No generation, no cache this run (nothing read, nothing written).
  [ -n "$GC_GEN0" ] || GCACHE=""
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

# run_in <root> <cwd> <cmd> [args...]: run branch code through the runner
# (the container runner starts the pinned image id). Exit 127: tool missing
# (host). Exit 126: runner missing.
run_in() {
  _root="$1"; _cwd="$2"; shift 2
  if [ "$RUNNER_KIND" = host ]; then
    command -v "$1" >/dev/null 2>&1 || { echo "gates: $1: command not found" >&2; return 127; }
    (cd "$_cwd" && "$@") 9>&- 7>&- 6>&-
  else
    [ -f "$RUNNER" ] || { echo "gates: gate runner not found: $RUNNER" >&2; return 126; }
    ARB_GATE_IMAGE="$GATE_IMAGE" ARB_GATE_RO="${RO_MOUNT:-}" sh "$RUNNER" "$_root" "$_cwd" "$@" 9>&- 7>&- 6>&-
  fi
}

# go_test <root> <cwd> [args...]: go test -json [args...] through the runner,
# with the one -timeout its arguments call for: RACE_TIMEOUT when they hold
# -race, GO_TIMEOUT otherwise, and always -count=1: no result of Go's test
# cache is ever reused (it cannot see a file a test reads through a
# subprocess). Every go test of check, repeat and record mode goes through
# here, so no call site picks its own limit or caching.
go_test() {
  _gt_r="$1"; _gt_c="$2"; shift 2
  _gt_lim="$GO_TIMEOUT"
  for _gt_a in "$@"; do [ "$_gt_a" != -race ] || _gt_lim="$RACE_TIMEOUT"; done
  run_in "$_gt_r" "$_gt_c" go test -json -count=1 -timeout "$_gt_lim" "$@"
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

# rerun_evidence <log> <pkg> <top> <rc>: the evidence of one re-run, or
# null when the run is not a complete, well-formed run of <top> alone in
# <pkg>. The raw events are read in order (go_results would keep the last of
# repeated events). Every line is a JSON object with Package <pkg>, a known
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
  jq -Rn --arg p "$2" --arg t "$3" --argjson rc "$4" '
    def target: type == "string" and (. == $t or startswith($t + "/"));
    def result: . == "pass" or . == "fail" or . == "skip";
    [inputs | (try fromjson catch null)] as $ev
    | if any($ev[]; type != "object"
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

# race_suite <root> <name> <expected> <dirs-file>: go_suite under -race on
# the package directories of <dirs-file>, one argument per line: split on
# newlines only, globbing off, so a directory name (always ./<path> or .)
# can never add a flag. (Paths with a control character, newline included,
# are refused upstream.)
race_suite() {
  _rs_ifs="$IFS"; set -f
  IFS='
'
  _rs_rc=0
  # shellcheck disable=SC2046 # split on newlines only, globbing off
  go_suite "$1" "$1" "$2" "$3" -race $(cat "$4") || _rs_rc=$?
  IFS="$_rs_ifs"; set +f
  return "$_rs_rc"
}

# write_baseline <res> <sha> <out-file>
write_baseline() {
  _os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  jq --arg sha "$2" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg os "$_os" --arg arch "$(uname -m)" \
     --arg cmd "go test -json -count=1 -timeout $GO_TIMEOUT ./..." --arg env "$ENV_ID" --arg gt "$GO_TIMEOUT" '
    {version: 1, sha: $sha, recorded_at: $at, os: $os, arch: $arch, command: $cmd,
     provenance: {env: $env, go_timeout: $gt},
     packages, tests,
     summary: {packages: (.packages | length),
               failed_packages: ([.packages[] | select(. == "fail")] | length),
               tests: ([.tests[][]] | length),
               failed_tests: ([.tests[][] | select(. == "fail")] | length)},
     race: {covered: [], packages: {}, tests: {}, provenance: {}}}' "$1" > "$3.tmp.$$"
  mv -f "$3.tmp.$$" "$3"
}

BL_DIR="$TR/baselines"

# bl_lock <baseline-path> / bl_unlock: an exclusive flock on <path>.lock (fd 8)
# around every read-modify-write of a baseline.
bl_lock() {
  command -v flock >/dev/null 2>&1 || { BL_LOCK_ERR="flock not found (needed to update a baseline)"; return 1; }
  command exec 8>>"$1.lock" || { BL_LOCK_ERR="cannot open $1.lock"; return 1; }
  flock 8 || { exec 8>&-; BL_LOCK_ERR="cannot lock $1"; return 1; }
}
bl_unlock() { exec 8>&-; }
# bl_prov_ok <baseline>: it was recorded in this environment (ENV_ID) with
# this go test limit. One that was not is recorded again (check mode).
bl_prov_ok() {
  jq -e --arg env "$ENV_ID" --arg t "$GO_TIMEOUT" '.provenance.env == $env and .provenance.go_timeout == $t' "$1" >/dev/null 2>&1
}
# bl_valid <baseline>: BL_ERR unless a version 1 baseline of $B from $BASELINE_OS.
bl_valid() {
  if ! jq -e --arg b "$B" '.version == 1 and .sha == $b and (.packages | type) == "object" and (.tests | type) == "object"' \
       "$1" >/dev/null 2>&1; then
    BL_ERR="the trusted baseline is not a version 1 baseline of $B"; return 1
  fi
  _bos="$(jq -r '.os // ""' "$1")"
  [ "$_bos" = "$BASELINE_OS" ] || { BL_ERR="baseline recorded on '$_bos'; only $BASELINE_OS baselines are accepted"; return 1; }
}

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

if [ "$MODE" = repeat ]; then
  [ "$PLAN_OK" = true ] || refuse "no approved plan for this run: ${PLAN_ERR:-no --slice-key given}"
  jq -e '.test_defect == true and (.root_tests | length) == 1 and (.test_file | type) == "string"' "$TMP/plan.json" >/dev/null 2>&1 ||
    refuse "the approved plan is not a test_defect plan (decision 0066)"
  SEM_LIMIT="$ARB_TEST_SEM_LIMIT"
  R_DIR="$(jq -r '.root_tests[0].dir' "$TMP/plan.json")"
  R_NAME="$(jq -r '.root_tests[0].name' "$TMP/plan.json")"
  R_MOD="$(tg show "$B:go.mod" 2>/dev/null | awk '$1 == "module" { print $2; exit }' || true)"
  [ -n "$R_MOD" ] || refuse "no module path in the base go.mod"
  R_PKG="$R_MOD/$R_DIR"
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
      go_test "$SNAP" "$SNAP" -run "^($R_NAME)\$" "$R_PKG" \
        > "$R_LOG.json" 2> "$R_LOG.stderr" || R_RC=$?
      sem_release
      case "$(rerun_evidence "$R_LOG.json" "$R_PKG" "$R_NAME" "$R_RC" |
              jq -r 'if . == null then "incomplete" elif .root == "fail" then "failed"
                     elif .root == "pass" and .pkg == "pass" then "passed" else "incomplete" end')" in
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
    --argjson i "$R_INC" --argjson w "$R_WAIT" '
    {head_sha: $h, base_sha: $b, run_id: $run, runner: $runner, plan_sha256: $psha,
     root: {dir: $d, name: $n}, count: $c, complete: ($p + $f), passed: $p, failed: $f,
     incomplete: $i, semaphore_wait_seconds: $w}' > "$TMP/repeat.json"
  cp "$TMP/repeat.json" "$EV/repeat.json.tmp.$$"
  mv -f "$EV/repeat.json.tmp.$$" "$EV/repeat.json"
  cat "$TMP/repeat.json"
  exit 0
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

# --- Gate result cache (see GATE RESULT CACHE) ---------------------------------
GC_DONE=""; GC_SUITE=""; GC_ENTRY=""
# gc_init: GC_SUITE, the hash of everything besides the commit that decides a
# gate's result (the gate scripts, the runner and its image, the caches and
# limits it is given), once. Returns 1 (nothing is read or written) when the
# cache is off or that cannot be fixed.
gc_init() {
  [ -n "$GCACHE" ] || return 1
  [ -z "$GC_DONE" ] || return "$GC_DONE"
  GC_DONE=1
  cat "$HERE/gates.sh" "$HERE/trust.sh" "$HERE/risk.sh" > "$TMP/gc.lib" || return 1
  _gc_lib="$(hash_file "$TMP/gc.lib")" || return 1
  jq -nc --arg lib "$_gc_lib" --arg env "$ENV_ID" '{v: 3, lib: $lib, env: $env}' > "$TMP/gc.suite" || return 1
  GC_SUITE="$(hash_file "$TMP/gc.suite")" || return 1
  GC_DONE=0
}
# gc_key <gate> <extra-json>: the full key of <gate> at this head and base.
# gc_keyhash <gate> <extra-json>: GC_K, the key, and GC_KH, its hash, each
# from a checked step; 1 (no reuse, no entry) when any fails.
gc_key() {
  jq -nc --arg g "$1" --arg s "$GC_SUITE" --arg h "$H" --arg b "$B" --arg t "$TIER" --argjson x "$2" \
    '{gate: $g, suite: $s, head: $h, base: $b, tier: $t} + $x'
}
gc_keyhash() {
  GC_K=""; GC_KH=""
  [ -n "$2" ] || return 1
  gc_key "$1" "$2" > "$TMP/gc.key" || return 1
  GC_KH="$(hash_file "$TMP/gc.key")" || return 1
  GC_K="$(cat "$TMP/gc.key")" && [ -n "$GC_K" ] || return 1
}
# gc_check <dir> <gate> [<key-json>]: 0 only for a whole, untampered entry:
# entry.json exactly one strict JSON document (arb_strict_json), well formed
# (for <key> exactly, when given), a pass with no flaky test, listing every
# file the entry holds and the files <gate> needs (gc_needs), each a regular
# file (no link) with the recorded SHA-256. (A go-tests or race entry is
# then judged again from its log: cached_judge.)
# gc_needs <gate>: every log a pass of <gate> on this commit always leaves
# (a JSON list; null when it cannot be told), the conditional ones decided
# by the commit itself: vet.log when Go packages changed, shellcheck.log
# when shell files changed, sh-tests.log when the commit holds sample shell
# tests (from its tree, as the scripts gate lists them).
gc_needs() {
  case "$1" in
    build) if [ -s "$TMP/pkgs" ]; then echo '["L.build.log", "L.vet.log"]'; else echo '["L.build.log"]'; fi ;;
    go-tests) echo '["L.go-test.json", "L.go-test.stderr"]' ;;
    race) echo '["L.race.json", "L.race.stderr"]' ;;
    dashboard) echo '["L.npm-ci.log", "L.tsc.log", "L.vitest.log"]' ;;
    embedded-dist) echo '["L.npm-ci.log", "L.npm-build.log"]' ;;
    scripts)
      tg ls-tree -r -z --name-only "$H" -- samples > "$TMP/gn.z" 2>/dev/null &&
        tr '\000' '\n' < "$TMP/gn.z" > "$TMP/gn.files" || { echo null; return 0; }
      _gn='"L.bats.log"'
      if grep -qE '^(samples|scripts|tests)/.*\.sh$' "$TMP/paths.head" 2>/dev/null; then _gn="$_gn, \"L.shellcheck.log\""; fi
      if grep -qE '^samples/(.*/)?[^/]*_test\.sh$' "$TMP/gn.files"; then _gn="$_gn, \"L.sh-tests.log\""; fi
      echo "[$_gn]" ;;
    *) echo null ;;
  esac
}
gc_check() {
  [ -d "$1" ] && [ ! -L "$1" ] && [ -f "$1/entry.json" ] && [ ! -L "$1/entry.json" ] || return 1
  arb_strict_json "$1/entry.json" || return 1
  jq -se 'length == 1' "$1/entry.json" >/dev/null 2>&1 || return 1
  jq -e --arg g "$2" --argjson k "${3:-null}" --argjson need "$(gc_needs "$2")" '
    type == "object" and $need != null
    and .version == 1 and .gate == $g and (.key | type) == "object" and .key.gate == $g
    and ($k == null or .key == $k) and .status == "pass" and (.detail | type) == "string"
    and .flaky == []
    and (.files | type) == "object"
    and all(.files | to_entries[]; (.key | test("^[A-Za-z0-9_-][A-Za-z0-9._-]*$")) and .key != "entry.json"
                                   and (.value | type) == "string" and (.value | test("^[0-9a-f]{64}$")))' \
    "$1/entry.json" >/dev/null 2>&1 || return 1
  jq -e --argjson need "$(gc_needs "$2")" '. as $e | all($need[]; . as $n | ($e.files | has($n)))' \
    "$1/entry.json" >/dev/null 2>&1 || return 1
  jq -r '.files | to_entries[] | "\(.value) \(.key)"' "$1/entry.json" > "$TMP/gc.sums" 2>/dev/null || return 1
  # Nothing in the entry that it does not list.
  for _gc_f in "$1"/* "$1"/.[!.]*; do
    [ -e "$_gc_f" ] || [ -L "$_gc_f" ] || continue
    [ "${_gc_f##*/}" = entry.json ] && continue
    awk -v n="${_gc_f##*/}" '$2 == n { f = 1 } END { exit !f }' "$TMP/gc.sums" || return 1
  done
  while read -r _gc_s _gc_f; do
    [ -f "$1/$_gc_f" ] && [ ! -L "$1/$_gc_f" ] || return 1
    _gc_h="$(hash_file "$1/$_gc_f")" && [ "$_gc_h" = "$_gc_s" ] || return 1
  done < "$TMP/gc.sums"
}
# gc_fetch <src-dir> <gate> [<key-json>]: a private copy of an entry, checked
# AFTER copying (nothing can change it between the check and its use).
# Sets GC_ENTRY to the copy.
GC_N=0
gc_fetch() {
  GC_ENTRY=""; GC_N=$((GC_N + 1))
  _gc_c="$TMP/gc.entry.$GC_N"
  rm -rf "$_gc_c"
  [ -d "$1" ] && [ ! -L "$1" ] || return 1
  cp -R "$1" "$_gc_c" 2>/dev/null || return 1
  gc_check "$_gc_c" "$2" "${3:-}" || return 1
  GC_ENTRY="$_gc_c"
}
# gc_lookup <gate> <extra-json>: GC_ENTRY for a cached pass of <gate> here.
gc_lookup() {
  GC_ENTRY=""
  gc_init || return 1
  gc_keyhash "$1" "$2" || return 1
  gc_fetch "$GCACHE/$H/$1.$GC_KH" "$1" "$GC_K"
}
# gc_restore <entry>: copy its logs into this run's logs (the secrets gate
# scans them as if they had been written now), each copy checked: 1, with
# every log it copied removed again, when any fails.
gc_restore() {
  : > "$TMP/gc.restored"
  for _gc_f in "$1"/L.*; do
    [ -f "$_gc_f" ] || continue
    printf '%s\n' "$LOGS/${_gc_f##*/L.}" >> "$TMP/gc.restored" &&
      cp "$_gc_f" "$LOGS/${_gc_f##*/L.}" 2>/dev/null &&
      cmp -s "$_gc_f" "$LOGS/${_gc_f##*/L.}" || { gc_unrestore; return 1; }
  done
}
gc_unrestore() {
  while IFS= read -r _gc_f; do rm -f "$_gc_f"; done < "$TMP/gc.restored" 2>/dev/null || true
  : > "$TMP/gc.restored" 2>/dev/null || true
}
# gc_record <gate> <entry>: record the cached pass of <gate> as this run's,
# marked reused, with its flaky tests. 1 when either cannot be recorded.
gc_record() {
  jq -s --slurpfile e "$2/entry.json" '.[0] + $e[0].flaky | unique' "$TMP/flaky.json" > "$TMP/flaky2.json" 2>/dev/null &&
    jq -c --arg g "$1" '{name: $g, status: "pass", reason: null, reused: true,
          detail: "reused (recorded by run \(.run_id // "?") at \(.recorded_at // "?")): \(.detail)"}' \
      "$2/entry.json" > "$TMP/gc.line" 2>/dev/null && [ "$(wc -l < "$TMP/gc.line")" -eq 1 ] || return 1
  mv "$TMP/flaky2.json" "$TMP/flaky.json" && cat "$TMP/gc.line" >> "$TMP/gates.ndjson" || return 1
  touch "$GCACHE/$H" 2>/dev/null || true
}
# gc_reuse <gate> <extra-json>: apply a cached pass of <gate>, if any: 0 only
# when its logs were restored whole and the pass recorded; otherwise the
# gate runs.
gc_reuse() {
  gc_lookup "$1" "$2" || return 1
  gc_restore "$GC_ENTRY" || return 1
  gc_record "$1" "$GC_ENTRY" || { gc_unrestore; return 1; }
}
# gc_store <gate> <extra-json> [<name>=<file> | <log-glob>]...: cache this
# run's result of <gate> when, and only when, it is a pass (a failure may be
# the environment's, so it is always run again). Files are copied; each
# <log-glob> names logs under $LOGS. The entry is built aside and renamed
# into place under a lock; any error leaves no entry. Never fails the run.
gc_store() {
  _gs_g="$1"; _gs_x="$2"; shift 2
  gc_init || return 0
  _gs_l="$(jq -c --arg g "$_gs_g" 'select(.name == $g)' "$TMP/gates.ndjson" | tail -n 1)"
  [ "$(printf '%s' "$_gs_l" | jq -r '.status' 2>/dev/null)" = pass ] || return 0
  # A pass with a flaky test is not kept (a reuse would judge its log again
  # and find the failure the re-run excused).
  jq -e --arg g "$_gs_g" 'map(select(if $g == "race" then endswith(" (race)")
                                     elif $g == "go-tests" then (endswith(" (race)") | not) else false end)) | length == 0' \
    "$TMP/flaky.json" >/dev/null 2>&1 || return 0
  gc_keyhash "$_gs_g" "$_gs_x" || return 0
  _gs_k="$GC_K"
  _gs_d="$GCACHE/$H/$_gs_g.$GC_KH"
  [ -n "$GC_GEN0" ] && [ -d "$GCACHE/$H" ] && [ ! -L "$GCACHE/$H" ] || return 0
  # Private throughout: everything made here is this user's alone.
  _gs_um="$(umask)"; umask 077
  _gs_t="$(mktemp -d "$GCACHE/$H/.tmp.XXXXXX" 2>/dev/null)" || { umask "$_gs_um"; return 0; }
  _gs_ok=1
  for _gs_p in "$@"; do
    case "$_gs_p" in
      *=*) cp "${_gs_p#*=}" "$_gs_t/${_gs_p%%=*}" 2>/dev/null || _gs_ok=0 ;;
      *) for _gs_f in "$LOGS"/$_gs_p; do
           [ -f "$_gs_f" ] || continue
           cp "$_gs_f" "$_gs_t/L.${_gs_f##*/}" 2>/dev/null || _gs_ok=0
         done ;;
    esac
  done
  : > "$TMP/gs.sums"
  for _gs_f in "$_gs_t"/*; do
    [ -f "$_gs_f" ] || continue
    _gs_s="$(hash_file "$_gs_f")" || _gs_ok=0
    printf '%s %s\n' "$_gs_s" "${_gs_f##*/}" >> "$TMP/gs.sums"
  done
  jq -n --argjson k "$_gs_k" --arg g "$_gs_g" --argjson l "$_gs_l" \
     --arg run "$INIT_RUN" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --rawfile sums "$TMP/gs.sums" '
    {version: 1, gate: $g, key: $k, status: "pass", detail: $l.detail, run_id: $run, recorded_at: $at,
     flaky: [],
     files: ($sums | split("\n") | map(select(. != "") | split(" ") | {key: .[1], value: .[0]}) | from_entries)}' \
    > "$_gs_t/entry.json" 2>/dev/null || _gs_ok=0
  if [ "$_gs_ok" = 1 ] && command -v flock >/dev/null 2>&1 && (: >> "$GCACHE/$H/.lock") 2>/dev/null &&
     command exec 7>>"$GCACHE/$H/.lock" && flock 7; then
    # Published only if no fresh run contradicted this head since this run
    # began (gc_gen: a fresh failure moves the head's generation on).
    if [ "$(gc_gen)" = "$GC_GEN0" ]; then
      rm -rf "$_gs_d" && mv "$_gs_t" "$_gs_d" || _gs_ok=0
    else
      _gs_ok=0
    fi
    exec 7>&-
  else
    _gs_ok=0
  fi
  [ "$_gs_ok" = 1 ] || rm -rf "$_gs_t"
  touch "$GCACHE/$H" 2>/dev/null || true
  umask "$_gs_um"
  return 0
}

WAIT_GO=0; WAIT_RACE=0; WAIT_DASH=0; WAIT_BASE=0
echo '[]' > "$TMP/new.json"
echo '[]' > "$TMP/flaky.json"
JUDGE=false

# --- build ---------------------------------------------------------------
if want build && ! gc_reuse build '{}'; then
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
  gc_store build '{}' build.log vet.log
fi

# --- baseline (trusted root only) ----------------------------------------
NEED_HEAD=false; NEED_BASE=false
selected go-tests && { NEED_HEAD=true; NEED_BASE=true; }
if selected wiring && [ -n "$SLICE_KEY" ]; then NEED_HEAD=true; fi
if selected race && [ "$TIER" != R1 ] && { [ -s "$TMP/race.dirs" ] || [ "$RACE_ALL" = true ]; }; then NEED_BASE=true; fi

BL_PATH="$BL_DIR/$B.json"; BL_RECORDED=false; BL_ERR=""
# BL: this run's private copy of the trusted baseline, taken under its lock
# once it is valid; every judgment and every cache key reads it (race adds
# only the packages it records itself; see race_merge), never the live file.
# A fresh run (ARB_GATE_FRESH=1) records its baseline from scratch into BL
# and never reads or writes the persistent one.
BL="$TMP/bl.json"
if [ "$NEED_BASE" = true ] && [ "$FRESH" = 1 ]; then
  fresh "$B" "$TMP/snap-base"
  if ! go_list "$TMP/snap-base" "$TMP/baseline.pkgs" baseline; then
    BL_ERR="could not record the baseline at $B: $SUITE_ERR"
  else
    set +e
    go_suite "$TMP/snap-base" "$TMP/snap-base" baseline "$TMP/baseline.pkgs" ./...
    rc=$?
    set -e
    WAIT_BASE="$SUITE_WAIT"
    if [ "$rc" -ne 0 ]; then BL_ERR="could not record the baseline at $B: $SUITE_ERR"
    else write_baseline "$TMP/baseline.res" "$B" "$BL"; bl_valid "$BL" || true; fi
  fi
elif [ "$NEED_BASE" = true ]; then
  mkdir -p "$BL_DIR"
  # Recorded when missing, or (when valid) recorded in another environment or
  # with another limit (bl_prov_ok): a baseline is a result of what ran it.
  if [ ! -f "$BL_PATH" ] || { bl_valid "$BL_PATH" && ! bl_prov_ok "$BL_PATH"; }; then
    BL_ERR=""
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
          if [ ! -f "$BL_PATH" ] || ! bl_prov_ok "$BL_PATH"; then mv -f "$TMP/new-baseline.json" "$BL_PATH"; BL_RECORDED=true; fi
          bl_unlock
        else
          BL_ERR="$BL_LOCK_ERR"
        fi
      fi
    fi
  fi
  if [ -z "$BL_ERR" ]; then
    if bl_lock "$BL_PATH"; then
      cp "$BL_PATH" "$BL" 2>/dev/null || BL_ERR="cannot read the trusted baseline of $B"
      bl_unlock
    else
      BL_ERR="$BL_LOCK_ERR"
    fi
  fi
  if [ -z "$BL_ERR" ] && bl_valid "$BL" && ! bl_prov_ok "$BL"; then
    BL_ERR="the trusted baseline of $B was recorded in another environment or with another limit"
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
# cached_judge <go-test-json> <expected> <baseline> <res-out>: a cached go
# test log judged as a run of it would be: results (parsed afresh) for
# exactly the expected packages, at least one, none incomplete, and no
# failure the baseline does not hold. 1 otherwise (the gate runs).
cached_judge() {
  [ -f "$1" ] && [ -s "$2" ] && [ -f "$3" ] || return 1
  go_results "$1" > "$4" 2>/dev/null || return 1
  jq -e --rawfile x "$2" '($x | split("\n") | map(select(. != "")) | unique) as $X
    | ($X | length) > 0 and (.packages | keys) == $X and all(.tests | keys[]; . as $p | $X | index($p) != null)
    and ((.incomplete // []) | length) == 0 and ((.unfinished // []) | length) == 0' "$4" >/dev/null 2>&1 || return 1
  new_failures "$3" "$4" > "$TMP/cj.new" 2>/dev/null && [ "$(jq length "$TMP/cj.new" 2>/dev/null)" = 0 ]
}

HEAD_OK=false; HEAD_ERR=""
# A cached pass of go-tests at this head, judged against this very baseline
# with these named tests, stands in for the head suite (its results feed
# wiring as if they had just been produced).
GO_REUSED=false; GO_X=""; GO_ENTRY=""
if selected go-tests && [ -z "$BL_ERR" ] && [ -f "$BL" ]; then
  getlist named_tests > "$TMP/named"
  # The key from checked steps only; any failure leaves GO_X empty (no reuse, no entry).
  if jq -cS '{packages, tests}' "$BL" > "$TMP/bl.gx" && _gx_bl="$(hash_file "$TMP/bl.gx")"; then
    GO_X="$(jq -nc --rawfile n "$TMP/named" --arg bl "$_gx_bl" \
      --arg t "$GO_TIMEOUT" '{go_timeout: $t, baseline: $bl, named: ($n | split("\n") | map(select(. != "")) | unique)}')" || GO_X=""
  fi
  # A cached pass is only its go test log: it is judged again here, as the
  # head's run would be, against this run's go list and private baseline.
  if [ -n "$GO_X" ] && gc_lookup go-tests "$GO_X" && head_pkgs &&
     cached_judge "$GC_ENTRY/L.go-test.json" "$TMP/head.pkgs" "$BL" "$TMP/go-test.res" &&
     not_passing "$TMP/go-test.res" "$TMP/named" > "$TMP/named.bad" && [ "$(jq length "$TMP/named.bad")" = 0 ] &&
     gc_restore "$GC_ENTRY"; then
    GO_REUSED=true; GO_ENTRY="$GC_ENTRY"; HEAD_OK=true; NEED_HEAD=false
  else
    rm -f "$TMP/go-test.res"
  fi
fi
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
      go_test "$SNAP" "$SNAP" "$@" -run "^($_iso_top)\$" "$_iso_pkg" \
        > "$_iso_log.json" 2> "$_iso_log.stderr" || _iso_rc=$?
      sem_release
      rerun_evidence "$_iso_log.json" "$_iso_pkg" "$_iso_top" "$_iso_rc" > "$TMP/$_iso_lab.rr"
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


# --- go-tests ------------------------------------------------------------------
if want go-tests; then
  getlist named_tests > "$TMP/named"
  if [ "$GO_REUSED" = true ]; then
    gc_record go-tests "$GO_ENTRY" || set_gate go-tests fail "cannot record the reused result of go-tests"
  elif [ "$HEAD_OK" != true ]; then
    set_gate go-tests fail "$HEAD_ERR"
  elif [ -n "$BL_ERR" ]; then
    set_gate go-tests fail "$BL_ERR"
  else
    new_failures "$BL" "$TMP/go-test.res" > "$TMP/new.json"
    if [ "$(jq length "$TMP/new.json")" -gt 0 ]; then
      isolate "$TMP/new.json" "$TMP/go-test.res" "$BL" "$TMP/head.pkgs" go-test ""
      WAIT_GO=$((WAIT_GO + ISO_WAIT))
    fi
    not_passing "$TMP/go-test.res" "$TMP/named" > "$TMP/named.bad"
    n="$(jq length "$TMP/new.json")"
    if [ "$n" -gt 0 ]; then
      set_gate go-tests fail "$n new failure(s) vs the baseline of $B: $(jq -r '.[0:10] | join("; ")' "$TMP/new.json")$(flaky_note "")"
    elif [ "$(jq length "$TMP/named.bad")" -gt 0 ]; then
      set_gate go-tests fail "named test(s) did not pass: $(jq -r 'join(", ")' "$TMP/named.bad")$(flaky_note "")"
    else
      set_gate go-tests pass "no new failures vs the trusted baseline of $B; $(jq -r '[.tests[][]] | length' "$TMP/go-test.res") test results$(flaky_note "")"
    fi
  fi
  if [ "$GO_REUSED" != true ] && [ -n "$GO_X" ]; then
    gc_store go-tests "$GO_X" go-test.json go-test.stderr
  fi
fi

# --- race (its own baseline section) ---------------------------------------------
# race_merge <baseline>: <baseline> with the race results recorded now
# ($TMP/race-base.res, for the dirs of $TMP/race.missing): each package
# recorded replaces whatever was there for it, with this run's provenance;
# nothing else in <baseline> changes (results for other packages are dropped).
race_merge() {
  jq --slurpfile r "$TMP/race-base.res" --rawfile m "$TMP/race.missing" --rawfile mp "$TMP/race.missing.exp" \
     --arg env "$ENV_ID" --arg t "$RACE_TIMEOUT" '
    ($m | split("\n") | map(select(. != ""))) as $M
    | ($mp | split("\n") | map(select(. != "")) | map({key: ., value: true}) | from_entries) as $P
    | .race = ((.race // {covered: [], packages: {}, tests: {}})
      | .covered = ((.covered + $M) | unique)
      | .provenance = (reduce $M[] as $d ((.provenance // {}); .[$d] = {env: $env, race_timeout: $t}))
      | .packages = ((.packages | with_entries(select($P[.key] != true)))
                     + ($r[0].packages | with_entries(select($P[.key] == true))))
      | .tests = ((.tests | with_entries(select($P[.key] != true)))
                  + ($r[0].tests | with_entries(select($P[.key] == true)))))' "$1"
}
RACE_BL_SRC="$TMP/bl.json"
# race_key: RACE_X, the race gate's key beyond the commit: its packages, its
# limit, and the race baseline's entries for exactly those packages (other
# runs may add coverage for other packages without making this a miss).
race_key() {
  RACE_X=""
  pkg_paths "$TMP/race.dirs" > "$TMP/race.exp" && [ -s "$TMP/race.exp" ] || return 1
  jq -cS --rawfile e "$TMP/race.exp" '
    ($e | split("\n") | map(select(. != "")) | map({key: ., value: true}) | from_entries) as $E
    | (.race // {}) as $r
    | {packages: (($r.packages // {}) | with_entries(select($E[.key] == true))),
       tests: (($r.tests // {}) | with_entries(select($E[.key] == true)))}' "$RACE_BL_SRC" > "$TMP/race.keybl" || return 1
  _rk_bl="$(hash_file "$TMP/race.keybl")" || return 1
  RACE_X="$(jq -nc --rawfile d "$TMP/race.dirs" --arg t "$RACE_TIMEOUT" --arg bl "$_rk_bl" \
    '{race_timeout: $t, dirs: ($d | split("\n") | map(select(. != ""))), race_baseline: $bl}')" && [ -n "$RACE_X" ]
}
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
      # Record the race baseline for packages it does not cover yet: a
      # package is covered only when its race baseline was recorded in this
      # environment with this race limit (.race.provenance).
      jq -r --arg env "$ENV_ID" --arg t "$RACE_TIMEOUT" '(.race.provenance // {}) as $p
        | (.race.covered // [])[] | select(($p[.] // null) == {env: $env, race_timeout: $t})' "$BL" | sort -u > "$TMP/race.covered"
      comm -23 "$TMP/race.dirs" "$TMP/race.covered" > "$TMP/race.missing"
    fi
    # A cached pass needs the race baseline of every package it raced.
    RACE_REUSED=false; RACE_ENTRY=""
    # A cached pass is only its go test -race log, judged again here against
    # this run's packages and private race baseline.
    if [ -z "$RACE_ERR" ] && [ ! -s "$TMP/race.missing" ] && race_key && gc_lookup race "$RACE_X" &&
       jq '.race // {packages: {}, tests: {}}' "$BL" > "$TMP/race.bl" &&
       cached_judge "$GC_ENTRY/L.race.json" "$TMP/race.exp" "$TMP/race.bl" "$TMP/race.res" && gc_restore "$GC_ENTRY"; then
      RACE_REUSED=true; RACE_ENTRY="$GC_ENTRY"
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
        race_suite "$TMP/snap-base" race-base "$TMP/race-base.exp" "$TMP/race.atbase"
        rc=$?
        set -e
        WAIT_BASE=$((WAIT_BASE + SUITE_WAIT))
        [ "$rc" -eq 0 ] || RACE_ERR="could not record the race baseline at $B: $SUITE_ERR"
      fi
      if [ -z "$RACE_ERR" ]; then
        # This run judges (and keys) against its own private copy plus ONLY
        # the packages it recorded now: race_merge into BL, never a re-read
        # of the live file, which a concurrent run (another environment or
        # limit) may have changed. Separately, the same packages are merged
        # into the live baseline under its lock, so a concurrent run's
        # coverage of other packages stays. A fresh run writes nothing.
        pkg_paths "$TMP/race.missing" > "$TMP/race.missing.exp"
        race_merge "$BL" > "$TMP/bl.merged" && mv "$TMP/bl.merged" "$BL" || RACE_ERR="cannot merge the race baseline"
        if [ -z "$RACE_ERR" ] && [ "$FRESH" = 0 ]; then
          if bl_lock "$BL_PATH"; then
            race_merge "$BL_PATH" > "$BL_PATH.tmp.$$" && mv -f "$BL_PATH.tmp.$$" "$BL_PATH" || RACE_ERR="cannot update the race baseline"
            bl_unlock
          else
            RACE_ERR="$BL_LOCK_ERR"
          fi
        fi
      fi
    fi
    if [ "$RACE_REUSED" = true ]; then
      gc_record race "$RACE_ENTRY" || set_gate race fail "cannot record the reused result of race"
    elif [ -n "$RACE_ERR" ]; then
      set_gate race fail "$RACE_ERR"
    else
      jq '.race // {packages: {}, tests: {}}' "$BL" > "$TMP/race.bl"
      fresh "$H" "$SNAP"
      pkg_paths "$TMP/race.dirs" > "$TMP/race.exp"
      set +e
      race_suite "$SNAP" race "$TMP/race.exp" "$TMP/race.dirs"
      rc=$?
      set -e
      WAIT_RACE="$SUITE_WAIT"
      if [ "$rc" -ne 0 ]; then
        set_gate race fail "$SUITE_ERR"
      else
        new_failures "$TMP/race.bl" "$TMP/race.res" > "$TMP/race.new"
        if [ "$(jq length "$TMP/race.new")" -gt 0 ]; then
          # Only packages go list names at HEAD; none when it cannot list them.
          if head_pkgs; then grep -Fxf "$TMP/head.pkgs" "$TMP/race.exp" > "$TMP/race.iso.exp" || true
          else : > "$TMP/race.iso.exp"; fi
          isolate "$TMP/race.new" "$TMP/race.res" "$TMP/race.bl" "$TMP/race.iso.exp" race " (race)" -race
          WAIT_RACE=$((WAIT_RACE + ISO_WAIT))
        fi
        n="$(jq length "$TMP/race.new")"
        if [ "$n" -gt 0 ]; then set_gate race fail "$n new failure(s) under -race vs the race baseline: $(jq -r '.[0:10] | join("; ")' "$TMP/race.new")$(flaky_note " (race)")"
        else set_gate race pass "go test -race on $(wc -l < "$TMP/race.dirs" | tr -d ' ') package(s)$(flaky_note " (race)")"; fi
        jq -s 'add | unique' "$TMP/new.json" "$TMP/race.new" > "$TMP/new2.json" && mv "$TMP/new2.json" "$TMP/new.json"
        race_key && gc_store race "$RACE_X" race.json race.stderr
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
# A cached pass of either stands; only the other is checked.
DASH_RUN=false; DIST_RUN=false
if [ "$DASH_CHANGED" = true ]; then
  if [ "$DASH_SEL" = true ] && gc_reuse dashboard '{}'; then DASH_SEL=false; DASH_RUN=reused; fi
  if [ "$DIST_SEL" = true ] && gc_reuse embedded-dist '{}'; then DIST_SEL=false; DIST_RUN=reused; fi
fi
[ "$DASH_SEL" != true ] || DASH_RUN=true
[ "$DIST_SEL" != true ] || DIST_RUN=true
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

[ "$DASH_RUN" != true ] || gc_store dashboard '{}' npm-ci.log tsc.log vitest.log
[ "$DIST_RUN" != true ] || gc_store embedded-dist '{}' npm-ci.log npm-build.log

# --- scripts ---------------------------------------------------------------------
if want scripts; then
  if [ "$SCRIPTS_CHANGED" != true ]; then
    skip_gate scripts no_script_change "samples/, scripts/ and tests/ not changed"
  elif gc_reuse scripts '{}'; then
    :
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
    gc_store scripts '{}' shellcheck.log bats.log sh-tests.log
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

# bats_root_block <suite-at-H> <test name>: print the body of the one
# @test "<name>" { block. Fails unless no other line holding "@test" names
# <name> (whatever its spacing or form), the definition starts at column 0
# and ends in "{", and the body ends at a "}" at column 0 (a trailing
# "# comment" allowed) with no "}" word, function definition or @test line
# inside it; no hand-written test_* function and no control byte anywhere. Plain titles only (slice-check refuses quotes, backslashes and
# "$" in a bats root name). Strings come through ENVIRON: awk -v would
# expand escapes.
bats_root_block() {
  # Control bytes (NUL, CR and the like) fail: bats strips some of them
  # before parsing, so the suite it runs is not the text checked here.
  tg show "$H:$1" > "$TMP/root.suite" 2>/dev/null || return 1
  [ "$(wc -c < "$TMP/root.suite")" = "$(tr -d '\000' < "$TMP/root.suite" | wc -c)" ] || return 1
  ! LC_ALL=C grep -q "$(printf '[\001-\010\013-\037\177]')" "$TMP/root.suite" || return 1
  ARB_N="$2" awk '
    BEGIN { n = ENVIRON["ARB_N"]; d = "@test \"" n "\"" }
    # A hand-written test_* function could replace the function bats
    # generates for the root.
    # Any form: after any non-name character, with any body or none on the
    # line. A ":" after the parentheses is Python (def test_a():), not shell.
    /(^|[^A-Za-z0-9_])function[ \t]+test_/ || /(^|[^A-Za-z0-9_])test_[A-Za-z0-9_-]*[ \t]*\([ \t]*\)([ \t]*[^ \t:]|[ \t]*$)/ { bad = 1 }
    !inb && /@test/ && index($0, n) > 0 {
      defs++
      if (index($0, d) != 1 || substr($0, length(d) + 1) !~ /^[ \t]*\{[ \t]*$/) bad = 1
      if (!closed) inb = 1
      next
    }
    inb && /^\}[ \t]*(#.*)?$/ { inb = 0; closed = 1; next }
    inb {
      if ($0 ~ /(^|[ \t;&|])\}([ \t;&|<>]|$)/ || $0 ~ /@test/ || $0 ~ /(^|[ \t;&|(])function[ \t]/ ||
          $0 ~ /[A-Za-z_][A-Za-z0-9_:.-]*[ \t]*\([ \t]*\)/) bad = 1
      print; next
    }
    END { exit (defs == 1 && closed && !bad && !inb) ? 0 : 1 }' "$TMP/root.suite"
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
          if ! bats_root_block "$d" "$n" > "$TMP/root.body"; then
            werr="$werr $d:$n is not one plain @test block in $d (defined once, at the start of a line, closed by a } at the start of a line);"; continue
          fi
          if ! bats_names_path "$TMP/root.body" "$ENTRY"; then
            werr="$werr $d:$n does not name the entry path $ENTRY in its body (outside comments);"; continue
          fi
          # The root runs alone, on a fresh snapshot of the head, whatever
          # else changed: its TAP must be exactly "1..1" and "ok 1 <name>".
          re="^$(printf '%s' "$n" | sed 's/[][\.*^$+?(){}|/]/\\&/g')\$"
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
  #   own baseline run (ordinary or -race) recorded, complete, for that package (a subtest name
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
  # Names come only from this run's own baseline (BL: the private copy, or
  # in a fresh run the one recorded now, with what race recorded merged in),
  # never from the stored file, which may differ; without a valid one, none.
  if [ -z "$SECRETS_ERR" ] && [ "$NEED_BASE" = true ] && [ -z "$BL_ERR" ] && [ -f "$BL" ] && (bl_valid "$BL") &&
     awk -F '\t' '$2 == "log" && $5 == "name" { f = 1 } END { exit !f }' "$TMP/hits.all"; then
    jq -r '[(.tests // {}), (.race.tests // {})][] | to_entries[] | .key as $p | .value | keys[] | "\($p)\t\(.)"' "$BL" > "$TMP/trusted.names" ||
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

# --- a fresh run contradicts cached passes -----------------------------------------
# ARB_GATE_FRESH=1: when a gate fails, the head's generation moves on (so no
# run that began earlier publishes a pass afterwards) and every cached pass
# of that gate at this head (whatever its key) is removed, under the head's
# lock. Only entry names gates.sh makes (<gate>.<64 hex>). A root that did
# not exist when this run began is checked now (a run that began meanwhile
# made it); one that fails the root checks is left alone.
if [ -n "$GC_INVAL" ]; then
  jq -r 'select(.status == "fail") | .name' "$TMP/gates.ndjson" 2>/dev/null |
    grep -xE 'build|go-tests|race|dashboard|embedded-dist|scripts' | sort -u > "$TMP/fi.gates" || true
  if [ -s "$TMP/fi.gates" ] && [ -d "$GC_INVAL" ] && (cache_root ARB_GATE_CACHE "$GC_INVAL" gate-cache) 2>/dev/null &&
     [ -d "$GC_INVAL/$H" ] && [ ! -L "$GC_INVAL/$H" ]; then
    if gc_head_lock "$GC_INVAL"; then
      if _fi_n="$(gc_gen)"; then
        (umask 077 && printf '%s\n' "$((_fi_n + 1))" > "$GC_INVAL/$H/.gen.tmp" && mv -f "$GC_INVAL/$H/.gen.tmp" "$GC_INVAL/$H/.gen") ||
          echo "gates: cannot move the generation of $H on" >&2
      else
        echo "gates: cannot read the generation of $H" >&2
      fi
    else
      echo "gates: cannot lock $GC_INVAL/$H; removing its contradicted passes unlocked" >&2
    fi
    while IFS= read -r _fi_g; do
      for _fi_e in "$GC_INVAL/$H/$_fi_g".*; do
        _fi_h="${_fi_e##*/"$_fi_g".}"
        case "$_fi_h" in ''|*[!0-9a-f]*) continue ;; esac
        [ "${#_fi_h}" -eq 64 ] && [ -d "$_fi_e" ] && [ ! -L "$_fi_e" ] || continue
        rm -rf "$_fi_e"
      done
    done < "$TMP/fi.gates"
    exec 7>&-
  fi
fi

# --- summary (the evidence) ----------------------------------------------------
END="$(date +%s)"
jq -n --slurpfile G "$TMP/gates.ndjson" --slurpfile N "$TMP/new.json" --slurpfile F "$TMP/flaky.json" --arg order "$ALL_GATES" \
  --arg only "$ONLY" --arg tier "$TIER" --arg b "$B" --arg h "$H" --arg runner "$RUNNER_KIND" --arg run "$INIT_RUN" \
  --argjson judge "$JUDGE" --arg blp "$BL_PATH" --argjson blr "$BL_RECORDED" --argjson bln "$NEED_BASE" --argjson fresh "$([ "$FRESH" = 1 ] && echo true || echo false)" \
  --arg sem "$SEM" --argjson lim "$SEM_LIMIT" --argjson wg "$WAIT_GO" --argjson wr "$WAIT_RACE" \
  --argjson wd "$WAIT_DASH" --argjson wb "$WAIT_BASE" --arg ev "$EV" --argjson dur "$((END - START))" \
  --arg slice "$SLICE_KEY" --arg psha "$PLAN_SHA" '
  ($G | map({key: .name, value: {status, reason, detail, reused: (.reused == true)}}) | from_entries) as $m
  | ($order | split(" ")) as $o
  | ($o | map(select($m[.].status == "fail"))) as $failed
  | { verdict: (if ($failed | length) > 0 then "fail" elif $only != "" then "partial" else "pass" end),
      partial: ($only != ""),
      tier: $tier, base_sha: $b, head_sha: $h, run_id: $run, runner: $runner,
      slice_run: ($slice != ""),
      plan_sha256: (if $psha == "" then null else $psha end),
      gates: (reduce $o[] as $k ({}; .[$k] = ($m[$k] // {status: "skipped", reason: "not_selected", detail: "not run"}))),
      failed: $failed,
      reused: [$o[] | select($m[.].reused == true)],
      new_failures: $N[0],
      flaky: $F[0],
      judge_required: $judge,
      fresh: $fresh,
      baseline: {sha: $b, source: (if $bln | not then null elif $fresh then "recorded_this_run" else "trusted_root" end),
                 path: (if $bln and ($fresh | not) then $blp else null end), recorded: ($blr or ($bln and $fresh))},
      semaphore: {path: $sem, limit: $lim,
                  wait_seconds: {baseline: $wb, go: $wg, race: $wr, dashboard: $wd},
                  total_wait_seconds: ($wb + $wg + $wr + $wd)},
      evidence_dir: $ev,
      duration_seconds: $dur }' > "$TMP/summary.json"

cp "$TMP/summary.json" "$EV/summary.json.tmp.$$"
mv -f "$EV/summary.json.tmp.$$" "$EV/summary.json"
cat "$TMP/summary.json"
