---
slice: ARB-flake-evidence
title: Recent recorded gate flakes count as test-defect evidence
root_test: tests/arb/repro-check.bats:recent trusted gate flake reproduces a Go defect
entry_point: scripts/arb/lib/repro-check.sh
scope_paths:
  - docs/slices/ARB-flake-evidence.md
  - scripts/arb/lib/repro-check.sh
  - samples/_lib/arb/repro-check.sh
  - tests/arb/repro-check.bats
  - scripts/arb/README.md
  - scripts/arb/lib/preamble.md
  - samples/_lib/arb/preamble.md
depends_on: []
produces: []
consumes: []
---

# ARB-flake-evidence

Target `main`. Implement [decision 0218](../decisions/0218-a-recorded-gate-failure-counts-as-test-defect-evidence.md)
(DR-097 1A), refining [0066](../decisions/0066-arb-fix-has-a-test-defect-mode.md)
and [0203](../decisions/0203-bats-test-defects-and-a-120-minute-race-limit.md).
A Go flake that occurs under suite load can qualify for a test-defect fix
when a recent trusted gate actually recorded it as failed then passed alone,
even if all 20 base repeats pass. The round-1 clarification restricts this
alternative to Go because `gates.sh` only records Go isolation flakes.
Bats test defects retain their repeat-based reproduction rule.

The Bats test-defect, repeat-race, gate reuse and generated-copy rating
changes are already on the base. Let `risk.sh` compute the tier from scope
and diff (expected R2, zero R3 areas under decision 0206). Decisions 0096,
0116 and 0120 apply: the outer gates use the trusted target library and
the Bats root directly runs the proposed repository script.

## Base red proof

- The existing `defect-red` conditional in `samples/ARB-fix/workflow.json`
  sends test-defect plans through `repeat-base` (`gates.sh --repeat`), then
  `red-check` (`repro-check.sh red`). The repeat script emits its counts
  and exits successfully after the batch, including when all 20 pass.
  `is-red` routes a red verdict to `pre-fix`; its other port goes to
  `not-red-why`, whose `not_reproduced` reason branch reaches
  `end-not-reproduced` (sets `outcome` to `not_reproduced`). Retain this
  graph and both repeat nodes. The base batch still runs once under the
  existing gate container and semaphore rules. The alternate proof belongs
  in the test-defect red branch of `repro-check.sh` after the existing
  approved-plan, clean-HEAD, base and `repeat_evidence` checks. A complete
  valid repeat with one or more failures proves red as today. For a complete
  valid repeat with zero failures, permit red on a qualifying gate record.
  A missing, inconsistent or incomplete repeat still gets the existing
  refusal, and a HEAD past base still gets `not_at_base`. This implements
  the alternative to the base's failure requirement without changing
  scheduling, repeat counts, exit codes or workflow interfaces.
- Read only the trusted `TR` established by `trust.sh` via
  `arb_trusted_root`, and only files of the exact shape
  `<trusted root>/evidence/<run_id>/<sha>/summary.json`. Search across runs
  and commits, since a recorded failure can predate the current run and
  base. The run id and SHA must have the existing safe run-id and full
  commit-id forms used in `trust.sh` and must agree with the JSON's
  `run_id` and `head_sha`. Require a regular summary in real directories
  under the trusted evidence root, including the `evidence` directory
  itself. Exclude symlinked files and directory components, temporary
  summaries, and nonregular files. Use the existing container-runner
  requirement for gate evidence (`runner: "container"`). Read a complete
  single strict JSON object with a `flaky` array of strings. A missing,
  unreadable, malformed or otherwise ineligible candidate contributes no
  proof. Continue past it to other candidates. Use the actual summary's
  `flaky` list, regardless of the summary's overall pass, fail or partial
  verdict, because other gates can fail independently. Never consult the
  work tree, baseline, logs, `new_failures`, gate detail text, or any
  evidence object, path, timestamp or root name supplied on stdin.
- Build the expected Go package and test name from the trusted approved
  record's single `root_tests` entry (`kind` absent means Go) and the
  module directive in `go.mod` at the trusted base, read with `tg show`.
  Follow the existing Go module/package join in red mode and repeat mode.
  `gates.sh isolate` appends the exact string `<module>/<dir> <Name>` for
  `go-tests`, or `<module>/<dir> <Name> (race)` for `race`, to `flaky.json`.
  These are the values placed directly in the summary's `.flaky` array.
  Compare whole strings with literal equality, including the package.
  In keeping with decision 0172's approved repeat mode, use the bare
  form for ordinary repeats and the exact ` (race)` suffix for an
  approved `race: true` repeat. This makes the gate record a substitute
  for the failure in that mode and preserves the corresponding head
  repeat. Neither a longer test name nor a subtest, similar package,
  package failure, arbitrary suffix, prefix or substring qualifies.
  Skip the lookup entirely for a Bats root, regardless of the strings
  stored in `.flaky`. No change to what the scripts gate records.
