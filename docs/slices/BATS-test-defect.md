---
slice: bats-test-defect
title: Prove Bats test defects with the test-defect path
root_test: tests/arb/repro-check.bats:bats defect is reproduced and kept
entry_point: scripts/arb/lib/repro-check.sh
scope_paths:
  - docs/slices/BATS-test-defect.md
  - scripts/arb/lib/slice-check.sh
  - scripts/arb/lib/trust.sh
  - scripts/arb/lib/gates.sh
  - scripts/arb/lib/repro-check.sh
  - scripts/arb/lib/finalize-pr.sh
  - scripts/arb/lib/preamble.md
  - samples/_lib/arb/finalize-pr.sh
  - samples/_lib/arb/gates.sh
  - samples/_lib/arb/preamble.md
  - samples/_lib/arb/repro-check.sh
  - samples/_lib/arb/slice-check.sh
  - samples/_lib/arb/trust.sh
  - scripts/arb/README.md
  - tests/arb/slice-check.bats
  - tests/arb/gates.bats
  - tests/arb/repro-check.bats
  - tests/arb/tamper-gate.bats
  - tests/arb/finalize-pr.bats
  - tests/arb/preamble.bats
depends_on: []
produces: []
consumes: []
---

# Bats test-defect mode

Target `main`, tier R2 (tooling and tests, no R3 areas). Implement item 1 of
[decision 0203](../decisions/0203-bats-test-defects-and-a-120-minute-race-limit.md),
extending decisions 0066 and 0172. The repeat-race slice is already merged
on this base. Decisions 0096, 0116 and 0120 apply to this ordinary ARB-slice:
the outer gates use the trusted library, and the slice's Bats root executes
the proposed repository script. Sync the library as a unit after merge,
before starting a Bats test-defect fix.

## Contract

- A `test_defect: true` plan can bind exactly one existing root in
  `tests/arb/<file>.bats:<exact plain title>`. The existing Bats path
  entry-point, scope, title and real-step rules apply. A sample suite remains
  eligible for ordinary Bats slices only. Epic plans and ordinary ARB-fix
  reproductions retain their existing root rules. The slice-check record
  keeps the ordinary Bats root object `{dir, name, kind: "bats"}` with `dir`
  equal to the suite path. `test_file` equals that path, bound at the trusted
  base. The base suite must be a regular file containing exactly one
  `@test` declaration with the exact title. Count declarations even with
  different spacing, ignoring comments and comparing the whole title
  literally. Binding does not validate the test body. At the fixed head,
  the existing plain-block validation still applies. `race` is a Go-only
  declaration: reject either explicit boolean for a Bats test-defect plan.
  With no declaration the record still has `race: false`.
- The existing ARB-fix repeat-base and repeat-head nodes already invoke
  `gates.sh --repeat`; they need no manifest change. Dispatch on the approved
  root kind. Repeat mode runs the one Bats test on HEAD 20 times through the
  gate runner, each in a fresh snapshot with a semaphore slot. Force TAP
  and pass one literally escaped, anchored name filter to Bats (`-f` or
  `--filter`). Only a completed result of the selected test counts. A Bats
  run with a single matching `ok` and exit 0 passes; a single matching
  `not ok` and exit 1 fails (normal Bats failure diagnostic lines allowed).
  A skip, no result, extra result, wrong title, missing or inconsistent TAP
  plan, malformed/truncated output or runner failure is incomplete. Keep
  stdout and `repeat.json` identical, with exactly the existing fields,
  including `root: {dir, name}` (no `kind` or `race` in Bats evidence).
- Red and kept retain the same trusted evidence and reason checks from
  0066. At base all 20 runs must be complete with at least one failure; at
  head all 20 must pass. Kept checks that the Bats root is a valid plain
  block in the bound regular file at HEAD before inspecting repeat evidence,
  using the same full block validation as the wiring gate. A missing,
  renamed or duplicate declaration or invalid block has reason
  `root_test_not_defined`.
  Red and kept record the same shapes and locations as Go. The existing
  exact-one-file scope in tamper-gate and kept applies to the Bats file,
  including every outgoing commit (also edits later reverted). Finalize
  still needs the trusted red and kept records, the approved head, fresh
  full gates and review, and matching 20-of-20 repeat evidence.
