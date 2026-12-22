---
slice: gates-red-runs-named-test
title: Run only the named Go root tests for ARB-fix red
root_test: tests/arb/gates.bats:red runs only the approved Go root on the reproducing head
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, scripts/arb/README.md, tests/arb/gates.bats, docs/slices/GATES-red-runs-named-test.md]
depends_on: [gates-race-limit-and-seccomp]
produces: []
consumes: []
---

# Run the named Go root for ARB-fix red

ARB-fix builds and runs the full Go suite on the doer's reproducing commit.
Its red check consumes the gate summary for that commit. The proof needs the
module build and the approved root's own new failure. Run only the named
root for that proof and use the existing full gates to judge the fix.

Start after `gates-race-limit-and-seccomp` lands and its container profile is
available to the trusted outer gate, as in that slice's rollout. Use the
normal Go timeout and the existing runner and semaphore. Under decisions
0096, 0116 and 0120, the outer gate comes from the trusted library and the
slice's Bats root drives the proposed script. The root runs on its own as
well as in the scripts suite. Under 0143, any failure in the changed
`tests/arb/gates.bats` suite fails the scripts gate.

## Contract

- `gates.sh --init-key <key> --slice-key <key> --red-root` opts into the red
  selection. It selects build and go-tests and uses the normal check-mode
  readiness checks and partial summary. The existing `--only build,go-tests`
  invocation still runs the ordinary suite. `--red-root` is exclusive with
  an explicit gate list, baseline and judge recording, and `--repeat`.
- The init record pins the clean reproducing HEAD and its merge-base. The
  pass record loaded by `arb_load_plan` determines the root names and
  package directories. Stdin and the work tree cannot override them. A Go
  red invocation requires an approved ordinary plan. If it names more
  than one Go root, run each distinct package/name pair alone. The existing
  red check requires every root to fail. Keep the module build
  (`go build ./...` and the existing touched-package vet).
- Run `go test -json -count=1` under the ordinary Go timeout, using a
  whole-name, RE2-escaped and anchored `-run` expression and one literal
  package. The host judges the ordered event stream for that invocation.
  Red evidence requires exactly one start of the expected top-level test
  in the expected package, its own terminal fail, the package's final
  fail, and a matching Go test exit status. Descendant subtests may run.
  A passing, skipped, absent or unstarted root, an extra top-level test, a
  package build failure, or incomplete or inconsistent evidence cannot
  supply a root failure to red-check. Decision 0034 leaves deliberate
  fabrication of test events to the tamper gate and cross-family judge.
- Keep the meaning of a new failure. Compare the selected results against
  the applicable trusted base baseline. On a missing baseline, measure
  only the selected roots on fresh base snapshots as the comparison,
  without publishing a full-suite baseline. The base observation cannot
  supply a red failure. Apply decision 0063's existing isolation policy to
  eligible failures of the selected tests. Each repeat of a selected test
  is still a fresh, uncached, exact-name run.
- Keep the normal stdout and trusted per-head `summary.json` shape,
  including `partial`, commit and run identity, `gates.build`,
  `gates["go-tests"]` and `new_failures`. Only validated new failures from
  the reproducing HEAD may put the exact `<package> <root>` string in
  `new_failures`. A successful scoped check is partial. The unchanged
  `repro-check.sh red` still requires a passing build, the named new
  failure, the source definition and a test-only diff. The existing
  full fix gates and `repro-check.sh kept` still require the root to pass
  with the reproducing test files preserved.
- For an approved decision-0120 Bats root, use the existing red selection
  as-is. On the planning base, the scripts gate runs whole Bats suites.
  The exact-title Bats run belongs to the wiring gate. Neither
  `scripts` nor `wiring` is selected by today's red invocation, so a Bats
  plan does not gain a red-proof lane. Decision 0066 plans continue to
  use `--repeat` and `repeat.json` at the base and at the fixed head.

## Task 1. Build and run the approved Go root on the reproducing commit

