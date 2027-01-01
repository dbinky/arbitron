# Test suite size and run frequency: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: use
> superpowers:subagent-driven-development to implement this plan task by task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

The owner chose subagents over ARB runs for this work (2026-12-31). "Slice" below
means one branch and one pull request. Its "root test" is the first failing test
the implementer writes. Library changes still follow 0206.

**Goal:** Cut how often ARB gates and CI run the test suite and how many
overlapping tests it holds, without weakening the final gate.

**Architecture:** Gate changes stay inside `scripts/arb/lib/gates.sh` and one new
helper that picks shell suites. Two small tools produce the evidence a pruning
slice needs. Pruning then runs in small, separately reviewed batches.

**Tech stack:** POSIX sh, bats, Go 1.25, Python 3 standard library, gremlins (Go
mutation testing).

**Spec:** [the design](../designs/2026-12-31-test-suite-size-and-frequency.md)

## Global constraints

- The full gate (whole suite, race included) still runs before review and
  publication. Only the per-task gate narrows.
- When a selection is uncertain, run everything.
- A test is removed only if the remaining tests keep its coverage **and** catch
  every planted fault the old suite caught. Judge the whole batch together.
- Protected tests need the owner's approval by name: security, authorization,
  credentials, data loss, migrations, a named past defect, a plan's root test.
- Every slice that changes `scripts/arb/lib/` also lists the matching
  `samples/_lib/arb/` copies in `scope_paths`, runs `make arb-samples`, and checks
  the pairs with `cmp` (0206).
- Slices that edit `tests/arb/gates.bats` run one at a time.
- In bats, put one assertion on each line. In `[ a ] && [ b ]`, a failing
  first check is ignored unless the line is the test's last command.
- Each task gets a fresh implementer and a fresh reviewer. Changes reach `main`
  only through a pull request with green CI.
- Subagents never touch the live server, its library, its database or its
  workflows. The controlling session does those steps.
- After a library slice merges, sync the live library with
  `scripts/arb/install-lib.sh`. Only new runs use it.
- This repository is public: no private project, person, host or address.

## Review focus

Conditions most likely to bite, each pinned by a test in the task named:

1. A script no suite names, such as one reached through a variable path: all
   suites run (Task 4).
2. A deleted or renamed script: all suites run (Task 4).
3. A misspelt package to leave out of CI: the run stops instead of testing
   everything or nothing (Task 5).
4. Two removed tests that each cover for the other: the batch is refused (Task 7).
5. A fault run that times out or cannot finish: the batch is refused (Tasks 7, 8).

## Changes from the design

These came from reading the code while planning. Approving this plan approves them.

- **The pilot is `tests/arb/epic-plans.bats`, not `gates.bats`.** The gate slices
  all edit `gates.bats`, so a pilot there would wait for every one of them.
  `epic-plans.bats` is untouched by them, has 91 tests and takes 5.3 minutes in
  CI. `gates.bats` follows once those slices merge.
- **The harden pass changes.** After a slice's full gates pass, ARB-slice asks the
  doer to add more unhappy-path tests. That feeds the growth, so Task 6 limits it
  to behavior no test checks.
- **Go faults come from gremlins directly.** The script in `samples/harden` tests
  only changed code, and a pruning slice changes no production code.
- **Shell needs a line tracer.** No shell coverage tool is in place (Task 8).
- **The parallel trial covers ARB gates only.** CI does not share the gate slots.
  If CI's shell steps still miss their target after pruning, that is a new
  decision.

## Files

| File | Responsibility | Task |
|---|---|---|
| `scripts/ops/suite-report.py` (new) | Test counts and gate share for a period | 2 |
| `scripts/arb/lib/gates.sh` | Reuse, affected Go packages, red root, affected shell suites, parallel lanes | 3, 4, 13 |
| `scripts/arb/lib/shell-suites.sh` (new) | Which shell suites a change reaches | 4 |
| `scripts/ops/go-test-rerun.sh`, `Makefile` | One `cmd/arbitron` run in CI | 5 |
| `CONTRIBUTING.md`, `AGENTS.md`, `scripts/arb/lib/preamble.md`, workflow prompts | The testing rule | 6 |
| `cmd/testprune/`, `internal/testprune/` (new) | Go pruning evidence | 7 |
| `scripts/ops/shell-prune.sh` (new) | Shell pruning evidence | 8 |