- Preserve Go plan approvals, `-race` opt-in, both timeouts, all repeat
  counts and classifications, evidence bytes and trust boundaries. This
  slice leaves the race limit (0203 item 2), the known flaky test fixes and
  the unimplemented forcing-test form of record 0103 for their own work.

## Task 1: Bind a Bats test-defect root at the base

- [x] In `tests/arb/slice-check.bats`, write failing test `bats defect binds the base suite`. Commit a fixture script and a plain named Bats block that runs it into the fixture base before writing the plan. Check with the real slice-check script and require `pass`, `test_defect: true`, `test_file` equal to the suite, exactly one Bats root object with its exact title and `kind`, path entry kind, and `race: false` in stdout and the trusted record. Change the suite in the work tree (including a different committed HEAD) after setting the base and require the binding still comes from the base. Exercise a base without a Go module as well.
- [x] Add `bats defect binds a declaration with complex body` with a single plain declaration of the root title at base and an embedded Python heredoc containing a call such as `log.flush()` in its body. Require a passing approval with the exact bound suite in stdout and the trusted record. This reproduces the binding problem for the curl test named in decision 0203 and catches using the full wiring validator at the base. In a separate fixture variant with a simple root body, include a distinct second test whose title extends the root title and require the same pass to catch matching by title substring.
- [x] Add `bats defect rejects missing and duplicate base tests`, varying the valid fixture to have no suite at base, a directory or symlink in place of the suite (give the symlink blob valid declaration text so the regular-file guard matters), no exact title at base (including a matching declaration only in a comment, a longer title containing the root title, or an exact declaration only at HEAD), two matching `@test` declarations, and a second matching declaration with different spacing. Require a rule 1 violation for the missing or ambiguous base definition, not the old blanket rejection. Retain the existing test `0120: a test_defect plan cannot name a bats root test` under its exact title as a missing-base-definition regression, checking the new reason and commenting that 0203 replaces the blanket rejection. Keep the other existing 0120 tests intact.
- [x] Add `bats defect rejects race and multiple roots` with a valid base definition and plan, changing only the raw front matter for each case: `race: true`, `race: false`, two Bats roots, and a mixed Go and Bats list. Assert each rejects for the relevant rule 1 violation. Add `bats defect retains path and scope rules` covering a Name entry point, an entry path or suite outside scope, a root missing from the real steps, and a sample `_test.bats` root (with a valid definition and scope). Check the specific violations; keep ordinary sample-root acceptance covered by the existing suite.
- [x] Run the new tests alone before implementation; observe both valid bindings fail and the rejection tests fail on their expected reasons. Implement a declaration-only base scan in slice-check: check the exact suite path is a regular Git blob (mode 100644 or 100755) at the trusted base, then require exactly one `@test` declaration of the literal exact title in that blob. Count matching declarations with alternate spacing too; exclude comments and partial title matches. Do not inspect the body for wiring, braces, function-shaped text or other plain-block conditions. Read only trusted Git objects, never execute the suite to bind it. A missing or ambiguous declaration is a rule 1 rejection. For the head check in Task 3 move the existing full `bats_root_block` validator from gates.sh into the already sourced `trust.sh`, taking the commit SHA, suite path and title explicitly instead of relying on `H`. Preserve its plain title, duplicate/alternate definition, control byte, closing brace and function guards and its body output for the wiring caller. The existing wiring tests cover the moved helper; kept will use it through its actual entry point.
- [x] In slice-check enforce the existing exactly-one-root rule before dispatching by the validated root kind. For Bats require the `tests/arb/` form above and a successful base binding, and set `TEST_FILE` to the suite path. Preserve the Go module/direct-package binding branch verbatim in behavior. Reject the raw `race` declaration for Bats, retaining the existing Go value validation/default and the existing entry/scope/step checks for all roots. Update the checker comments to describe the Bats form. Leave approved record shapes unchanged.
- [x] Run `bats tests/arb/slice-check.bats` and the existing 0120 wiring tests in `tests/arb/gates.bats`. Mutate the binding to read HEAD, accept a non-regular suite or zero or two declarations, count a comment as a declaration, match a title substring, miss a differently spaced duplicate, or use the full wiring validator at the base. Also mutate it to allow an explicit Bats race field, allow multiple roots, allow a sample suite or bypass the scope/entry/step checks one at a time. The corresponding test must fail for each mutation. Restore the code and rerun green before moving on.