- [ ] Add the failing root test tests/arb/gates.bats:red runs only the approved Go root on the reproducing head
  Use the existing Git and trusted approval fixtures. Start with a valid
  baseline without the proposed root. Commit a test-only change adding a
  failing root and a similarly named neighbour in the same package. Include
  a second package. In the plain `@test` block invoke
  `run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh"`
  with the init and slice arguments, `--red-root`, and the fixture input
  on stdin. Close the block with `}` at column zero. Stub Go so it records
  argument boundaries, working directory and commit markers and returns a
  realistic root run and fail sequence only for the exact filtered
  invocation. Require the module build and touched-package vet, exactly
  one result-bearing Go test call, `-count=1`, the ordinary timeout, and
  the anchored filter on the approved package. Verify that both build
  and test used the reproducing snapshot, that no suite was invoked,
  and that stdout equals the trusted HEAD summary. Require
  `partial: true`, build pass, go-tests fail and the exact expected root
  in `new_failures`. Pass that summary through the existing
  `repro-check.sh red` entry point with the same fixture input and assert
  `red` for the reproducing commit.
- [ ] Run the root by itself and observe the missing red entry point.
- [ ] Wire the explicit selection into check mode after existing trust
  and base checks. Keep ordinary build and summary paths. Bypass the
  whole-module package enumeration and Go suite for Go red. Resolve
  expected Go package identity from the pinned module and recorded
  directory, with literal package selection and quoted arguments. Use a
  fresh test snapshot separate from the build gate's snapshot. Capture Go
  output via the host. Use the normal evidence
  lock and summary publication, and release the semaphore on every
  completed attempt. Exit through the existing summary flow so a
  legitimate failing test reaches red-check.
- [ ] Run `bats --tap --filter '^red runs only the approved Go root on the reproducing head$' tests/arb/gates.bats`.
  Require exactly one passing TAP result.

## Task 2. Reject evidence that did not come from one completed root

- [ ] Add failing tests in `tests/arb/gates.bats` titled
  `red counts only the named root that actually ran` and
  `red refuses unapproved root selection`. For the first, retain a
  positive control whose root fails after a child assertion. Vary the
  runner transcript and exit status independently for a zero match, a
  result without a run, duplicate runs or terminal events, a prefix or
  sibling top-level test, a wrong-package event, a skip, a root pass
  followed by a package failure, an unfinished root or child, malformed
  JSON, inconsistent exit status and a package build failure. Exercise
  Go's structured build-failure events and package failure carrying
  `FailedBuild`. Require
  a build-pass summary with no named root failure and have the real red
  checker reject it. Also make `go build ./...` fail with an otherwise
  valid root failure and require red-check to reject it. For the second,
  check dirty HEAD and a moved merge-base, a missing, mismatched or
  rejected approval, and unsafe root arguments such as a package pattern
  or a root name containing a slash or regexp operator. Assert diagnostic
  refusals before branch execution. Include a valid approval with
  conflicting root data in the work tree and stdin and assert the
  selected invocation still uses the approved root.
- [ ] Add `red checks each approved Go root in isolation`. Cover two
  ordinary Go roots, including a repeated name in separate packages.
  Require one exact command per pair, both from HEAD, and a red verdict
  only when both fail. Have the first runner invocation write a marker
  into its snapshot and require the next snapshot to start clean. A
  test fixture can model the container with the existing test-only
  runner. Assert neither approval nor evidence paths are within its
  mounted root and neither the evidence lock nor the semaphore lock
  is inherited.
- [ ] Run these tests before adding the missing guards. Validate all roots
  before execution, using slice-check's Go-name and directory rules and
  ensuring selection resolves to a single package of the pinned module.
  Invoke each approved package/name pair separately through the runner
  and pass the escaped filter as one argument. Reuse `rerun_evidence`'s
  ordered event checks as appropriate. Its existing acceptance of a
  result without a recorded run must not carry into red. Require the
  run event before the result, one terminal package event, matching root
  and package status and a normal Go test failure exit. Reject
  build-failure events and build-failure metadata before projecting
  results. Keep logs as diagnostic data and construct the summary on
  the host. Keep the normal isolation and repeat callers' interpretations.
  Run the focused tests and the root again.