## Order

| Track | Tasks | Starts when |
|---|---|---|
| Setup | 1, 2 | now |
| Run less | 3 → 4; 5 on its own | after 1. Task 3 also waits for #425, then #452 |
| Stop growth | 6 | after 1 |
| Prune | 7 and 8 → 9 → 10, 11, 12 | after 1. Task 10 also waits for 4 |
| Parallel trial | 13 | after 4 and 10 |
| Close | 14 | after 13 |

"Run less" and "Prune" proceed side by side.

---

### Task 1: Land the design and its decisions

**Route:** a docs pull request.
**Files:** the design; this plan; new records in `docs/decisions/`, using the next
free numbers.

- [ ] Book one record for each: the pruning rule and protected list; the testing
  rule in Task 6; one `cmd/arbitron` run in CI; affected shell suites per task
  (extends 0166); the capped parallel trial.
- [ ] Each record names the owner's approval date, links the design and states its
  accepted cost.
- [ ] Run `scripts/ops/redaction-check.sh --diff origin/main`. Expected:
  `redaction-check: clean`.
- [ ] Book the owner's choice of subagents for this work, as a one-time exception to
  0096 and 0120 for its gate changes.
- [ ] Merge, so that later work can cite the records.

### Task 2: A repeatable measurement

**Slice:** `TESTS-suite-report`
**Root test:** `tests/arb/suite-report.bats:suite-report counts tests and sums gate hours for a period`
**Entry point:** `scripts/ops/suite-report.py`

**Produces:** `suite-report.py --ref <git-ref> --db <sqlite file> --from <date> --to <date>`,
printing one JSON object: `{go_tests, bats_tests, gate_hours, arb_hours, gate_share}`.

- [ ] Write the root test on a fixture repository (2 Go tests, 3 bats tests) and a
  fixture database (one 3-hour `gates-full` node, one 1-hour `doer` node, one
  gate node outside the period). Assert:

  ```bash
  [ "$(j .go_tests)" = 2 ]
  [ "$(j .bats_tests)" = 3 ]
  [ "$(j .gate_hours)" = 3.0 ]
  [ "$(j .arb_hours)" = 4.0 ]
  [ "$(j .gate_share)" = 0.75 ]
  ```

- [ ] Add `suite-report refuses a missing database` (exit 2, nothing on stdout)
  and `suite-report leaves the database unchanged` (same checksum before and
  after). Run the suite. Expected: all three fail, script missing.
- [ ] Implement with the standard library, opening the database as a
  `file:...?mode=ro` URI. Count `^func Test` in `*_test.go` and `^@test` in
  `*.bats` at the ref. Sum `node_executions` with a `completed_at`, starting in
  the period, whose workflow name begins `ARB-`. Gate nodes are `gates`,
  `gates-part`, `gates-full`, `gates-red`, `repeat-base` and `repeat-head`.
- [ ] Run the suite. Expected: 3 pass. Commit.
- [ ] After merge, record the 2026-12-23 to 2026-12-31 result in the books as the
  baseline, then one result a month.

### Task 3: Build the three approved gate cuts

**Slices, in order:** `GATES-reuse-identical-commit`,
`GATES-affected-packages-per-task`, `GATES-red-runs-named-test`. Their merged plans
hold the contracts; this task only brings them up to date.

- [ ] Wait for #425 and then #452 to merge. Both change `gates.sh`.
- [ ] Bring each plan up to date immediately before its build:
  - add `samples/_lib/arb/<file>` to `scope_paths` for each library file it
    changes that has a copy there: `gates.sh` in all three, plus `trust.sh` and
    `finalize-pr.sh` in the reuse plan. `epic-cycle.sh` has no copy;
  - add the `make arb-samples` step, the `cmp` checks and
    `go test ./samples/ -run TestARBSamples_Root`;
  - re-check line references, the race time limit and the list of trusted helpers
    against the current `gates.sh`.
