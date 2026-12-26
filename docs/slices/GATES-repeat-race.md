---
slice: gates-repeat-race
title: Run test-defect repeats under the race detector by opt-in
root_test: tests/arb/gates.bats:repeat proves a race-only test defect at base and head
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/slice-check.sh, scripts/arb/lib/gates.sh, tests/arb/slice-check.bats, tests/arb/gates.bats, scripts/arb/README.md, docs/slices/GATES-repeat-race.md]
depends_on: [gates-race-limit-and-seccomp]
produces: []
consumes: []
---

# Run test-defect repeats under the race detector

Decision 0172 extends decision 0066. ARB-fix runs one approved Go root test
20 times at the base and 20 times at the fixed head. The base must fail at
least once and the head must pass every repeat. Today `--repeat` runs
without `-race`, even when the race gate reruns the same root in isolation
with it. Two runs on 2026-12-23 returned `not_reproduced` for a root that
failed alone under `-race` on the same base.

Start the implementation on a base containing PR #316, as decision 0172
requires. The race limit from `gates-race-limit-and-seccomp` is already on
the planning base and `go_test` selects it from the actual arguments.
Decisions 0096, 0116 and 0120 keep the outer gate on the trusted library and
have the wiring gate run the slice's Bats root against the proposed script.
Use the two updated library scripts together in the usual post-merge sync
before starting a plan that opts into race repeats.

## Contract

- `slice-check.sh` accepts one top-level `race` declaration in the raw
  front matter, with the bare literal `true` or `false`, alongside a valid
  `test_defect: true`. Use the same horizontal whitespace convention as
  `test_defect`. Invalid values and duplicate declarations reject with a
  rule 1 violation naming `race` and its bare boolean requirement. Either
  literal without a valid `test_defect: true` rejects with a rule 1
  violation naming that prerequisite. The checker's stdout and the trusted
  JSON record both carry a JSON boolean `race`, defaulting to `false`.
- `gates.sh --repeat` takes the mode from the JSON record loaded by
  `arb_load_plan`. JSON `true` adds one literal `-race` to every invocation
  through `go_test`, which supplies the single `ARB_RACE_TEST_TIMEOUT`.
  The slice object on stdin supplies the approved plan SHA. Its `race`
  value, other stdin values and work-tree files have no authority over
  the mode. Both repeat nodes already call this entry point with the same
  approval, once at base and once at head.
- Opted-in `repeat.json` and its identical stdout carry `"race": true`.
  With `race: false` or a legacy record lacking the key, keep the original
  command, ordinary timeout and byte-for-byte stdout and evidence format.
  A new approval with the front-matter field absent records `false` and
  takes that same path. Keep the repeat count, uncached exact-name filter,
  fresh snapshots, semaphore, evidence lock, classifications and atomic
  evidence write. Limit the gate edit to repeat mode and its documentation.

`repro-check.sh` needs no change. Its `repeat_evidence` reads the file from
the trusted root, checks the run, base, head, runner, plan SHA and root test,
and verifies that all 20 runs completed and the counts agree. `gates.sh`
is the trusted writer and chooses the command and the evidence field from
the same loaded approval for that SHA. The frozen plan bytes include the
opt-in, so an old result for a plan without the field cannot match an
opted-in approval. With the paired scripts deployed, there is no alternate
writer that can produce a different mode for that approval. The extra
field is accepted by the existing red, kept and finalize checks. The root
test exercises red and kept with the actual repeat evidence.

## Task 1. Validate and record the race field

- [x] Add failing Bats tests in `tests/arb/slice-check.bats` using `defect_base`, `DEFECT_FM`, `write_plan`, `check` and the record named by stdout's `plan_sha256`.
  - `race literals are recorded as booleans` checks a passing defect plan
    for each literal, with a tab after the colon in one case. Assert the
    matching JSON boolean in stdout and the record, and that the bound
    `test_file` is still correct. This catches hardcoding either boolean,
    dropping the field from either output, or serializing it as a string.
  - `race defaults to false when absent from front matter` checks both an
    ordinary plan and a defect plan, with a standalone `race: true` in the
    body of one. Require a pass and JSON `false` in stdout and the record
    for both. This catches a changed default and reading past the closing
    front-matter delimiter.
  - `race rejects values other than one bare boolean` checks a valid
    defect plan with each of `yes`, `TRUE`, `0`, `null`, `"true"`,
    `'false'`, `[true]`, an empty value, a block list holding `true`,
    `truet`, `false false`, and duplicate `race` lines, including equal
    literals. For each, require exit 0 with verdict `reject`, the named
    rule 1 violation and a rejected record. The cases catch removing the
    value check, trusting `fm_json` after it unquotes a value, treating
    non-scalars as absent or reducing them to scalars, accepting a partial
    match and dropping the single-declaration guard.
  - `race requires a valid test defect declaration` supplies each valid
    race literal to an ordinary plan, then to a plan with quoted
    `test_defect: "true"`. Require a reject and the rule 1 violation that
    names the prerequisite, even when another violation is also present.
    This catches dropping the prerequisite, applying it only for `true`,
    or testing mere presence or an unquoted parse of `test_defect`.