## Task 3. Keep the baseline comparison and flaky-result policy scoped

- [ ] Add failing tests in `tests/arb/gates.bats` titled
  `red limits a missing baseline to the named test` and
  `red keeps the new failure and isolation rules`. For the first use
  fixtures with an absent root at base, a root already failing at base,
  and a broken base invocation. In each case distinguish HEAD from base
  by snapshot content. Require no whole-suite test, no shared baseline
  write, and the actual red check to accept only a validated new HEAD
  failure. Include a base package absent from the tree. For the second,
  exercise a recorded baseline with the root already failing, passing
  and absent. A complete passing isolation rerun clears a baseline-pass
  failure and makes it flaky. Three failing reruns preserve it. A
  malformed or mismatched trusted baseline never authorizes red. Count
  the selected invocations and check that any re-run is still exact,
  fresh, under the semaphore and uncached.
- [ ] Run the focused tests and observe the cases that fail before the
  comparison and rerun paths are complete. Reuse the baseline checks and
  new-failure policy in gates.sh. If the baseline is missing, keep the
  selected base comparison private to this invocation. Establish an
  absent base package from the pinned tree. For an existing base package,
  accept absence from a completed, successful zero-match run, including
  the normal report of a package with no tests. A failed command or
  truncated transcript cannot establish absence.
  Neither an incomplete base comparison nor a branch-writable record
  can stand in for baseline data. Never read prior gate logs as results
  or write selected results into the shared full-suite baseline.
- [ ] Apply the existing 0063 eligibility and attempt limits to the
  validated HEAD results from the selected roots. Use the exact-run
  validation for these reruns before letting a pass clear a failure.
  Keep unrelated test results out of the narrowed summary and preserve
  the existing baseline and isolation paths for normal gates. Run the
  focused tests, the root and the existing isolation cases.

## Task 4. Check the existing callers and document the new invocation

- [ ] Add the failing compatibility test `red keeps the legacy gate path for Bats roots`
  in `tests/arb/gates.bats`. With an approved Bats-root fixture, compare
  the invoked commands and gate statuses for `--red-root` with the
  existing `--only build,go-tests` invocation. Require the ordinary Go
  suite and verify neither invocation starts Bats. Exercise a separate
  `--only scripts` run to show it still runs the entire Bats suite.
- [ ] Add `red selection cannot replace repeat for test defects` in the
  same suite. With the existing test-defect fixture, assert that
  `--red-root` refuses the record before launching Go. For ordinary
  approved Go input, assert that combining the new flag with an
  explicit gate list or another mode is a bad invocation. Check the
  specific refusal rather than accepting an unknown-flag error.
- [ ] Run the new tests and see the missing Bats dispatch and mode
  exclusions. Complete the fallback through the ordinary gate path and
  enforce the exclusions. Exercise the existing `--repeat` path with
  twenty runs on each fixture head and
  unchanged repeat evidence, the existing `repro-check.bats` suite and
  the ordinary `--only build,go-tests` path with a Go-root plan.
- [ ] Document the invocation, evidence and fallback in the header of
  `gates.sh` and in `scripts/arb/README.md`. Run the root alone, then
  `make test-arb`. Use the trusted outer gate for the slice's usual
  checks. Record a failure also present on the baseline with
  a `NOTE:` line and keep the suite and its test limits intact.

NOTE: After merge and the trusted-library sync, the orchestrator changes only the live ARB-fix gates-red arguments to `--init-key init --slice-key slice --red-root`, replacing `--only build,go-tests` there. Keep the existing routing, including repeat-base and repeat-head. The workflow export and generated samples are outside this slice.
