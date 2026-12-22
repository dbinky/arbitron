---
slice: gates-affected-packages-per-task
title: Run affected Go packages in the ARB-slice per-task gate
root_test: tests/arb/gates.bats:part gate runs changed packages and their reverse dependencies
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, scripts/arb/README.md, tests/arb/gates.bats, docs/slices/GATES-affected-packages-per-task.md]
depends_on: [gates-race-limit-and-seccomp]
produces: []
consumes: []
---

# Run affected Go packages in the ARB-slice per-task gate

Since 2026-12-08, ARB-slice, ARB-fix and ARB-review together have spent
about 205 hours in gate nodes and 43 in model nodes. This slice changes
the ordinary Go test selection in ARB-slice's per-task gate and omits
race there. The full gate before review and publication still runs
`go test ./...`, the existing tier- and diff-selected race gate, the
isolation reruns and the other applicable checks.

Use the [workflow design](../designs/2026-11-30-arb-workflows-design.md)
§§6–7 and 9 and decisions 0002, 0034, 0063, 0096, 0116 and 0120.
Start from a base with [the race limit and seccomp slice](GATES-race-limit-and-seccomp.md)
merged. Verify that the trusted library judging the slice has the
approved seccomp profile and container flag needed to run the sandbox
suites (0147). The outer gate comes from the trusted target library.
The bats root executes the proposed script from the branch snapshot.
The usual library sync follows merge. Apply the script suite rules on
the base, including 0143's unchanged-file requirement wherever that
comparison has landed. This slice makes no change to suite comparison.

## Gate invocation and evidence

- The checked-in ARB-slice export routes the per-task phase to
  `gates-part`, which passes `--slice-key slice` and
  `--only build,go-tests,race,dashboard,embedded-dist,scripts,format,layering,sqlc,secrets,tamper`.
  Recognize that existing check-mode signature using the trusted
  arguments (a slice key and that exact selection). Suppress the race
  gate before deciding whether a race baseline or any race command is
  needed. Preserve every other gate's applicability. The no-`--only`
  full invocation stays the same, as do other selections, including
  ARB-fix's `--only build,go-tests` red gate and smoke calls without a
  slice key. No new arguments, workflow variables or manifest edits.
- Use the existing `gates["go-tests"].detail` in stdout and the trusted
  `summary.json` to report the selection reason and the exact package
  arguments resolved to their canonical import paths. Include the
  actual full head package list on fallback, and state that no Go
  package ran when selection is empty. On a discovery or execution
  error distinguish the intended selection from any results actually
  obtained. Keep the details for failures as well as successes.
  Part evidence follows the existing `--only` contract:
  `partial: true`, with verdict `partial` on success and `fail` on
  failure, including on whole-suite fallback. Finalize and the
  dispatcher's review receipt already require `pass` and
  `partial: false`.
- Run all selected tests fresh. The rejected gate-result reuse plan
  supplies no producer or prerequisite. There is no shared pass or
  package-selection cache, and no previous summary, prior failure
  exemption, or runner-written file can authorize a later gate. Keep
  the run evidence lock and atomic summary publication. Every invocation
  that judges a commit runs its own applicable downstream checks; a later
  secrets, wiring or tamper failure cannot be bypassed by replaying a pass.

## Task 1. Select the affected head packages in the per-task gate

- [ ] Add the failing root test tests/arb/gates.bats:part gate runs changed packages and their reverse dependencies
  Use the suite's committed Git and trusted init/approval fixtures and
  stubbed Go. Give the fixture a changed leaf, a direct importer, a
  transitive importer, a consumer that imports the leaf only from an
  external test and an unrelated package. Also include a dependency of
  the leaf and prove that it is excluded unless independently affected.
  Commit the graph at base and change the leaf at head. Let the ordinary
  listing name all packages. Make the suite stub emit results for the
  packages it was actually called with, including the unrelated package
  for `./...`. Supply a valid ordinary baseline so its recording does
  not obscure head calls. In the single plain `@test` block, invoke
  `sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh"` with the
  fixture's JSON stdin and the export's part arguments plus the fixture
  shared gate. Keep the path in executable code and the closing brace
  at column zero. Assert the exact nonempty head package arguments, all
  observed once, no base or head `-race`, Go gate success, and matching
  package list and reason in stdout and the trusted summary.