## Task 2: Run Bats repeats through the existing test gate

- [x] In `tests/arb/gates.bats` write failing `bats repeat runs one selected test` with a Bats-approved plan record and a fixture suite, including a longer title sharing the root title. Use the isolated test runner/stubs to capture each argv element and the suite in its snapshot. Require exactly 20 calls through the runner to `bats --tap` with an anchored filter of the exact title and the single suite file, and no Go call. Use deterministic numbered TAP runs (18 passes and two explicit failures with Bats diagnostic lines). Assert `repeat.json` equals stdout, bound SHA/base/run/plan/runner/root, counts 20/20/18/2/0, and the same key set as non-race Go repeats. Preseed check-mode evidence and require it byte-identical after repeat, with no new persistent run logs. The fixture may use an approved-record stub to exercise repeat selection independently of the wiring scan. Carry the existing escaping for literal printable titles from the wiring filter to repeat mode.
- [x] Add `bats repeat needs one complete result` with a numbered runner fixture that independently emits a skipped root, no matches, a wrong name, two results, missing plan, duplicate plan, a truncated run, a passing line with nonzero exit, a failing line with zero exit, and an unavailable runner even if output resembles TAP. Check that only normal complete pass/fail runs are counted as such, and the exact incomplete count. Add `bats repeat uses the approved kind` with a Bats approved root and conflicting stdin root/race values; require the Bats invocation and no `race` evidence field. Include a Go record with a package directory ending in `.bats` to pin kind-based dispatch. Existing Go-repeat tests cover Go approvals with no kind and the race flag. Add `bats repeat refuses race and missing semaphore` exercising a Bats record with JSON `race: true` (refused before a run), a missing semaphore limit despite a positive stdin value, and a Bats record with a valid limit but an unusable semaphore directory (20 incomplete, no Bats call). These tests assert the relevant refusal/count, not a failure caused by invoking Go.
- [x] Run the new tests and observe red. In the repeat branch of gates.sh, read the kind only from the loaded plan, defaulting to the legacy Go form. Only Go reads the module path and builds the package. For Bats, reject `race: true`, compute the same escaped anchored filter as the wiring gate, and execute Bats through `run_in` from the snapshot root. Reuse the existing repeat loop, snapshot, semaphore acquisition/release and wait accounting for both kinds. Classify the Bats TAP and exit status per the contract: one `1..1` plan and one exact result line, no other TAP results, skip directives, bailouts or non-diagnostic extra lines. Keep the stdout log separate from stderr, keep diagnostics temporary, and preserve the same atomic `repeat.json` write, refusal behavior and check-mode evidence. Update the header's classifications for Bats. Continue to call `go_test` and `rerun_evidence` for Go without changing their behavior.
- [x] Run the new tests green and `bats tests/arb/gates.bats`. Disable each new selection or classification guard in turn: use an unanchored/wrong filter, select from stdin, infer kind from the path, permit Bats race, report skip/empty/extra or wrong-title output as completed, ignore exit status, or count a runner failure. Check the appropriate test fails, restore all mutations and rerun. The end-to-end test in Task 3 also pins the semaphore and clean-snapshot behavior for real nested Bats invocations.

## Task 3: Judge the actual base and head and enforce the bound file