- [x] Run `bats --tap --filter '^race ' tests/arb/slice-check.bats` before changing `slice-check.sh`. Observe the failures for the missing field and the missing race violations.
- [x] Validate the field from the one private plan copy in `slice-check.sh`, following the existing raw `test_defect` check because `fm_json` strips quotes and flattens lists. Use the validated `TEST_DEFECT` flag for the prerequisite. Carry the boolean into the existing stdout object with `--argjson` so the existing publication path writes it to the trusted record too. Describe the field in the script's header.
- [x] Run the focused tests green. Apply the mutations named above one at a time, run the corresponding test and observe its failure, then restore the implementation. Run `bats tests/arb/slice-check.bats` after restoring it.

## Task 2. Repeat the approved Go root with the selected timeout

- [x] Add the failing root test tests/arb/gates.bats:repeat proves a race-only test defect at base and head
  Use the suite's Git and repeat fixtures. Write a valid test-defect plan
  with `race: true` for the fixture Go root and run the real
  `scripts/arb/lib/slice-check.sh` against it. Use its returned approval
  in the gate input. Keep that approval for both invocations, without
  calling a fixture helper that would replace the resulting record.
  Supply conflicting `race: false` at the top level of stdin and under
  the slice key. In one plain `@test` block invoke
  `run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --repeat`
  directly with the fixture JSON on stdin, first with HEAD at base and
  then after committing only a change to the bound test file. Close the
  block with `}` at column zero.

  Set `ARB_GO_TEST_TIMEOUT=11m` and `ARB_RACE_TEST_TIMEOUT=7m`. A stub
  `go` logs argument boundaries and emits a complete named root failure
  and matching package failure with exit 1 only when the invocation has
  `-race` and the snapshot contains the base version of the test file.
  It emits a matching complete pass otherwise. Require exactly 20 `go
  test` calls for each HEAD, all with exactly one `-race`, one `-timeout
  7m`, `-json`, `-count=1`, the existing anchored `-run` filter and one
  literal package. Check that both trusted records carry `race: true`
  as a boolean, identify the same plan and the correct commits, show 20
  complete runs, and match stdout. Assert the base has failures and the
  head has 20 passes. Run the real `repro-check.sh red` after the base
  run and pass its output as the red node's result to `repro-check.sh
  kept` after the head run. Require `red` and `kept` respectively. This
  catches omitting the flag, applying it to only some repeats or to only
  one commit, using the ordinary timeout or adding a second timeout,
  sourcing the opt-in from stdin, and omitting or stringifying the race
  marker in evidence.
- [x] Add the failing test `repeat uses only the approved race field` in `tests/arb/gates.bats`.
  Use the repeat approval fixture to vary the trusted JSON field through
  `false`, absent, and `true`. Keep an opposing value in the committed
  work-tree plan and the plan copy used by the fixture, and supply
  opposing values at the top level of stdin and under the slice key.
  Use fresh logs for each run. For the first two cases, require all 20 Go
  commands to match the original argument list with the one ordinary
  `-timeout 11m`, and compare the stdout and `repeat.json` bytes to the
  existing JSON layout and field order with the fixture's dynamic values
  filled in. Both cases must omit `race` from the evidence bytes. For the
  `true` case require all 20 invocations to use `-race` and `-timeout 7m`
  and both outputs to report JSON `true`. This catches accepting an
  override from either stdin location, the work tree or the plan copy,
  enabling race unconditionally or by key presence, and adding a false
  field to legacy evidence.
- [x] Run the root alone with `bats --tap --filter '^repeat proves a race-only test defect at base and head$' tests/arb/gates.bats` and run the approval-source test alone. Observe the failures before editing `gates.sh`.
- [x] In the repeat branch after the existing approved-test-defect checks, select the optional flag with a JSON boolean comparison against the loaded `plan.json`. Pass it as a literal argument only when enabled, and keep the existing `go_test` call path and timeout helper. Record the same selection in the repeat JSON as described above. Update the repeat header and add a short test-defect paragraph to `scripts/arb/README.md` covering the opt-in, two 20-run proofs, one-test-file rule and the timeout. The planning base has no existing test-defect paragraph there.
- [x] Run the two new tests green. Apply the named repeat mutations one at a time, including reads from each untrusted source and presence-based selection, an incorrect timeout, and unconditional race output. Observe the corresponding test fail for each mutation and restore the code before continuing.
- [x] Run the root alone again and require exactly one passing TAP result. Run `bats tests/arb/gates.bats tests/arb/slice-check.bats tests/arb/repro-check.bats` and `make test-arb`. Run `shellcheck -x` on the two changed shell scripts with both the CI 0.9 and 0.11 toolchains and keep the scripts POSIX `sh`. For a function reached only through an EXIT trap, the existing narrow `SC2317,SC2329` pattern covers the two analyzer versions where needed. Record baseline failures with a `NOTE:` line and restore all mutations before the slice gates.
