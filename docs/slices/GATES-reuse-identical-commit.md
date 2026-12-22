---
slice: gates-reuse-identical-commit
title: Reuse passing gates for an identical commit
depends_on: [gates-race-limit-and-seccomp]
root_test: tests/arb/gates.bats:reuse returns the passing gate evidence across runs
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, scripts/arb/lib/trust.sh, scripts/arb/lib/finalize-pr.sh, scripts/arb/README.md, tests/arb/gates.bats, tests/arb/finalize-pr.bats, tests/arb/helpers.bash, docs/slices/GATES-reuse-identical-commit.md]
produces: []
consumes: []
---

# Reuse passing gates for an identical commit

ARB-review runs the full gate even when the preceding run passed the same
commit. From 2026-12-08 through planning, the ARB-review row ran 78 gates
for about 42 hours. ARB-review already invokes `gates.sh` in full mode.
The lookup and the writer belong in its existing check-mode entry point.

Start the implementation on a base containing PR #316, including the race
limit and the seccomp profile from `gates-race-limit-and-seccomp`. Check that
those changes are in the trusted gate library used to judge this slice as
well. Place the lookup before any suite runs, including any base or head
race work. Leave sharding, test coverage and limits to the existing race
gate. Decisions 0096, 0116 and 0120 govern how the slice is judged. The root
runs the proposed script, and the outer gate judges the slice from the
trusted library on the target. The usual library sync follows merge.

The trust model is in `trust.sh` and §§6–7 and 9 of the
[ARB workflows design](../designs/2026-11-30-arb-workflows-design.md).
Decisions 0002 and 0034 govern the branch-code boundary and interpretation
of test output. Decision 0063 governs fresh isolation reruns. Decisions 0133
and 0143 govern the scripts gate's comparison where deployed. The bypass is
for a complete pass, so these checks still apply on every fresh run.

## Contract

- **Match.** In check mode, first fetch and pin HEAD in the trusted repo,
  refuse a dirty tree or displaced base, validate the current run's plan,
  and compute the normal effective gate mode. Match the full head and base
  SHAs, the trusted gate version, and the mode exactly. The mode includes
  part or full, the actual gate set in gate order, and whether race would
  run, derived from the selection, effective tier and diff before any suite
  starts. A missing, unreadable, untrusted, revoked, malformed or differing
  record causes the normal fresh invocation, including its normal flags,
  gate selection and refusals. Only a literal `pass` qualifies. A successful
  `--only` run reports `partial` under the shipped contract and never
  supplies a reusable pass. A full pass cannot satisfy a part request.
  `--record-baseline`, `--repeat` and `--record-judge` have no reuse lookup.
- **Hash the tools that run.** Hash `gates.sh` and every trusted helper it
  sources or invokes, directly or through another helper. On the #316 base,
  check `trust.sh`, `risk.sh`, the ARB `tamper-gate.sh`, the effective shared
  tamper gate, `gate-container.sh` and `gate-seccomp.json`. Resolve the shared
  file with `arb_shared_gate`'s rules, including the file on the fetched
  target when configured with `@target`. Use a deterministic, unambiguous
  digest of helper roles and contents with checked read and hash status.
  Bind the version to the actual bytes used in a fresh run. Pin the trusted
  tools for the run or fall back to fresh-only if the version cannot be
  bound. A move of the library or target must never label a result with a
  mixture of versions. Keep checkout contents, logs and tool outputs out of
  the gate version.
- **Check applicability.** A hit still needs the current run's validated
  approval and the same effective tier and named-test requirements. For
  the approved plan, compare the gate-relevant record fields, including
  scope, root tests, entry point and test-defect binding, and the approved
  plan bytes with only real task boxes `[ ]`, `[x]` and `[X]` normalized as
  in `plan-progress.sh`. This lets ARB-review approve the copy with the
  completed boxes while keeping the same scope, authorization steps and
  wiring as the producer's frozen approval. Preserve every other byte and
  the meaning of `[n/a]`. Use the current run's own approved plan SHA in
  its evidence. Check that the validated baseline coverage and results the
  pass depended on still agree. An added race section for an unrelated
  package need not change the comparison.
- **Write the pass.** Only `gates.sh`, after a fresh completed container run
  whose summary passes all selected gates, may publish a reusable record.
  Store it under the trusted root, outside all snapshots and any mount or
  file descriptor branch code can write to. Keep the full matching fields,
  producing `run_id`, the script's own summary, trusted tamper findings and
  the revocation generation together. Use a private staging area and atomic
  publication. Validate containment, ownership, permissions, file types and
  the complete record before use. Read one generation under the shared lock.
  Reject symlinks, special files, duplicate or missing fields, multiple JSON
  values and inconsistent evidence. Neither an ordinary historical summary
  nor a doer or workflow variable can supply a reuse entry. The test-only
  host and custom runners cannot read or publish reusable passes.