- [ ] Build, merge and sync **reuse**. Then confirm on one real pull request that
  ARB-review's first gate returns the slice's full pass without running a suite.
- [ ] Build, merge and sync **affected packages**. Then confirm on one real slice
  that `gates-part` names the packages it chose and runs no race test.
- [ ] Build, merge and sync **red root**. Then change ARB-fix's `gates-red` node to
  pass `--red-root` in place of `--only build,go-tests`, by the workflow-edit
  route, and export the workflow.

### Task 4: Run only the shell suites a task reaches

**Slice:** `GATES-affected-shell-suites`
**Root test:** `tests/arb/gates.bats:part gate runs only the shell suites a change reaches`
**Entry point:** `scripts/arb/lib/gates.sh`
**Scope:** `gates.sh`, new `shell-suites.sh`, their `samples/_lib/arb/` copies,
`scripts/arb/README.md`, `tests/arb/gates.bats`, new `tests/arb/shell-suites.bats`.

**Produces:** `shell-suites.sh <snapshot dir> <suites file> <changed-paths file>`,
printing `{"mode": "some"|"all", "reason": "<text>", "suites": ["<path>", ...]}`.
Exit 0 with a result, 2 on bad input. `gates.sh` treats any failure as `all`.

**Selection rule.** File F reaches changed file C when F's text holds C's path, or
C's base name as a whole word. Follow this through files under `samples/`,
`scripts/` and `tests/`. Shared base names select too much, which is safe. The
mode is `all` when:

- a changed path reaches no suite, or is absent from the snapshot;
- a `tests/arb/*.bash` helper changed; or
- `gates.sh`, `gate-container.sh`, `gate-seccomp.json`, `trust.sh`, either
  `tamper-gate.sh` or `shell-suites.sh` changed.

Changes outside those three directories are ignored: they do not trigger this gate
today.

- [ ] In `tests/arb/shell-suites.bats`, write one failing test per row:

  | Test title | Change | Expected |
  |---|---|---|
  | `a changed suite selects itself` | `tests/arb/a.bats` | some: `a.bats` |
  | `a script selects the suites that name it` | `scripts/x.sh`, named in `a.bats` | some: `a.bats` |
  | `a script reached through another script is followed` | `y.sh`, named in `x.sh` | some: `a.bats` |
  | `a script no suite names selects all` | `scripts/z.sh` | all |
  | `a deleted script selects all` | path absent from the snapshot | all |
  | `a shared helper selects all` | `tests/arb/helpers.bash` | all |
  | `one unmapped path among mapped ones selects all` | `x.sh` and `z.sh` | all |

- [ ] Write the root test in `gates.bats`: two suites and a script only the first
  names. Run the part arguments and assert the bats stub was called for the first
  suite only, and that `gates.scripts.detail` names it and the reason. Run the full
  arguments on the same commit and assert both suites ran.
- [ ] Add `part gate runs every shell suite when the selector fails`, with a
  selector that exits 1. Assert both suites ran.
- [ ] Run the new tests. Expected: they fail because the selector is missing.
- [ ] Implement the selector. Call it from the `scripts` gate only for the part-gate
  signature that Task 3's affected-packages slice recognizes.
- [ ] Add `shell-suites.sh` to the trusted helpers the reuse version hashes. Extend
  the test `reuse checks every trusted gate helper` to change it and expect a miss.
- [ ] Run both suites, then `make arb-samples` and `cmp`. Expected: all pass, pairs
  identical. Commit, merge and sync.

### Task 5: Run `cmd/arbitron` once in CI

**Slice:** `CI-one-browser-package-run`
**Root test:** `tests/arb/ci-test-timeout.bats:the CI go test run leaves the browser packages to test-render`
**Entry point:** `scripts/ops/go-test-rerun.sh`
**Scope:** `Makefile`, `scripts/ops/go-test-rerun.sh`,
`tests/ops/go-test-rerun.bats`, `tests/arb/ci-test-timeout.bats`,
`cmd/arbitron/layout_build_test.go`.

**Produces:** a repeatable `-except <./package>` flag, valid only with `./...`. It
expands `go list ./...` and removes the named packages.