- [ ] Add tests in `tests/arb/gates.bats` for a new package, a deleted Go
  file in an existing package, and a moved or removed package that has
  a seed and reverse dependencies visible only in the base graph.
  Assert the exact surviving head targets for each. Add a case with a
  missing terminal result for one selected importer and a case with a
  new previously passing test failure there. Require the same incomplete
  result failure and fresh isolation behavior as the ordinary Go gate,
  with no rerun for incomplete evidence. Run the root and focused cases
  before implementation and observe the selection assertions fail.
- [ ] In the trusted check path after base/head validation, use the
  rename-disabled two-tree diff already used by the gates. Keep both
  sides of a move and include deletions and changes to test Go files.
  Run `go list -deps -test -json ./...` through `run_in` on separate
  clean base and head snapshots under the ordinary test build context.
  Map changed Go paths to canonical packages using source directories
  relative to each snapshot. Use each revision's dependency graph
  and union the reverse closures, including the seeds. Account for
  internal and external test dependencies by associating Go's test
  variants and test binaries with the packages they test. Intersect
  with the canonical main-module head packages from `./...` and pass
  a sorted, deduplicated literal argument per package. A synthetic
  test variant, standard library package, external module, or
  dependency-only package is never a test target. Check listing exit
  status, graph completeness and agreement with the ordinary package
  inventories before using a narrowed set.
- [ ] Use the selected set for both expected terminal package results
  and allowed isolation reruns. Require results to be confined to that
  set on the narrowed path and keep the existing exit-status,
  completeness and baseline comparison checks. Test the pinned head on
  its own fresh snapshot with the existing runner and semaphore.
  Keep the ordinary base baseline whole when it needs to be recorded.
  Run the root alone with
  `bats --tap --filter '^part gate runs changed packages and their reverse dependencies$' tests/arb/gates.bats`.
  Require its one passing TAP result and pass the other focused cases.

## Task 2. Run the whole head suite when selection is uncertain

- [ ] Add failing part-gate cases in `tests/arb/gates.bats` for whole-suite
  fallback on `go.mod`, `go.sum`, a nested `testdata/` change (including
  a Go fixture), and non-Go input beside Go files. Cover a deleted input
  whose directory has Go files only at base, and changes under
  `scripts/`, `samples/`, `deploy/` and to the gate script itself. Check a
  non-Go change outside those directories, with no package association
  supported by the graph. In otherwise narrow changes, force the graph
  listing to fail independently at base and head, and exercise
  malformed or incomplete successful output and an unmappable Go
  path. Each case must invoke the real script, run the ordinary head
  suite with `./...` and show why it fell back and which packages ran.
  Separately fail both discovery and the fallback's ordinary head
  listing, and require a full test attempt with a failing Go gate
  even if the reported package results pass.
  Make an unrelated package fail in a positive fallback case and
  require that failure in the verdict.
- [ ] Add cases for docs-only and top-level Markdown-only diffs, and
  for the same docs edits alongside a narrow Go change. Include a
  plan checkbox edit and a change under `docs/` matching a fallback
  pattern elsewhere. Require no test invocation or new baseline for the
  verified empty set and exact selection for the mixed case. Add a
  case with an existing explicit `named_tests` requirement outside the
  closure and prove its failing result still fails the gate.
  Run the focused cases and watch them fail on the missing fallback
  evidence, empty-set handling and required coverage.
- [ ] Classify paths by tracked paths and file types in both trusted
  trees. Ignore everything under `docs/` and top-level `*.md` first.
  A changed `go.mod` or `go.sum`, a path with a `testdata` directory
  component, a non-Go file in a directory holding Go files at either
  revision, or a change under `scripts/`, `samples/`, `deploy/` or to
  the gate scripts forces the full ordinary suite. Unclassified paths
  have no exemption. Resolve ordinary Go paths only if the graph can
  account for their impact. Fall back for ambiguity such as an
  unmappable source, ambiguous package identity, or unaccounted file
  use exposed by Go's embed inputs. A failed or invalid graph or
  package discovery must discard every partial answer and use the
  whole-suite path. On fallback obtain a fresh ordinary head listing
  for the expected set and run `go test ./...`. If the ordinary
  listing also fails, still attempt the full suite and fail the Go
  gate because completeness could not be established.