- **Return the pass.** Serve the recorded gate results without invoking or
  splicing suites. Materialize the summary and host-generated tamper
  findings under `evidence/<run_id>/<head>/` for the receiving run, under
  the existing evidence lock. Bind the summary's run, evidence directory
  and plan SHA to that run and retain the producing run and generation in
  private evidence there. Publish the summary last, after staging the
  provenance and findings, so an interrupted hit cannot appear to be a
  fresh pass. Keep the stdout JSON and ordinary evidence shape
  that ARB-review, `--record-judge` and `finalize-pr.sh` read. Keep raw suite
  logs at their source as diagnostics. A hit never supplies judge rulings,
  repeat evidence, baseline exemptions or any authority to skip workflow
  review or finalization checks.
- **Revoke the pass.** A failure of secrets, wiring or tamper for a head
  revokes prior passes across keys for that head, including when discovered
  by a fresh part invocation. Apply the same rule when `--record-judge`
  records an illegitimate change or forced void, or when finalization's
  commit redaction check rejects the outgoing history. Judge response faults
  and publication failures unrelated to the commit continue on their
  existing paths. Use a per-head generation and lock shared by readers,
  writers and revokers. A fresh run may publish only in the generation in
  which it started. Revalidate the marker and generation under lock at
  consumption, including before authorizing a push on reused evidence.
  Loss of trustworthy storage or synchronization disables reuse. Preserve
  the existing order of taking the run's evidence lock before the shared
  lock, and never pass a shared lock descriptor to branch code.
- **Run fresh on a miss.** Use `-count=1` for every result-bearing Go test
  invocation, including base, head, race, shards, isolation and repeat.
  Keep the existing isolated container and read-only dependency cache
  rules. Compare fresh failures and allow baseline-derived secrets
  exemptions using only that invocation's validated baseline. Capture the
  appropriate ordinary and race data using the existing baseline locks,
  after any validated race coverage update. Missing or invalid baseline
  data cannot excuse a failure or log finding. Use the existing same-base,
  unchanged-suite proof for script exemptions under 0143.

## Task 1. Return the earlier pass to ARB-review (root test)

- [ ] Add the failing root test tests/arb/gates.bats:reuse returns the passing gate evidence across runs
  Use one bare target, two clean worktrees pinned to the same head, distinct init run IDs, separate trusted approvals and one trusted root. Have the producer approve the original plan and the receiver approve its copy with a task box ticked. Give both the same full gate inputs over stdin and manifest arguments. In the plain `@test` block run `sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh"` directly for both invocations, with the entry path in code and `}` on its own line at column zero. Use the container runner with a stub engine that implements the needed `run` and cleanup calls and records commands, reusing the suite's Go and other tool stubs. Require a passing producer that really built and tested the head, and no additional container commands for the receiver. Assert the recorded gate results are equal, stdout equals the receiver's `summary.json`, its run ID, evidence path and plan SHA name its own approval, and its evidence identifies the producer. Include a judgeable finding, record legitimate rulings for the producer with `--record-judge`, then assert the receiver gets the findings and `judge_required` and has no `judge.json`. Run the root alone and see it fail on the additional gate work.
- [ ] Wire the basic full-gate lookup and publication from the existing trusted preparation and completed summary paths. Stage the private record under the shared lock and use the existing evidence writer to materialize the hit. Implement current-run approval binding, including the ticked-plan case, and keep the hit out of the fresh publication path. Tasks 2–4 complete matching and record validation, revocation, and fresh-run checks before this slice can merge.
- [ ] Run the root alone with `bats --tap --filter '^reuse returns the passing gate evidence across runs$' tests/arb/gates.bats` and verify the TAP is its one passing result. Run `bats tests/arb/gates.bats` and keep existing same-run tests with the test-only runners exercising fresh gates.

## Task 2. Reject incompatible or untrusted evidence