- [x] **Before dispatch, prove nothing is lost.** Compared both runs in the green CI
  log for `cc3a663d`. Of the tests in the two packages, exactly five pass only
  without a browser: the `TestBrowserGate_*` tests, which skip themselves when a
  browser is required. Every other test also passes in the browser run.
- [ ] Keep those five. After the `go-test-rerun.sh` line, `test-go-fresh-ui` also
  runs `go test -timeout 60m -run '^TestBrowserGate_' ./adapter/renderreview/ ./cmd/arbitron/`.
  Add `the CI go test run keeps the tests that need no browser` to
  `ci-test-timeout.bats`, asserting that exact line.
- [ ] Write the root test: `make -n -o check-ui-fresh test-go-fresh-ui` prints
  exactly `scripts/ops/go-test-rerun.sh -timeout 60m -except ./adapter/renderreview -except ./cmd/arbitron ./...`,
  and `make -n -o ui test-render` still names both packages.
- [ ] In `tests/ops/go-test-rerun.bats`, add:
  - `-except leaves the named package out and runs the rest`;
  - `-except with an unknown package exits 2 before any test runs`;
  - `-except without ./... exits 2`;
  - `-except stops when go list fails`.
- [ ] Run them. Expected: all six fail.
- [ ] Implement the flag and change the recipe. Update the exact recipe strings in
  `ci-test-timeout.bats` and `layout_build_test.go`, keeping every test title and
  the check that the Go run comes before the browser run.
- [ ] Run both suites and
  `go test ./cmd/arbitron/ -run '^TestLayoutBuild_' -count=1`. Expected: pass.
  Commit. `make test` stays `go test -timeout 30m ./...`.
- [ ] After merge, compare the next green CI run's length with 124 minutes.

### Task 6: Replace the testing rule

**Rule text, used word for word:**

> Write the failing test first. Write one test per distinct behavior, at the
> cheapest level that can catch its failure. Cover failures and edge cases that
> behave differently; put variations of one behavior in a table. Before adding a
> test, look for an existing one to extend.

- [ ] **Docs:** put it in `CONTRIBUTING.md` step 2 of "Making a
  change", and in `AGENTS.md` under "Working Practices" in place of the "Add tests
  near the package you change" line. Keep "Add tests next to the package you
  change" in both.
- [ ] **Slice `TESTS-rule-in-preamble`:** root test
  `tests/arb/preamble.bats:the preamble states one test per distinct behavior`,
  entry point `scripts/arb/lib/preamble.md`. Assert that the preamble, with line
  breaks collapsed, contains the rule. Replace its "Strict TDD" line, keep the
  `ARB-ALLOW` text, run `make arb-samples` and sync.
- [ ] **Workflow edits (workflow-edit route),** then export each workflow:
  - ARB-slice `pass.md`: replace the "Strict TDD" line with the rule.
  - ARB-slice `plan-critic.md`, item 3: add "Does any planned test repeat a behavior
    an existing test already checks?"
  - ARB-review `review.md`, lens 9: add "A test that repeats another test's behavior
    at the same or a higher level is a finding to merge, not a must-fix, unless it
    hides a missing check."
  - ARB-slice's harden instruction becomes: "Check the slice's tests. The plan is
    complete and its full gates pass. Read the diff from {{init.base_sha}}. Add a
    test only for a behavior this slice added that no test checks, extending an
    existing test where one fits. If there is none, change nothing and say so.
    Change production code only if a new test exposes a real defect, in the smallest
    way. Do not change the plan file."
- [ ] Confirm that a harden pass with no commit goes on to review. With reuse live
  (Task 3), its gate returns the existing pass.
- [ ] Validate the edited workflows and check one new slice's prompts for the rule.

### Task 7: Evidence for pruning Go tests

**Slice:** `TESTS-go-prune-evidence`
**Root test:** `internal/testprune:TestRun_RefusesABatchThatLosesCoverage`
**Entry point:** `testprune.Run`

**Produces:** `func Run(args []string, stdout, stderr io.Writer) int` in
`internal/testprune`, called by `cmd/testprune/main.go`:

- `testprune overlap -pkg <./dir>`: runs each top-level test alone with coverage.
  Prints `{tests, greedy_keep, unique, same_footprint, failed_alone}`, all lists of
  test names except `same_footprint`, a list of lists.
- `testprune check -pkg <./dir> -remove <file>`: compares the coverage of the
  whole package with and without the batch. Prints `{removed, lost_blocks}`.
- `testprune faults -before <gremlins json> -after <gremlins json>`: prints
  `{lost, incomplete}`, each a list of `file:line:col mutator`.

Exit codes for all three: 0 safe, 1 refused, 2 bad input or a run that could not
finish.

- [ ] Write the root test on a fixture module in a temporary directory: `A` and `B`
  both cover one branch and `C` covers another. Removing `A` returns 0. Removing `A`
  **and** `B` returns 1 with that branch in `lost_blocks`.
- [ ] Add table tests:

  | Case | Exit |
  |---|---|
  | a name in the batch that is not a test in the package | 2 |
  | a package whose tests fail before removal | 2 |
  | a mutant killed before and lived after | 1, in `lost` |
  | a mutant killed before and timed out, uncovered or missing after | 1, in `incomplete` |
  | a mutant that lived before | 0, ignored |

- [ ] Run `go test ./internal/testprune/`. Expected: build failure, `Run` undefined.
- [ ] Implement. `check` uses `go test -coverprofile` with an anchored, escaped
  `-skip` expression. `overlap` builds one test binary and runs at most 3 tests at a
  time.
- [ ] Run the package tests and `go vet`. Expected: pass. Commit.

### Task 8: Evidence for pruning shell tests

**Slice:** `TESTS-shell-prune-evidence`
**Root test:** `tests/arb/shell-prune.bats:check refuses a batch that loses a covered line`
**Entry point:** `scripts/ops/shell-prune.sh`

**Produces:**

- `shell-prune.sh check [--with <suite.bats>]... <suite.bats> <remove-file>`: the
  remove file holds one exact test title per line. Prints
  `{removed, lost_lines, untraced}`, lines as `file:line`.
- `shell-prune.sh faults [--with <suite.bats>]... [--jobs N] <suite.bats>
  <remove-file> <patch-dir>`: applies each `*.patch` alone in a fresh clone and runs
  the batch on its own. Then it runs the `--with` suites and, only if none of them
  caught the patch, the main suite without the batch. It never runs the whole main
  suite with a patch. A catch counts only if the same tests fail again on their own,
  and pass on their own without the patch. It prints:
  - `lost`: patches the batch caught and no kept test did;
  - `not_caught_before`: patches that neither the batch nor a kept test caught. It is
    put together from those separate runs, not seen in one run of the old suite;
  - `not_caught_by_batch`: patches no test of the batch caught;
  - `unproven`: tests of the batch that caught no patch;
  - `incomplete`: patches that did not apply, or with a run that did not finish or
    proves nothing;
  - `caught_by`: the kept tests seen to catch each patch. It can be partial, since the
    main suite is skipped once a `--with` test has caught the patch.

Exit codes match Task 7. An entry in any list but `caught_by` refuses the batch.

**Tracing.** Put an `sh` wrapper first on PATH that runs
`bash --posix -x` with `BASH_XTRACEFD` and
`PS4='+${BASH_SOURCE}:${LINENO}:'`. The suites' `isolate_path` helper links whatever
`sh` is on PATH, so it picks up the wrapper. The traced run must give every test the
same result as the untraced one; otherwise exit 2. A script run directly through its
`#!` line is not traced, so its behavior needs a fault patch.

- [ ] Write the root test on a two-branch fixture script: tests `a1` and `a2` cover
  one branch, `b` the other. Removing `a1` exits 0. Removing `a1` and `a2` exits 1
  with that branch's line in `lost_lines`.
- [ ] Add tests: an unknown title exits 2; a test whose result changes under tracing
  exits 2; a patch caught only by a removed test exits 1, in `lost`; a patch that
  does not apply, or a run past its time limit, exits 1, in `incomplete`; the
  caller's tree is unchanged after every command.
