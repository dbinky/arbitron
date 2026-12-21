---
slice: gates-race-limit-and-seccomp
title: The race gate gets its own time limit and the gate container runs under the dev seccomp profile
root_test: tests/arb/gates.bats:race: every -race run uses ARB_RACE_TEST_TIMEOUT, every other go test run ARB_GO_TEST_TIMEOUT
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, scripts/arb/lib/gate-container.sh, scripts/arb/lib/gate-seccomp.json, scripts/arb/README.md, tests/arb/gates.bats, tests/arb/gate-container.bats, tests/arb/helpers.bash, docs/slices/GATES-race-limit-and-seccomp.md]
depends_on: []
produces: [ARB_RACE_TEST_TIMEOUT, gate-seccomp.json]
consumes: []
---

# The race gate's own time limit, and the gate container's seccomp profile

Records 0132 and 0144, and the seccomp part of 0133. `scripts/arb/lib/gates.sh`
runs every `go test`, ordinary or `-race`, with one `-timeout`,
`ARB_GO_TEST_TIMEOUT` (default 30m). On the remote-runners epic branch
(DR-057), the `-race` run of `cmd/arbitron` alone was still going when the
configured 120-minute limit stopped it, so that branch's race baseline could
not record complete results and its race gate could not pass. Separately,
`scripts/arb/lib/gate-container.sh` runs the gate container under the engine's
default seccomp profile, which refuses syscalls the repository's sandbox
script tests need; the dev server's container already runs under
`deploy/dev/seccomp-dev.json`.

The scripts gate's comparison with the base (record 0143) is NOT part of this
slice and comes later; the scripts gate is unchanged here.

How this lands (record 0147): the orchestrator installed the same profile and
flag in the live, trusted gate library on 2026-12-21, after a GPT review and a
smoke run (journal docs/state/orchestrator/journal/2026-12-21.md). Before
triggering this slice, the orchestrator verifies that the live
`gate-seccomp.json` still hashes to `deploy/dev/seccomp-dev.json` on the
slice's base and that the live `gate-container.sh` passes it, so this slice's
scripts gate runs the sandbox suites under the profile. This slice brings the same profile
(byte for byte) and flag to main, and adds the race limit. After it merges, the
live library is synced from main.

Prerequisite: the scripts gate runs every bats suite and fails on any
failure, and two manifest-append tests fail under the gate image's git 2.53
until the LIB-manifest-append-git-2-53 slice merges. This slice is started
only from a base that already contains that fix.

The configured limits are unchanged: the ARB workflows' gate nodes set
`ARB_GO_TEST_TIMEOUT=120m` (the 30m default applies only where no value is
configured), and this slice adds no node configuration. Rollout, done by the
orchestrator in the live ARB workflows before the queued fixes resume, not by
this slice: every gate node that may run the race gate at both base and head
(ARB-slice gates-part and gates-full, ARB-fix gates, ARB-review gates,
ARB-gate-smoke gates, which forwards a caller-supplied gate list; ARB-fix
gates-red runs only build and go-tests and is not one) gets a node deadline of at least 2 x ARB_RACE_TEST_TIMEOUT plus the
ordinary suite (at least 12 h), and sets `ARB_RACE_TEST_TIMEOUT=300m`
explicitly.

The shell helpers named below (`go_suite`, `isolate`, `run_in`) are internal
functions of gates.sh, not cross-slice contracts.

## The contract

- `ARB_RACE_TEST_TIMEOUT` (default `300m`) is the `-timeout` of every `go test`
  run that has `-race` among its arguments: the race baseline recording at the
  base, the head's race suite, and the race gate's re-runs. Every other
  `go test` run keeps `ARB_GO_TEST_TIMEOUT` (default `30m`). No package is left
  out of the race gate to fit a limit.
- Both values must be `0` or one or more `<number><unit>` (units `ns`, `us`,
  `µs`, `ms`, `s`, `m`, `h`; the number is digits with an optional fraction of
  at most 9 digits, such as `1.5h`, `.5s`, `1.s`), with a total of at most
  `1000h`. Anything else, including a sign, a longer fraction or a larger
  total that Go itself would accept, makes gates.sh exit 2 with
  `<VAR> is not a Go duration: <value>` before any gate runs. A variable that
  is set but empty is bad input, not the default; an unset variable takes the
  default.