- [x] Write the failing root `tests/arb/repro-check.bats:bats defect is reproduced and kept`. Use the existing local Git fixture and trusted-root helpers. Commit a fixture entry script and a suite `tests/arb/fixture.bats` to the base; its named plain test runs the entry script and fails on deterministic attempts 3 and 7, passes otherwise. Keep a distinct second test to detect executing the whole suite. Approve an actual test-defect plan with the repository's slice-check.sh and consume its `plan_sha256`. Run the repository's gates.sh `--repeat` on the base. Use the existing `ARB_TEST_MODE=1` custom runner seam, executing real Bats in the supplied snapshot/cwd (no server, Docker or network in the test); use a test-local counter outside the snapshot to select the attempts without sleeps or randomness. Capture the actual filtered invocations, verify a snapshot marker from the previous run is absent and that `ARB_TEST_SEM_LIMIT=1` has its slot locked during each runner call, and record any failed runner assertion so it fails the outer test. Preserve a usable real Bats PATH/environment for the nested invocation despite the suite's isolated PATH. Assert precisely 20 actual invocations, 18 passed, two failed, zero incomplete, and exact root/plan/base/runner binding in the written evidence. Then in the root body directly `run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/repro-check.sh" --init-key init --slice-key slice red` with the trusted snapshot as stdin. Require red and its trusted record for BASE. Commit a fix only to the fixture suite that removes the intermittent failure and still tests the entry script. Run repeat at head, require 20 actual invocations and 20 passes with zero failures or incompletes, and directly invoke that same repository path in the root body for `kept` with `--red-key repro`, passing the real red output. Require `kept`, no touched paths or reasons, and the trusted kept record for HEAD including run/base/plan binding. No hand-written approval or repeat/red/kept evidence in this root; it drives the three actual scripts. Put complex fixture setup and assertions in helpers so the root remains a single plain wiring-compatible block, with the literal entry path in the executable body.
- [x] In the same suite add `bats defect kept needs the original root` with valid base approval, red record and head evidence fixtures: rename/delete the root, replace the suite with a symlink whose blob contains the valid block, add a second matching declaration in the bound Bats file, or leave exactly one declaration but give its body function-shaped text that fails the full wiring block check. Check `not_kept` with `root_test_not_defined` before repeat evidence is needed. Include a positive case with the original definition and complete green evidence to distinguish a real definition check from the old Go-only grep. Add `bats defect keeps only its suite` checking the positive bound edit then a sibling Bats file or production script edit inside the plan scope, including an otherwise-green head with the extra edit committed and reverted. In each negative case require `not_kept`, `outside_test_file` and the correct touched path, with no trusted kept record. Use the same trusted fixture helpers to check 20 passing base runs give `not_reproduced`, a failed head repeat gives `repeat_not_green`, mismatched root or incomplete evidence is refused, and unchanged bound file gives `test_file_unchanged`.
- [x] In `tests/arb/tamper-gate.bats` add `bats defect scope is exactly the bound file` with a realistic Bats record and a broad declared scope covering both tests and the entry script. A test-body-only edit of the bound file has no out-of-scope finding; add a sibling suite or edit the script and require forced `out_of_scope` naming that path, including for an edit committed and reverted, and for a path beneath the suite name. This is a regression test of the already file-type-independent `test_file` exact scope and history check in tamper-gate.sh, so it should already pass. Retain every existing tamper finding and authorization rule; no tamper-gate production code change is needed.
- [x] Run the root alone before changing repro-check; observe kept fail at the Go-only definition check. Run the new negative and tamper tests and observe their expected red/green cases. Update repro-check's test-defect kept definition check to require a regular file and use the same trusted Bats block validator at HEAD, bound to `TFILE`, only for `kind: "bats"`; keep the Go `func` check and ordinary reproduction modes intact. Match the repeat evidence's existing `{dir, name}` object and keep red/kept structural and evidence checks, order, JSON fields, verdicts and records unchanged. Update its header as appropriate.
- [x] Run the root alone with `bats --tap --filter '^bats defect is reproduced and kept$' tests/arb/repro-check.bats` and require exactly one passing TAP result, then run both full suites. Mutate the Bats head block check to accept non-regular suites or missing/duplicate roots or use only the base declaration count, the outside-file comparison to use broad scope or ignore reverted changes, and the repeat-evidence/red/kept guards to accept insufficient counts or a mismatched root. Mutate the tamper exact path and outgoing-history scope checks in turn. Require the respective tests fail (existing Go cases remain as corroborating guards); restore code after each mutation and rerun green. The functional root and gate tests must also fail if the actual runner, fresh snapshot or semaphore is bypassed.