- [ ] Run the suite. Expected: all fail, script missing.
- [ ] Implement, with `shellcheck` clean, and commit.
- [ ] Run `check` on `tests/arb/epic-plans.bats` with an empty remove file. Expected:
  exit 0. If tracing changes any result, stop and bring the options to the owner
  before Task 9.

### Task 9: The pruning pilot

**Slice:** `PRUNE-01-epic-plans`
**Root test:** an existing test in `tests/arb/epic-plans.bats` that is staying and
drives `scripts/arb/lib/epic-plans.sh`.

**The batch procedure (Tasks 10 to 12 reuse it):**

The order matters, because both tools judge the commit that is checked out:

1. Commit any merged tests and the fault patches first.
2. Run the evidence at that commit, while the removed tests still exist.
3. Record the commit's SHA with the evidence.
4. Make a commit that only removes the listed tests.

- [ ] **Candidates.** List tests that add no unique coverage, plus near-copies.
  Group them by the behavior they check. Mark protected tests and take them out.
- [ ] **Choose.** For each group, keep the cheapest test that catches the failure,
  or merge the cases into a table that keeps each case's name and assertions. At
  most 40 removals in a batch.
- [ ] **Faults.** For shell, write at least one patch for each guard and exit path
  the removed tests exercise, in `docs/evidence/pruning/<slice>/`. For Go, run
  `gremlins unleash <package> --output <file>` before and after, using
  `--exclude-files` to keep to the source files the removed tests cover. If that
  takes over 4 hours, shrink the batch. Record the commit each report was made at,
  and confirm with `git diff` that the production files are identical in the two.
  If a mutant times out afterwards, rerun with a larger `--timeout-coefficient`.
- [ ] **Evidence.** Run `check` and `faults` on the whole batch. Expected: exit 0 from
  both. Return any test behind a loss to the suite and run both again.
- [ ] **Record.** In `docs/evidence/pruning/<slice>/README.md`, list each removed
  test, what still checks that behavior, the evidence and the SHA it was run at.
- [ ] **Remove.** Delete the listed tests in a commit that changes nothing else.
- [ ] **Review.** A fresh reviewer checks every removal against that record, reruns
  `check` and `faults` at the recorded SHA, and checks that the removal commit
  removes only the listed tests. Name any protected test to the owner first.
- [ ] **Report** tests before and after, suite minutes before and after, faults
  planted, tests returned, and the hours the batch cost.

**The pilot's direction (owner, 2026-12-31).** Choosing the batch showed that
`epic-plans.bats` has few duplicates: 1 plain removal and 11 merges in 91 tests. Its
time goes to about 245 full runs of `epic-plans.sh`, about 110 of which only show
that `plan-strict.pl` refuses a plan. So the pilot moves those cases down a level:

- [ ] **9a. Evidence across suites.** `shell-prune.sh check` and `faults` take
  `--with <suite.bats>`, a suite whose tests count as kept. For each patch, `faults`
  runs only the batch, then the `--with` suites, and the rest of the main suite only
  if no kept test has caught the patch yet. It can run several patches at once.
- [ ] **9b. The move.** `tests/arb/plan-strict.bats` drives `plan-strict.pl` directly,
  with a table for each kind of refusal. `epic-plans.bats` sends the
  same tables through the full script in a few batched runs, which prove that each plan
  reaches the reader as committed and is reported as read, and that a refusal stops
  `slice-check` from running. Protected
  tests stay where they are. Merges A, B and J go ahead. Test 7 stays: in no other test
  does a passing round follow a passing one.

- [ ] For the pilot, send that report to the owner. **Do not start Task 10, 11 or 12
  until the owner says to continue.**

### Task 10: Prune the other shell suites

Use Task 9's procedure, one suite per slice, in order of minutes in the last CI log:

| Suite | Tests | Minutes | Note |
|---|---|---|---|
| `tests/arb/gates.bats` | 345 | 11.2 | after Task 4; several batches |
| `tests/arb/epic-cycle.bats` | 160 | 5.7 | after Task 3's reuse slice |
| `tests/arb/epic-publish.bats` | 64 | 3.4 | |
| `tests/arb/arb-admission.bats` | 76 | 3.0 | |
| `tests/arb/finalize-pr.bats` | 67 | 3.0 | after Task 3's reuse slice |
| `tests/ops/promote-drain.bats` | 18 | 6.9 | CI only; make its waits shorter before removing tests |
| `tests/ops/promote-prod.bats` | 194 | 4.8 | CI only; many protected tests |
| `samples/_lib/tamper-gate_test.bats` | 244 | 0.8 | little time to gain; mostly protected |

