---
slice: gates-reuse-identical-commit
title: Reuse passing gates for an identical commit
depends_on: [gates-race-limit-and-seccomp]
root_test: tests/arb/gates.bats:reuse returns the passing gate evidence across runs
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, scripts/arb/lib/trust.sh, scripts/arb/lib/tamper-gate.sh, samples/_lib/arb/gates.sh, samples/_lib/arb/trust.sh, samples/_lib/arb/tamper-gate.sh, scripts/arb/README.md, scripts/arb/RESIDUAL-RISKS.md, tests/arb/gates.bats, tests/arb/tamper-gate.bats, tests/arb/helpers.bash, docs/slices/GATES-reuse-identical-commit.md]
produces: []
consumes: []
---

# Reuse passing gates for an identical commit

ARB-review runs the full gate even when the preceding run passed the same
commit. From 2026-12-08 through planning, the ARB-review row ran 78 gates
for about 42 hours. ARB-review already invokes `gates.sh` in full mode.
The lookup and the writer belong in its existing check-mode entry point.

The base holds race sharding (#316), the seccomp profile, test-defect mode
with its bats roots (#425, decision 0203) and the 120-minute race limit (#452).
Place the lookup before any suite runs, including any base or head
race work: in `gates.sh`, after the tier, the changed paths and `race.dirs` are
known and before the `build` gate. Leave sharding, test coverage and limits to
the existing race gate. Decisions 0096, 0116 and 0120 govern how the slice is judged. The root
runs the proposed script, and the outer gate judges the slice from the
trusted library on the target. The usual library sync follows merge.

The trust model is in `trust.sh` and §§6–7 and 9 of the
[ARB workflows design](../designs/2026-11-30-arb-workflows-design.md).
Decisions 0002 and 0034 govern the branch-code boundary and interpretation
of test output. Decision 0063 governs fresh isolation reruns. Decisions 0133
and 0143 govern the scripts gate's comparison where deployed. The bypass is
for a complete pass, so these checks still apply on every fresh run.

`gates.sh` and `trust.sh` have generated copies under `samples/_lib/arb/`. Run
`make arb-samples` after changing either and commit the copies with the change.

## What must match

A reusable pass is found by, and compared with, one `match` object. A new
input that can decide whether a gate passes, or what it runs, belongs here.

| Field | Source |
|---|---|
| `head`, `base` | HEAD fetched into the trusted repo; the init base, checked against the target now |
| `tools` | SHA-256 per role of the bytes this run executes: `gates.sh`, `trust.sh`, `risk.sh`, `tamper-gate.sh`, `gate-container.sh`, `gate-seccomp.json`, `gate-reaper.sh`, and the shared tamper gate as resolved |
| `image` | the immutable id of `ARB_GATE_IMAGE`, asked of the engine; the tag alone can move |
| `gates` | every gate, in order (a part run has no lookup) |
| `tier`, `race` | the effective tier, and whether the race gate would run on this diff: no, on the packages it touches, or on every package |
| `named_tests` | the caller's names, sorted and unique |
| `limits` | go test and race time limits, race shard count and minimum, baseline OS, semaphore limit and timeout, container memory and CPUs, engine, module and npm cache paths, locale |
| `plan` | the approved record of the current run without `plan_sha256`, `plan_hash`, `plan_file`, `run_id` and `recorded_at`, so scope, roots, entry point, `test_defect`, `test_file` and `race` are all in it; and the digest of the approved plan with real task boxes normalized |
| `baseline` | the digest of what the pass depends on in the validated baseline: sha, OS, architecture, the ordinary results, and the race coverage and results of the packages this diff races (the whole race section when it reaches every package) |

Not matched, and why: the semaphore directory and `ARB_TEST_SEM_POLL` (they
shape a queue), `ARB_EVIDENCE_LOCK_WAIT` (it ends a run, never decides a gate),
the run's own paths, and the host: the versions of its tools (git, jq, perl),
its kernel, engine daemon, user and group ids and date, and the contents of the
dependency caches, none of which this library has ever recorded. `trust.sh`
clears the git variables that change a local result, and neither tamper gate
reads the operator's git configuration.

## No revocation

An earlier version of this plan revoked stored passes when a later check
refused the commit. That took a token, a shared lock held through pushes and
merges, and changes to `finalize-pr.sh` and `epic-cycle.sh`, and nothing in
decision 0166 asks for it. It is not needed:

- **A judge's rejection.** A hit never brings a `judge.json`. The findings and
  `judge_required` are carried over, and `finalize-pr.sh` wants a ruling on
  exactly the receiving run's findings in that run's own evidence. The run
  needs its own ruling, exactly as after a fresh gate.
- **The redaction check.** `finalize-pr.sh` scans the branch name, the PR text
  and the outgoing commits again each time. No gate reads its deny list.
- **Secrets, tamper and wiring.** They read the two commits, the library's own
  files and patterns, the shared tamper gate, the approved plan and the
  baseline, which are all in the match, and the logs of the run itself. A
  failure under other inputs (another plan, a changed scanner) says nothing
  about this key.

## Contract

- **Match.** In check mode, first fetch and pin HEAD in the trusted repo,
  refuse a dirty tree or displaced base, validate the current run's plan, and
  compute the effective tier and diff. Look up the exact match before any suite
  starts. Only a literal full `pass` qualifies: a `--only` run reports
  `partial`, and neither supplies nor takes a pass. `--record-baseline`,
  `--repeat` and `--record-judge` have no lookup. Anything missing, malformed or
  different means the normal fresh run, with the reason on stderr. Deciding on
  reuse never ends a gate.
- **Hash the tools that run.** Hash `gates.sh` and every trusted helper it
  sources or invokes, directly or through another helper: the `tools` roles
  above. Resolve the shared
  file with `arb_shared_gate`'s rules, including the file on the fetched
  target when configured with `@target`. Use a deterministic, unambiguous
  digest of helper roles and contents with checked read and hash status.
  Bind the version to the actual bytes used in a fresh run: a full check
  with the container runner first copies the library files to a private
  directory under the trusted root (`pins/`) and executes that copy, once, resolves the shared gate once into the
  run's evidence directory and passes that copy on, and runs the image by its
  id. If any of these cannot be pinned, the run is fresh-only. A move of the library or target must never label a result with a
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
  its evidence. An added race section for an unrelated
  package need not change the comparison. For that to be sound, the secrets
  gate excuses a race baseline's test names only in the packages this diff
  races.
- **Write the pass.** Only `gates.sh`, after a fresh completed container run
  whose summary passes, stores a record, in `<trusted root>/reuse/<head>/<key>.json`,
  outside every snapshot and mount. `<key>` is the SHA-256 of the match. The
  record holds the match, the producing `run_id`, the summary, the tamper
  findings and a digest of its own content. It is staged in the same directory
  under an exclusive name, mode 600, and renamed into place, never over another.
  Reading wants a regular file of ours, of bounded size, one strict JSON value,
  with this version, key, match and digest, and a full pass. States that only a
  process of the same user writing into the trusted root can make are
  RESIDUAL-RISKS item 1, not handled here. The test-only host and custom runners
  neither read nor store passes.
- **Return the pass.** Serve the recorded gate results without running any
  suite. Write the summary and tamper findings under `evidence/<run_id>/<head>/`
  as the receiving run's own, under its evidence lock, with its run id, evidence
  directory and plan SHA, and `reused_from`, the producing run, which a fresh
  summary never has. The summary goes last. The suite logs stay with the
  producing run; when a run is given back its own pass they are gone, as its
  evidence directory is made anew for every gate run. A hit never supplies judge
  rulings or repeat evidence.
- **Run fresh on a miss.** Use `-count=1` for every result-bearing Go test
  invocation, including base, head, race, shards, isolation and repeat. The
  suite's stubs told a re-run from a shard by that flag; they now go by the
  package argument (an import path, not `./dir`).
  Keep the existing isolated container and read-only dependency cache
  rules. Compare fresh failures and allow baseline-derived secrets
  exemptions using only that invocation's validated baseline. Capture the
  appropriate ordinary and race data using the existing baseline locks,
  after any validated race coverage update. Missing or invalid baseline
  data cannot excuse a failure or log finding. Use the existing same-base,
  unchanged-suite proof for script exemptions under 0143.

## Task 1. Return the earlier pass to ARB-review (root test)

- [x] Add the failing root test tests/arb/gates.bats:reuse returns the passing gate evidence across runs
  Use one bare target, two clean worktrees pinned to the same head, distinct init run IDs, separate trusted approvals and one trusted root. Have the producer approve the original plan and the receiver approve its copy with a task box ticked. Give both the same full gate inputs over stdin and manifest arguments. In the plain `@test` block run `sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh"` directly for both invocations, with the entry path in code and `}` on its own line at column zero. Use the container runner with a stub engine that implements the needed `run` and cleanup calls and records commands, reusing the suite's Go and other tool stubs. Require a passing producer that really built and tested the head, and no additional container commands for the receiver. Assert the recorded gate results are equal, stdout equals the receiver's `summary.json`, its run ID, evidence path and plan SHA name its own approval, and its evidence identifies the producer. Include a judgeable finding, record legitimate rulings for the producer with `--record-judge`, then assert the receiver gets the findings and `judge_required` and has no `judge.json`. Run the root alone and see it fail on the additional gate work.
- [x] Wire the basic full-gate lookup and publication from the existing trusted preparation and completed summary paths. Use the existing evidence writer to materialize the hit. Implement current-run approval binding, including the ticked-plan case, and keep the hit out of the fresh publication path. Tasks 2 and 3 complete matching, record validation and fresh-run checks before this slice can merge.
- [x] Run the root alone with `bats --tap --filter '^reuse returns the passing gate evidence across runs$' tests/arb/gates.bats` and verify the TAP is its one passing result. Run `bats tests/arb/gates.bats` and keep existing same-run tests with the test-only runners exercising fresh gates.

## Task 2. Reject incompatible or untrusted evidence

- [x] Add `reuse checks every trusted gate helper` in `tests/arb/gates.bats`. Start with a real pass through a temporary trusted copy of the library, making the container stub observable. Change one effective file at a time, including the entry script, the directly sourced and invoked helpers, the resolved shared gate, the container runner, the reaper and the seccomp profile, and the image id behind an unchanged tag. Use valid harmless byte changes and reset between cases. Exercise both shared-gate resolution forms, and use a barrier to change a helper while the producer runs. Verify a changed or missing component, or a mixed-version run, never supplies a reusable pass under another version. For a miss assert fresh gate work or its ordinary missing-tool failure, not just the gate's exit status.
- [x] Add `reuse checks both commits and the current gate requirements`. Vary HEAD and base independently, leaving the alternative base a valid merge-base in the test's separate target fixture. Test a full request after a passing `--only` run, a part request after a full pass, different part gate lists, and an effective race change by raising the tier on a race-eligible fixture. Change each limit that is part of the match. Exercise changed approved scope or root tests, a test-defect record, missing current approval, changed named tests, and a dirty tree or invalid base at the same head. Check launch counters and the real gate failures or refusals, using an actual changed requirement that would fail if old evidence were replayed.
- [x] Add `reuse misses on broken or nonpassing trusted records`. Starting from a real pass, independently remove each matching field, and required evidence, change the verdict, make the record unreadable, replace it with malformed or ambiguous JSON and test an unsafe path type. Assert the fresh work is actually done. Put a lookalike pass in the worktree fixture, workspace and stdin, and have a branch-side tool emit one as output. Assert the real fresh failure is still reported and no future pass can come from the lookalikes. Verify a host/custom run cannot prime a container hit. Run these focused tests before the remaining validation changes and see each catch its missing guard.
- [x] Complete the version and matching checks, validating the record before trusting it and verifying the tool bytes used for publication. Use `arb_strict_json` on the private record, and expose its existing host dependency to the reuse fixtures through the test PATH. Keep the shared-gate trust rules and pre-lookup refusals. Derive the version and evidence location entirely from trusted inputs. Run the focused tests and the root.

## Task 3. Keep fresh evidence independent of prior gate results

- [x] Add `fresh gates disable Go test result caching on every result run` in `tests/arb/gates.bats`. Force misses and cover baseline recording, head Go and race tests and their isolation reruns, with enough listed tests to take the shard path. Assert each observed result-bearing `go test` includes `-count=1` and each requested suite or rerun actually ran. Exercise `--record-baseline` and `--repeat` through their normal invocations. First observe the missing flag on the fresh suite path.
- [x] Add `fresh gates use only this run validated baseline for exemptions`. First create a real pass with an ordinary or race baseline exemption, then require fresh execution for that head. In independent cases remove, replace or invalidate the applicable baseline and present an exemption in prior evidence, branch output or an unvalidated baseline. Use the existing secrets test harness with harmless scanner stubs for log findings, with no credential-shaped literals. Assert fresh runs reject exemptions absent from the run's validated data, and reject stale reuse after the validated baseline changes. Include a positive control with a currently valid exemption. Run the focused cases and observe the failures before changing the baseline reads.
- [x] Add `-count=1` at the shared Go result invocation (`go_test`) and make the baseline command description reflect the actual invocation. Keep the current completeness checks and 0063 rerun policy. Validate and hold a private baseline view for current-run exemptions. Use the applicable base and race sections for the comparisons and the secrets check instead of reading them afresh from a mutable file. Run the focused tests, including the existing isolation, scripts and baseline tests.
- [x] Describe full passes, exact matching, provenance and misses in the gate header and `scripts/arb/README.md`. Run the root alone, then the suites for the changed library files. Record any failure also present on the baseline with a `NOTE:` line and keep the suite and its timeouts intact.
- [x] Run `make arb-samples`, then `cmp scripts/arb/lib/<file> samples/_lib/arb/<file>` for `gates.sh` and `trust.sh`, then `go test ./samples/ -run TestARBSamples_Root`. Expected: identical pairs and a pass. Commit the copies.