- [ ] Add `reuse checks every trusted gate helper` in `tests/arb/gates.bats`. Start with a real pass through a temporary trusted copy of the library, making the container stub observable. Change one effective file at a time, including the entry script, the directly sourced and invoked helpers, the resolved shared gate, the container runner and the seccomp profile. Use valid harmless byte changes and reset between cases. Exercise both shared-gate resolution forms, and use a barrier to change a helper while the producer runs. Verify a changed or missing component, or a mixed-version run, never supplies a reusable pass under another version. For a miss assert fresh gate work or its ordinary missing-tool failure, not just the gate's exit status.
- [ ] Add `reuse checks both commits and the current gate requirements`. Vary HEAD and base independently, leaving the alternative base a valid merge-base in the test's separate target fixture. Test a full request after a passing `--only` run, a part request after a full pass, different part gate lists, and an effective race change by raising the tier on a race-eligible fixture. Exercise changed approved scope or root tests, missing current approval, changed named tests, and a dirty tree or invalid base at the same head. Check launch counters and the real gate failures or refusals, using an actual changed requirement that would fail if old evidence were replayed.
- [ ] Add `reuse misses on broken or nonpassing trusted records`. Starting from a real pass, independently remove each matching field, provenance and required evidence, change the verdict, make the record unreadable, replace it with malformed or ambiguous JSON and test an unsafe path type. Assert the fresh work is actually done. Put a lookalike pass in the worktree fixture, workspace and stdin, and have a branch-side tool emit one as output. Assert the real fresh failure is still reported and no future pass can come from the lookalikes. Verify a host/custom run cannot prime a container hit. Run these focused tests before the remaining validation changes and see each catch its missing guard.
- [ ] Complete the version and matching checks, validating the evidence and directory chain before trusting a read and verifying the tool bytes used for publication. Use `arb_strict_json` on the private record, and expose its existing host dependency to the reuse fixtures through the test PATH. Keep the shared-gate trust rules and pre-lookup refusals. Derive the version and evidence location entirely from trusted inputs. Run the focused tests and the root.

## Task 3. Revoke a pass without a concurrent stale read or write

- [ ] Add `reuse revokes a pass after a later downstream failure` in `tests/arb/gates.bats`. Seed a real full pass and use it from another run. In independent cases, force a later scoped secrets, wiring or tamper failure for the same head via a different gate list or approved plan. Use the existing scanner failure stub for secrets. Also exercise a rejected ruling on judgeable findings. Restore the first invocation's inputs in a third run and assert fresh work occurs. Assert a fresh success after revocation becomes reusable again.
- [ ] Add `reuse rejects a writer or reader from before revocation`. Use barriers and bounded waits so one candidate producer with a missing key begins fresh work in the old generation, a second run records a downstream failure, and the first completes its passing work last. Assert it cannot restore the old pass. Queue a reader for an existing pass behind the shared lock, revoke that generation before allowing the reader through, and assert fresh work. A reader that captured a pass before the lock and returned it afterwards must fail this case. Use separate run IDs and check commands and evidence at each step so run-local locking or a failed setup cannot satisfy the test.
- [ ] Add `reused evidence must still be valid when finalizing` in `tests/arb/finalize-pr.bats`. Create the pass and the receiving run's evidence through `gates.sh` with the same container stub. With the existing local target and `gh` stubs, test successful finalization of valid evidence, refusal after revocation with no push, and revocation when the installed scanner refuses the outgoing commit scan. Check the last case by re-running gates with the same inputs and observing fresh work. Run the three tests before wiring revocation and see them fail on stale evidence.
- [ ] Wire the shared generation and lock through the trusted script helpers. Apply revocation before returning a downstream failure and revalidate the generation when authorizing reuse or finalizing reused evidence. Keep normal finalization's current validation and scan. Refuse publication from a fresh run whose start generation differs. A read or lock error cannot authorize cached evidence, and a revocation error must never leave the older pass eligible. Keep ordinary gate and judge output behavior. Run the focused tests and the root.

## Task 4. Keep fresh evidence independent of prior gate results

- [ ] Add `fresh gates disable Go test result caching on every result run` in `tests/arb/gates.bats`. Force misses and cover baseline recording, head Go and race tests and their isolation reruns, with enough listed tests to take the #316 shard path. Assert each observed result-bearing `go test` includes `-count=1` and each requested suite or rerun actually ran. Exercise `--record-baseline` and `--repeat` through their normal invocations. First observe the missing flag on the fresh suite path.
- [ ] Add `fresh gates use only this run validated baseline for exemptions`. First create a real pass with an ordinary or race baseline exemption, then require fresh execution for that head. In independent cases remove, replace or invalidate the applicable baseline and present an exemption in prior evidence, branch output or an unvalidated baseline. Use the existing secrets test harness with harmless scanner stubs for log findings, with no credential-shaped literals. Assert fresh runs reject exemptions absent from the run's validated data, and reject stale reuse after the validated baseline changes. Include a positive control with a currently valid exemption. Run the focused cases and observe the failures before changing the baseline reads.
- [ ] Add `-count=1` at the shared Go result invocation on the #316 base and make the baseline command description reflect the actual invocation. Keep the current completeness checks and 0063 rerun policy. Validate and hold a private baseline view for current-run exemptions. Use the applicable base and race sections for the comparisons and the secrets check instead of reading them afresh from a mutable file. Run the focused tests, including the existing isolation, scripts and baseline tests.
- [ ] Describe full passes, exact matching, provenance, misses and revocation in the gate header and `scripts/arb/README.md`. Run the root alone, then `make test-arb`. Confirm both pass on the #316 base with the slice applied. Record any failure also present on the baseline with a `NOTE:` line and keep the suite and its timeouts intact.