## Task 4: Finalize Bats defect evidence

- [x] In `tests/arb/finalize-pr.bats` write failing `bats defect with green repeats publishes` following `defect_plan`, with an actual Bats suite change in the local bare-origin fixture and a trusted approved Bats record including `kind: "bats"`, `test_file`, path entry and scope. Use the existing evidence fixture with scripts run and passed (the diff includes a Bats file), the bound red and kept records and `repeat.json` with exactly `{dir, name}` as its root. Call the real finalize-pr with `--head` and the stub gh; assert status 0 and the fixture remote branch at that exact commit.
- [x] Add `bats defect finalize refuses mismatched evidence` with an otherwise valid Bats fixture, varying repeat name/path, run/base/head/plan/runner, counts, or red/kept record, and omitting `--head`. Require refusal before push or gh, including when a second file is edited and the otherwise-valid evidence is bound to that new head. Ensure each negative reaches its intended guard by checking the diagnostic and by first establishing the positive case in the same fixture shape. Run the tests before editing and observe the valid case fail on the repeat-root comparison.
- [x] In finalize-pr use the Bats approved root's `{dir, name}` projection when comparing to `repeat.json` (the approval has `kind`, the repeat object does not). Keep exact root equality, runner equality, all count checks and bound-file/net-diff, red/kept, full-gate and review checks. Preserve the Go comparison and finalize behavior. Document both test-defect root forms and their common repeat evidence in the header. Run `bats tests/arb/finalize-pr.bats`; temporarily drop each relevant evidence or exact-file condition and observe its negative fail, then restore and rerun.

## Task 5: Align the preamble and library guide and verify

- [x] Write failing `bats defect plans are documented` in `tests/arb/preamble.bats`, reading the actual preamble and library README. Check for the one-root Go or `tests/arb/<file>.bats:<exact title>` test-defect form, the bound-file restriction, Go-only race declaration and continued Go-only epic rule. Ensure the former combined Go-only test-defect restriction is gone. Run it red against the existing files.
- [x] Update scripts/arb/lib/preamble.md and scripts/arb/README.md to describe 0203 item 1, the existing Bats entry-point/scope rules, the one bound file and two batches of 20 in the gate container under the semaphore, with race for Go only. Keep the epic and ordinary reproduction rules, trust model and other working rules. Run the preamble test green; reverting the new wording in either file must fail it, then restore the wording.
- [x] Run the root alone once more, all six touched Bats suites and `make test-arb` (full library shellcheck and Bats). The normal ARB-slice gates (including Go tests) and cross-family review must pass with the trusted gate copies per 0096. Restore all test mutations, keep the scripts POSIX sh, add no baseline entries, and record any failures also present at the base with a `NOTE:` line. The final diff must be within the declared scope and all steps ticked. The normal post-merge library sync installs the updated consumers together.

## Task 6: Regenerate the bundled library copy

- [x] With the existing failing `TestARBSamples_Root/drift` and `TestARBSamples_Root/export_preserved` CI results as red evidence, run `make arb-samples` from the repository root, as required by [record 0206](../decisions/0206-a-generated-lib-copy-takes-its-source-rating.md). Expect the generated diff to contain only the six scoped files under `samples/_lib/arb/`, each byte-identical to its source under `scripts/arb/lib/`. The generator reads `internal/arbgen/table.json` and `docs/state/orchestrator/arbitron-export/` as inputs, and neither is expected to change. If any additional paths need to change, stop and request a widened scope.
- [x] Run `go test ./samples/ -run TestARBSamples_Root` and require all subtests to pass, including `drift` and `export_preserved`. The existing drift test is the proof of this task.
- [x] Commit the six regenerated files so the sources and their copies land in the same pull request. Check that the generated diff is within the declared scope.