- [ ] Handle a verified empty selection explicitly using the existing
  `no_go_change` skip with a detail explaining that no package ran.
  Avoid a bare `go test` or unnecessary baseline recording. An
  explicit `named_tests` input still requires actual passing results
  under the existing global name check. Use the full ordinary suite
  when a scoped run cannot establish that check across packages,
  including the empty set. Run the focused tests, including a
  persistent ordinary listing failure, and the root.

## Task 3. Preserve fresh full-gate evidence and disable test result caching

- [ ] Add a failing test in `tests/arb/gates.bats` that runs part, full
  and then part at the same committed head with the existing manifest
  arguments and one trusted evidence directory. Observe the actual Go
  invocations and evidence each time. Require the full invocation to
  run `./...`, the applicable `-race` suites and an eligible
  isolation rerun with unchanged rules. Require each part run to
  stay partial even on fallback. Try finalizing the fixture's part
  summary with the same run, base and head through the existing
  `finalize-pr.sh` fixture pattern and require a refusal before
  publication. Repeat with a downstream gate
  forced to fail on that head using harmless stubs or a rejected
  fixture approval. A subsequent invocation must actually rerun its
  checks. Include a full-mode control for the docs-only diff and
  the ARB-fix red arguments as a non-part control. Assert
  `-count=1` on every result-producing Go invocation observed. Cover
  automatic cold baseline recording, `--record-baseline` and
  `--repeat` as well. Run the focused test before implementation and
  observe the missing freshness flag on a suite call.
- [ ] Set `-count=1` at the existing result-bearing suite invocation
  and keep it on repeat and isolation. Update the recorded baseline
  command to describe the actual command. Preserve both timeout
  choices, semaphore behavior, and the runner's existing read-only
  dependency caches. Check that the summary is assembled from this
  invocation's completed gates and published under the existing
  run lock. A part run must not write a full-pass record or preserve
  an old full-pass summary as the authority for its outcome. Keep
  full publication and review consumers on their existing checks.
  Run the focused tests and the root.

## Task 4. Use only the current run's validated baseline for exemptions

- [ ] Add a failing baseline regression test in `tests/arb/gates.bats`.
  Use a harmless scanner stub to report a credential finding for a
  synthetic test-name log event. Give an invalid baseline the same
  name and assert the secrets gate still fails, even if an earlier
  summary passed at this head. Cover a wrong commit or OS and a
  malformed test map. Use a valid baseline as a positive control.
  In a second case replace the shared baseline under its lock after
  this run captures its validated view and before the secrets scan.
  Verify both failure comparison and the exemption use the pinned
  view, and that the next run validates the replacement. In the
  runner fixture, try planting a lookalike baseline or summary
  inside the mounted snapshot and verify that a later gate cannot
  use it. Run the focused cases and observe the existing live
  baseline read grant an exemption it should refuse.
- [ ] Capture an invocation-private baseline copy under the existing
  baseline lock. Check the captured commit, version, OS and the
  package and test result maps before using them for comparisons,
  reruns or secrets exemptions. Keep each copy and lock outside
  every runner mount and close the baseline lock before running
  branch code. For a race coverage update, revalidate the current
  record under the lock, merge and publish atomically, then validate
  and use a private view with the required coverage. Keep ordinary
  and race provenance aligned with the comparisons that read them.
  Unavailable or invalid data supplies no exemption. Preserve the
  trusted target-tree and merge-line exemptions and the existing
  script suite policy. Run the focused tests and existing baseline,
  secrets and race cases.
- [ ] Document the part signature, selection, full fallback, evidence
  and baseline behavior in the script header and
  `scripts/arb/README.md`. Run the root alone, `bats tests/arb/gates.bats`
  and `make test-arb`. A baseline failure is recorded with `NOTE:`.
  Keep the changed suite green under decision 0143 without deleting,
  skipping or extending the timeout of any test.