- Measure age using the trusted summary file's modification time, at
  whole Unix-second precision. Capture the current host epoch second once
  at lookup. Require `0 <= now - mtime <= 14 * 24 * 60 * 60` (1,209,600
  seconds), inclusive at 14 days, rejecting future times. `gates.sh`
  writes a fresh summary to a temporary file and atomically renames it,
  so its trusted mtime records the completion write, including for
  summaries already present before this slice. No timestamp migration
  or change to `gates.sh` is needed. Read mtime and contents from the
  same opened regular file (an atomic replacement must not combine the
  old contents with a new mtime). `gates.sh reuse_hit` rewrites a stored
  pass for another run, giving it a fresh mtime and `reused_from`; such
  summaries cannot establish a fresh failed-then-passed-alone event.
  Ignore summaries carrying `reused_from`, and consider the original
  fresh summary on its own age. This preserves the 14-day limit even
  when an old passing gate has recently been reused.
- On a successful test-defect red verdict stdout keeps `verdict`,
  `red_sha`, `base_sha`, `root_tests`, `test_file`, `repeat` and `reasons`
  with their existing meanings. Add `evidence: "repeat"` when at least
  one base repeat failed, or `evidence: "gate_record"` and
  `gate_record: {run_id, sha}` when the alternate proof qualified. Use
  the qualifying historical summary's path-bound run id and head SHA.
  Prefer repeat evidence when both are present. Leave the actual repeat
  counts intact (including 20 passes and zero failures for a gate-record
  proof). Any qualifying record is sufficient. Write the red record at
  the existing location for the **current** run and base with the same
  proof fields, current run id, current plan SHA and `test_defect: true`.
  When no proof qualifies, emit the existing `not_red` verdict with
  `reasons: ["not_reproduced"]`, retaining the repeat counts and writing
  no red record. Ordinary bug reproduction red and all kept checks keep
  their existing behavior and output shapes.

## Head proof and promotion

`kept` must consume the current run's trusted red record as before and
independently require the exact bound test file as the only changed file
(including outgoing history), the original root definition, and a valid
20-of-20 passing head repeat at the fixed HEAD. The workflow already goes
through `gates`, `defect-kept`, `repeat-head`, `kept-check` and cross-family
review. `finalize-pr.sh` verifies the current run/base/plan red and kept
records, exact test-file diff, current head gate evidence and head repeat.
The alternative red proof needs no changes to any of those consumers,
`slice-check.sh`, `tamper-gate.sh`, or the workflow mirror. After merge,
the usual trusted-library sync delivers the new red check before the
orchestrator relaunches the eligible fixes. The Bats gate flake still
requires a failing base repeat, as settled in the round-1 clarification.

## Task 1. Accept recent trusted Go gate evidence at base and retain repeat proof at head