- `gate-container.sh` passes `--security-opt seccomp=<path>` to the engine,
  where `<path>` is `gate-seccomp.json` in the same directory as the script.
  `scripts/arb/lib/gate-seccomp.json` is byte-identical to
  `deploy/dev/seccomp-dev.json`. A missing or unreadable profile makes
  gate-container.sh fail (exit 125, a one-line reason on stderr) without
  starting a container; it never falls back to the default or unconfined
  profile. Every other container flag is unchanged.
- The header comments of both scripts and `scripts/arb/README.md` describe the
  two limits and the profile.

## Task 1: Every -race run uses the race limit (root test)

- [ ] Add the root test tests/arb/gates.bats:race: every -race run uses ARB_RACE_TEST_TIMEOUT, every other go test run ARB_GO_TEST_TIMEOUT
- [ ] Write it with the file's existing stub-`go` fixtures (the ones the `go-tests:` and race tests use to record each go invocation), on an R2 change that reaches a package, with no race baseline recorded yet so the race baseline recording runs too. Its body runs the script by its repository path, `sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh"`, with the same input and flags the file's `gates()` helper passes. Set `ARB_GO_TEST_TIMEOUT=11m` and `ARB_RACE_TEST_TIMEOUT=7m`. Assert from the recorded invocations: every `go test` whose arguments contain `-race` has `-timeout 7m` (there is at least one at the base and one at the head); every other `go test` has `-timeout 11m`; no invocation has another `-timeout`.
- [ ] Add `@test "race: ARB_RACE_TEST_TIMEOUT defaults to 300m"`: the same run with both variables unset; every `-race` invocation has `-timeout 300m` and every other one `-timeout 30m`.
- [ ] Run `bats tests/arb/gates.bats -f 'race: '` and confirm both new tests fail.
- [ ] In gates.sh, read `RACE_TIMEOUT="${ARB_RACE_TEST_TIMEOUT-300m}"` and give every `go test` invocation the race limit exactly when its arguments contain `-race` (one helper that picks the limit from the arguments, used by every `go test` call site, so no call site picks its own).
- [ ] Run `bats tests/arb/gates.bats`; all pass.

## Task 2: Both limits are validated as bounded Go durations

- [ ] Add `@test "limits: a valid duration is accepted"` looping over `0`, `30m`, `1h30m`, `1.5h`, `.5s`, `1.s`, `100µs`, `100us`, `1000h`, `999h59m60s`, `1.123456789s` for each of the two variables (the other left unset): gates.sh does not exit 2.
- [ ] Add `@test "limits: anything else exits 2 before any gate runs"` looping over `''` (set but empty), `30`, `-1m`, `+1m`, `1.1234567890s`, `1000h1ns`, `1001h`, `1d`, `m`, `1m `, ` 1m`, `1e3s` for each variable: exit 2, stderr names the variable and the value as `<VAR> is not a Go duration: <value>`, and the stub `go` was never invoked.
- [ ] Run `bats tests/arb/gates.bats -f 'limits: '` and confirm the second test fails (today only a character check applies, to one variable).
- [ ] Add `duration_ok <value>` to gates.sh implementing the contract with exact integer arithmetic (nanoseconds; reject before overflow), validate both variables with it right after they are read, and drop the old character check.
- [ ] Run `bats tests/arb/gates.bats`; all pass.

## Task 3: The gate container runs under the dev seccomp profile

- [ ] Add `@test "the container runs under the repository's gate seccomp profile"` in `tests/arb/gate-container.bats`: with the file's engine stub, the recorded `run` arguments contain the pair `--security-opt seccomp=<lib dir>/gate-seccomp.json` (the absolute path of the file beside the script) and still contain `--security-opt no-new-privileges`; and `cmp "$LIB/gate-seccomp.json" "$BATS_TEST_DIRNAME/../../deploy/dev/seccomp-dev.json"` succeeds.
- [ ] Add `@test "a missing seccomp profile fails without starting a container"`: run a copy of gate-container.sh from a temp directory that has no `gate-seccomp.json`; exit 125, stderr names the profile, and the engine stub recorded no `run`.
- [ ] Run `bats tests/arb/gate-container.bats` and confirm both new tests fail.
- [ ] Copy `deploy/dev/seccomp-dev.json` to `scripts/arb/lib/gate-seccomp.json` byte for byte (`cp`, never retyped), and make gate-container.sh pass the profile per the contract, checking it is a readable regular file first.
- [ ] Update the header comments of gates.sh and gate-container.sh and `scripts/arb/README.md` for the two limits and the profile.
- [ ] Run `shellcheck -x scripts/arb/lib/gates.sh scripts/arb/lib/gate-container.sh`; it is clean.
- [ ] Run `make test-arb`; all pass.
