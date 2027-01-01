---
slice: gates-affected-packages-per-task
title: Run affected Go packages in the ARB-slice per-task gate
root_test: tests/arb/gates.bats:part gate runs changed packages and their reverse dependencies
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, samples/_lib/arb/gates.sh, scripts/arb/README.md, scripts/arb/RESIDUAL-RISKS.md, tests/arb/gates.bats, docs/slices/GATES-affected-packages-per-task.md]
depends_on: [gates-race-limit-and-seccomp, gates-reuse-identical-commit]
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
§§6–7 and 9 and decisions 0002, 0034, 0063, 0096, 0116, 0120, 0166 and 0212.
The bats root runs the proposed script from the branch; the outer gate that
judges the slice comes from the trusted library on the target. The usual
library sync follows merge. This slice changes no script-suite comparison.

`gates.sh` has a generated copy, `samples/_lib/arb/gates.sh`. Run
`make arb-samples` after changing it and commit the copy with the change.

## Checked against the base

The plan was first written before test-defect mode (#425), the 120-minute race
limit (#452) and the reuse slice (#461). Checked again on 2027-01-01, against
`gates.sh` after #461:

| Step | State |
|---|---|
| Race limit, seccomp profile, race shards | on the base |
| Selection, race suppression, details (Tasks 1 and 2) | to build |
| `-count=1` on every result run, and in the recorded command (Task 3) | done in #461: `go_test`, `write_baseline`; test `fresh gates disable Go test result caching on every result run` |
| A part run neither stores nor takes a pass (Task 3) | done in #461: `REUSE` needs an empty `--only`; test `a part run stores no pass` |
| Finalize refuses partial evidence (Task 3) | on the base; test `a failing, partial or malformed verdict refuses` in `finalize-pr.bats` |
| A private, validated baseline view (Task 4) | done in #461: `BLV`, `bl_shape`, `bl_valid`, `race_view`; tests `fresh gates use only this run validated baseline for exemptions`, `a baseline that is not one well-formed value is refused`, `a gate judges by the baseline it checked, whatever replaces it meanwhile` |
| README and header (Task 4) | to build for the part gate; the rest is there |

What #461 added and this slice must follow: a command that selects what to
check and fails is never read as "nothing to check" (`pick`, `pick_to`,
`has_dir`); counts are read with `nlines`, `jlen` and `is_count`; and in dash a
`: > file` that fails ends the script.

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
- The narrowed set is used only when it is certain. Any doubt means the
  ordinary whole suite; a failed or cut answer never means "nothing to run".
  One helper, `is_part`, recognizes the signature, for later changes to the
  same gate (decision 0214).
- Run all selected tests fresh. The rejected gate-result reuse plan
  supplies no producer or prerequisite. There is no shared pass or
  package-selection cache, and no previous summary, prior failure
  exemption, or runner-written file can authorize a later gate. Keep
  the run evidence lock and atomic summary publication. Every invocation
  that judges a commit runs its own applicable downstream checks; a later
  secrets, wiring or tamper failure cannot be bypassed by replaying a pass.

## Task 1. Select the affected head packages in the per-task gate

- [x] Add the failing root test tests/arb/gates.bats:part gate runs changed packages and their reverse dependencies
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
- [x] Add tests in `tests/arb/gates.bats` for a new package, a deleted Go
  file in an existing package, and a moved or removed package that has
  a seed and reverse dependencies visible only in the base graph.
  Assert the exact surviving head targets for each. Add a case with a
  missing terminal result for one selected importer and a case with a
  new previously passing test failure there. Require the same incomplete
  result failure and fresh isolation behavior as the ordinary Go gate,
  with no rerun for incomplete evidence. Run the root and focused cases
  before implementation and observe the selection assertions fail.
- [x] In the trusted check path after base/head validation, use the
  rename-disabled two-tree diff already used by the gates. Keep both
  sides of a move and include deletions and changes to test Go files.
  Run `go list -deps -test -json=<fields> ./...` through `run_in` on separate
  clean base and head snapshots under the ordinary test build context.
  Map changed Go paths to canonical packages using source directories
  relative to each snapshot. Seed from each revision's package graph
  (the base's places deleted files) and compute the reverse closure from the
  direct imports in the head's graph, including the seeds. Account for
  internal and external test dependencies by associating Go's test
  variants and test binaries with the packages they test. Intersect
  with the canonical main-module head packages from `./...` and pass
  a sorted, deduplicated literal argument per package. A synthetic
  test variant, standard library package, external module, or
  dependency-only package is never a test target. Add each package with a
  test file that names a changed file, or a package whose code the change
  reaches, by its import path, its directory or `./` and its last element:
  such a test builds, lists or reads Go code it does not import
  (`domain/layout` parses a file of `domain/instance`; `cmd/arbitron` builds
  `cmd/arb`). Comments and imports count too; leaving them out saves little
  and risks a miss. Check listing exit
  status, graph completeness and agreement with the ordinary package
  inventories before using a narrowed set.
- [x] Use the selected set for both expected terminal package results
  and allowed isolation reruns. Require results to be confined to that
  set on the narrowed path and keep the existing exit-status,
  completeness and baseline comparison checks. Test the pinned head on
  its own fresh snapshot with the existing runner and semaphore.
  Keep the ordinary base baseline whole when it needs to be recorded.
  Run the root alone with
  `bats --tap --filter '^part gate runs changed packages and their reverse dependencies$' tests/arb/gates.bats`.
  Require its one passing TAP result and pass the other focused cases.

## Task 2. Run the whole head suite when selection is uncertain

- [x] Add failing part-gate cases in `tests/arb/gates.bats` for whole-suite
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
- [x] Add cases for docs-only diffs, and
  for the same docs edits alongside a narrow Go change. Include a
  plan checkbox edit and a change under `docs/` matching a fallback
  pattern elsewhere. Require no test invocation or new baseline for the
  verified empty set and exact selection for the mixed case. Add a
  case with an existing explicit `named_tests` requirement outside the
  closure and prove its failing result still fails the gate.
  Run the focused cases and watch them fail on the missing fallback
  evidence, empty-set handling and required coverage.
- [x] Classify paths by tracked paths and file types in both trusted
  trees. Ignore everything under `docs/` first, unless a package embeds it; a
  Go file, `go.mod`, `go.sum` or `go.work` there is judged as anywhere else. A
  top-level `*.md` is not exempt: tests may read it.
  A symlink or submodule anywhere in either tree, an empty diff, a package of
  the base that is gone at the head, and a count of selected packages that
  cannot be confirmed all mean the whole suite. An empty selection is believed
  only when every changed path is exempt by its name.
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
- [x] Handle a verified empty selection explicitly using the existing
  `no_go_change` skip with a detail explaining that no package ran.
  Avoid a bare `go test` or unnecessary baseline recording. An
  explicit `named_tests` input still requires actual passing results
  under the existing global name check. Use the full ordinary suite
  when a scoped run cannot establish that check across packages,
  including the empty set. Run the focused tests, including a
  persistent ordinary listing failure, and the root.

## Task 3. Keep the full gate and the evidence rules unchanged

Most of this task is on the base (see the table). What is left:

- [x] Add a test in `tests/arb/gates.bats` that only the exact part
  arguments narrow the Go tests: a full gate, another `--only` list,
  ARB-fix's red arguments and the part's list without a slice key all run
  `./...`, and that the part arguments are the whole `args` of the export's
  `gates-part` node. Every suite call in it is matched with its `-count=1`.
- [x] Keep the commands, selection and evidence of every other call as they
  are. Run the existing suite unchanged as the proof.

## Task 4. Document it and ship the copy

- [x] Document the part signature, selection, fallback and evidence in the
  script header and `scripts/arb/README.md`, and what the selection cannot
  see in `scripts/arb/RESIDUAL-RISKS.md`.
- [x] Run `make arb-samples`, then
  `cmp scripts/arb/lib/gates.sh samples/_lib/arb/gates.sh`, then
  `go test ./samples/ -run TestARBSamples_Root`. Expected: an identical pair
  and a pass. Commit the copy.
- [x] Run the root alone, `bats tests/arb/gates.bats` and `make test-arb`. A
  baseline failure is recorded with `NOTE:`. Keep the changed suite green
  under decision 0143 without deleting, skipping or extending the timeout of
  any test.