- [ ] The last three are outside `tests/arb`. Give each slice a root test in
  `tests/arb` that drives the same script through its real entry point, reusing one
  that exists. For the `tests/ops` pair, run the suite by hand on the final commit
  and attach the result, because ARB gates do not run `tests/ops`.
- [ ] After each batch, re-rank the rest from the latest CI log. Stop on a suite when
  a batch saves under 30 seconds or removes fewer than 5 tests.

### Task 11: Prune `cmd/arbitron`

- [ ] **Blocks every Go batch.** Make `testprune check` measure coverage across the
  module (`-coverpkg`), and run gremlins so that each mutant meets the tests of the
  packages that depend on it. Today both see one package, so a test that is the
  only check of another package's code looks safe to remove. Also refuse a kept test
  that skips only once the batch is gone, as `shell-prune.sh check` does.
- [ ] Run `testprune overlap -pkg ./cmd/arbitron`, with a browser, when the host is
  quiet. Split it across several sessions if needed.
- [ ] For each of the 40 slowest tests, find the lower-level tests of the same
  behavior. Record "same failures caught lower down", "only wired here" or "slow for
  a fixable reason".
- [ ] Bring that list to the owner before the first batch. Then use Task 9's
  procedure, keeping at least one end-to-end test for each wired path. Fix slow
  fixtures and waits in their own slices, without removing tests.

### Task 12: Prune the core packages

- [ ] **Blocks every Go batch.** Confirm that Task 11's first step has merged:
  module-wide coverage in `testprune check`, and gremlins running the tests of
  dependent packages. Without it, a test that is the only check of another
  package's code looks safe to remove.
- [ ] Use Task 9's procedure on `domain/engine`, then `domain/workflow`, then
  `adapter/http`, starting with tests that share an identical coverage footprint.
- [ ] Do not report time saved as the benefit. Report tests and lines removed.
- [ ] Stop on a package when a batch removes fewer than 10 tests.

### Task 13: Trial parallel shell suites in ARB gates

**Slice:** `GATES-parallel-shell-suites`
**Root test:** `tests/arb/gates.bats:scripts gate runs suites in parallel lanes and reports them in order`
**Entry point:** `scripts/arb/lib/gates.sh`

**Produces:** `ARB_SHELL_JOBS`, 1 to 4, default 1. Anything else is refused before
any suite runs.

- [ ] Write failing tests:
  - the root test: with 3 jobs, two stub suites are running at once, and
    `bats.log` lists the suites in name order;
  - a failing suite fails the gate, and the other suites still finish;
  - with every slot taken, the suites still run, one at a time;
  - a signal stops every lane;
  - 0, 5 and `x` are refused.
- [ ] Implement. Lane 1 runs without a slot, as today. Each extra lane must take a
  free shared slot without waiting, and releases it when it ends. Each suite gets
  its own snapshot, temporary directory and log. In the gate container each suite
  already has its own ports and locks.
- [ ] Merge with the default at 1 and sync.
- [ ] Trial: one week at 1, then one week at 3. Compare the gate time per run, slot
  wait, flaky results and overlapping gates.
- [ ] Keep 3 only if median gate time falls, total slot wait does not rise and flaky
  results per gate do not rise. Otherwise set it back to 1. Record the result.

### Task 14: Measure against the targets

- [ ] After eight comparable days, run `suite-report.py` and read the latest green CI
  log.
- [ ] Report to the owner against the design's targets:

  | Measure | Before | Target |
  |---|---|---|
  | Gate share of ARB node time | 90% | 60% or less |
  | CI shell steps | 67 min | 30 min or less |
  | Escaped regressions a removed test would have caught | none recorded | 0 |

- [ ] For any missed target, name the largest remaining cost and propose one next
  step. Do not extend pruning without the owner's approval.