- [ ] Write failing root `tests/arb/repro-check.bats:recent trusted gate flake reproduces a Go defect`. Reuse `defect_setup`, `rep`, `snap`, `head_sha`, and the suite's isolated trusted-root fixture. Add a helper to write a fresh, gates.sh-shaped summary under another run id and a different historical commit SHA from the fixture history, with matching `run_id`, `head_sha`, `base_sha`, container runner, and an exact `.flaky` entry for the fixture's approved `pkg/a:TestBug`. The base repeat is `rep 20 0`. Keep the root a single plain `@test "recent trusted gate flake reproduces a Go defect" {` block with its closing brace at column zero. In its body directly execute `run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/repro-check.sh" --init-key init --slice-key slice red <<< "$(snap)"`. Require exit 0, red, empty reasons, base `red_sha`, the bound test file/root, unchanged `repeat: {passed:20, failed:0}`, `evidence: "gate_record"`, and the actual historical run id and SHA in `gate_record`. Read the current run's trusted red record and assert the same proof and current run/base/plan binding. This exercises the actual red script and evidence reader with the existing gate-summary and repeat input formats, without needing a server or an actual nondeterministic flake. Save its stdout. Commit only the fixture test file with the existing `FLAKY_FIX`, write `rep 20 0` for head and directly invoke the same repository script in `kept` mode with `--red-key repro`, inserting the saved real red output into `snap`. Require kept and its trusted head record bound to the same red base and current plan. Run the root alone now and observe failure at the base red verdict before changing the script.
- [ ] Add focused Bats cases using the same fixture and entry point. In `gate flake evidence expires after fourteen days`, set the host clock for the script deterministically with the suite's `stub date` seam (epoch seconds) and set file mtimes with `touch -d @<epoch-seconds>`: recent and exactly 14 days old qualify, one second older and future do not. Reset the fixture red record between cases. Exercise a recent `reused_from` summary of an expired original, both containing the exact flake, and require no proof. In `gate flake evidence requires the exact Go root`, independently vary the entry to another package (including package-prefix and substring matches), `TestBugExtra`, `TestOtherTestBug`, `TestBug/subtest`, a package failure and a value in `new_failures` only. All stay `not_red` with `not_reproduced` and no red record. Include exact bare entry and exact tagged race entry under the corresponding approved modes as positive controls, and mode-mismatched and altered-suffix entries as negatives. Use the plan's approved race flag for the fixture rather than a stdin flag. Include a fresh exact matching summary whose overall verdict is fail due to an unrelated gate; require red because `.flaky` is the qualifying evidence.
- [ ] Add `gate flake evidence is read only from the trusted store`. Place a matching recent summary under an evidence-shaped path committed into the fixture work tree so the dirty-tree check is satisfied, and separately in the workspace outside the work clone. Supply matching fake fields and a candidate path on stdin. Require `not_reproduced` with no trusted red record. Exercise a symlinked summary and symlinked run/SHA/evidence directories pointing outside the trusted store while keeping the valid repeat at its original trusted path (for the evidence-directory case use an isolated fixture with the repeat through that directory and verify the symlink cannot yield alternate red proof). Restore fixture state per case. A record in a different trusted-store subtree, a temp summary, malformed or multiple JSON objects, invalid `.flaky` type, mismatched run id/SHA and host runner must also fail to qualify; a valid second candidate after an unusable one must qualify. Assert the qualifying identifier rather than accepting an arbitrary red result.
- [ ] Extend existing `defect red: the base with a failing repeat is red` to assert `evidence: "repeat"` with actual counts, including when a qualifying gate record also exists. Extend `defect red: twenty passing runs are not reproduced` to assert the unchanged status, reasons, counts and absence of a red record with no summary. Add `bats defect cannot reproduce from gate flakes` using `bats_fixture` and `brep 20 0`. Write a recent trusted summary with an apparent Bats match (suite path and title, and module-prefixed suite path and title); require the exact existing `not_reproduced` result and no red record. Existing positive Bats repeat coverage remains in place. Add `gate flake proof retains base repeat and head checks`: with fresh qualifying evidence present, require the existing refusal for absent, incomplete or mismatched base repeat, and `not_at_base` for a committed change past base before red. After successful gate-record red, use its real output for kept and assert a test-file-only fix with `rep 19 1` gives `repeat_not_green`, missing/incomplete head repeat is refused, and a production-file edit including a later revert gives `outside_test_file` even with `rep 20 0`. Require no trusted kept record on those paths. Run the focused cases before implementation; observe the gate-record positives and new evidence-field assertions fail, and the already-enforced refusal and negative cases pass.
- [ ] Implement the lookup locally in `scripts/arb/lib/repro-check.sh`, with the existing trusted inputs and temporary output handling. Keep the script POSIX `sh`; the already-required `python3 -I` from `trust.sh` is available for a bounded-depth directory scan and reading the content and `fstat` mtime of the same open file. Use no-follow directory/file opens and require regular files, or an equivalent contained traversal with the same guarantees. Apply the strict JSON semantics of `arb_strict_json` (reject duplicate keys, invalid constants and trailing values) to the bytes judged. Pass the trusted expected literal and one captured `date +%s` value to the lookup, returning only the validated record identity for insertion into the output. Treat candidates that cannot be inspected as ineligible. Use the existing `repeat_evidence` validation first, try the lookup only on Go base red with zero failures, and update the JSON red verdict/record together as specified above. Update the header's decision 0066 section for 0218. Keep repeats and kept unchanged.
- [ ] Run the exact root alone with `bats --tap --filter '^recent trusted gate flake reproduces a Go defect$' tests/arb/repro-check.bats` and require one passing TAP result. Run all focused and existing repro-check tests. Temporarily fault the new guards in the work tree one at a time (age cutoff/future bound, reuse provenance, exact test and package comparison, approved mode and kind, trusted location/no-follow, record identity and strict shape, and choosing `.flaky` rather than `new_failures`). Also fault the existing base and head checks in the gate-record path. Require the corresponding test to fail for each, restore the source after each mutation, and repeat the green root and full repro-check suite. No test deletion, skipping or timeout increase.
- [ ] Update the test-defect paragraphs in `scripts/arb/README.md` and `scripts/arb/lib/preamble.md` to state decision 0218's Go-only alternative, the 14-day trusted-record rule, and the otherwise unchanged repeat requirements. Preserve the existing Bats documentation and preamble test phrases. Run `make arb-samples` (0206) to regenerate `samples/_lib/arb/repro-check.sh` and `samples/_lib/arb/preamble.md` in this same task. Check both copies byte-identical to their sources and verify regeneration changes only scoped files. Run `go test ./samples -run '^TestARBSamples_Root$'` for the existing drift check.
- [ ] Run `make test-arb` (ShellCheck and the full Bats suites), including the preamble, gates, tamper, finalize and slice-check regressions. Check the scope and risk with `risk.sh`, including both paired generated copies. Require the root and task gates green. Record any baseline failure as a `NOTE:` and fix all new failures. Tick each step as completed and commit only the scoped changes. The slice then proceeds through the normal full gates and cross-family review.
