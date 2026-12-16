# ARB-fix Test-Defect Mode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** ARB-fix can fix a flaky test whose defect is in the test itself. It proves the flake at the base by repeated runs, lets the fix change only that test's file, and proves the fix by repeated green runs at the head.

**Architecture:** There are four changes:
- **Plan field and the test's file.** A new plan-frontmatter key, `test_defect: true`, is checked by slice-check. In that mode slice-check also resolves, from the trusted base, the one `*_test.go` file that defines the root test and records it as `test_file`. Every later check reads that record.
- **Repeat mode in gates.sh.** A new `--repeat` mode runs the plan's one root test 20 times, each in a fresh snapshot inside the gate container under the semaphore, and records bound evidence.
- **repro-check.sh and tamper-gate.sh.** repro-check judges test-defect red from the base's repeat evidence and kept from the head's. The tamper gate narrows its scope to `test_file` in this mode.
- **ARB-fix.** The workflow branches on the plan field: in test-defect mode it skips the reproduce doer and adds the two repeat runs. The fix and review prompts change to match.

**Tech Stack:** POSIX sh, jq, bats, shellcheck; the ARB-fix manifest is edited through MCP `workflow_update`.

**Spec:** `docs/decisions/0066-arb-fix-has-a-test-defect-mode.md` (from DR-021, answered 1A); ARB design §9 (`docs/designs/2026-11-30-arb-workflows-design.md`).

## Global Constraints

- Repeat count: exactly 20 at the base and exactly 20 at the head. Both verdicts need all 20 runs complete; an incomplete batch is insufficient evidence (refused, exit 3), never `not_reproduced` or `repeat_not_green`. Red needs at least one failure; kept needs every run to pass. The count is a constant in gates.sh, not an argument.
- Every run executes inside the gate container under the gate semaphore, on a fresh snapshot of the commit. Repeat mode refuses (exit 3) without a positive `ARB_TEST_SEM_LIMIT` from the environment; stdin never sets it.
- The fix may change only `test_file`, the one `*_test.go` file that defines the root test at the base. Any other path, test or not, fails both the tamper gate's scope and kept.
- Normal gates, the tamper gate and the cross-family review still apply in this mode.
- Scripts stay POSIX sh and shellcheck-clean. Each guard gets a bats test, and a mutation check that disables the guard must make that test fail.
- The trust model is unchanged: verdicts read only the trusted init output, the slice-check record and evidence under the trusted root, never doer-supplied stdin.

## Review Focus

1. **A run that does not end in an explicit root result** (a timeout, a build failure, the semaphore unobtainable, a skipped root, a package that fails while the root passes). It is incomplete, never a pass or a failure. A failure needs the root test's own `fail` event. A pass needs the root's `pass` and the package's `pass`. Pinned in Task 2.
2. **A root test that is a subtest, names a package outside the module, or is defined in zero or several files.** slice-check rejects it in test-defect mode. Pinned in Task 1.
3. **A fix that renames or deletes the root test.** Kept requires it still defined in `test_file` at the head, and repeat evidence for that name. Pinned in Task 3.
4. **Evidence that does not match** (another sha, base, run, runner, plan or test, or a count other than 20, or counts that do not add up). Refused, exit 3. Pinned in Task 3.
5. **A test-defect plan whose branch already has commits at red time.** Red requires HEAD to equal the base, else `not_red` with reason `not_at_base`. Pinned in Task 3.

---

### Task 1: The `test_defect` plan field and its `test_file`

**Files:**
- Modify: `scripts/arb/lib/slice-check.sh` (frontmatter read before `fm_json` normalizes it; rule 1 around lines 270–300; record and output around 450–460; header comment)
- Test: `tests/arb/slice-check.bats`

**Interfaces:**
- Produces: a slice-check record and output with `test_defect: true|false` (false when the key is absent) and, when true, `test_file` (repo-relative path at the base). With `test_defect: true` there is exactly one root test.

- [ ] **Step 1: Write the failing tests** in `tests/arb/slice-check.bats`, with fixtures whose base tree defines the root test:
  - `"test_defect: true is recorded with its test file"`: `.test_defect == true` and `.test_file == "pkg/x/x_test.go"` in output and record.
  - `"test_defect absent records false"`: `.test_defect == false`, no `test_file`.
  - `"test_defect value must be the bare word true"`: `test_defect: yes`, `test_defect: "true"` and `test_defect: [true]` each reject, detail contains `test_defect must be true`. Read the raw frontmatter line; `fm_json` strips quotes and flattens lists.
  - `"test_defect needs exactly one root_test"`: two root tests reject, detail contains `test_defect plans name exactly one root_test`.
  - `"test_defect root_test must be a top-level test"`: `pkg/x:TestA/sub` rejects (the existing rule-1 regex).
  - `"test_defect root_test package must be in the module"`: a package dir absent at the base, one with no `.go` files, and one beneath a nested `go.mod` (another module) each reject with detail `not a package of the module at the base`.
  - `"test_defect root_test must be defined in exactly one file"`: zero files, and two files defining `func TestA(`, each reject with detail `defined in exactly one _test.go file`.
- [ ] **Step 2: Run them and watch them fail:** `bats tests/arb/slice-check.bats -f test_defect`.
- [ ] **Step 3: Implement.** Resolve the file with `git ls-tree`/`git grep` against the trusted base sha (never the work tree), matching `^func <Name>(` in `*_test.go` directly in the package dir.
- [ ] **Step 4: Run** `bats tests/arb/slice-check.bats` and shellcheck. Expected: all pass, clean.
- [ ] **Step 5: Mutation check** each new guard.
- [ ] **Step 6: Commit** `feat(arb): slice-check accepts test_defect plans and binds their test file (decision 0066)`.

### Task 2: `gates.sh --repeat`

**Files:**
- Modify: `scripts/arb/lib/gates.sh` (argument parse; move `rerun_evidence` above the mode dispatch; a `repeat_mode` branch dispatched after base validation and before the `rm -rf "$EV"` at line 523; header comment)
- Test: `tests/arb/gates.bats`

**Interfaces:**
- Consumes: Task 1's record (`test_defect`, `root_tests[0]`, `plan_sha256`) through `arb_load_plan`.
- Produces: `gates.sh --init-key <k> --slice-key <k> --repeat`. It judges the work tree's HEAD with check mode's refusals. stdout and `<trusted root>/evidence/<run_id>/<HEAD>/repeat.json` are both `{head_sha, base_sha, run_id, runner, plan_sha256, root: {dir, name}, count: 20, complete, passed, failed, incomplete, semaphore_wait_seconds}`, where `runner` is the runner gates.sh actually used (as check mode records it today) and `root` is the record's `root_tests[0]` with `passed + failed == complete` and `complete + incomplete == 20`. It writes nothing else in the evidence directory and deletes nothing. Exit 0 whatever the counts; refuses (exit 3) without a `test_defect` record or a positive `ARB_TEST_SEM_LIMIT`.
- `rerun_evidence` gains a `root` field (`pass|fail|skip`) beside `pkg` and `tests`. Existing callers keep reading `pkg` and `tests` unchanged.

- [ ] **Step 1: Write the failing tests**, using the file's numbered rerun fixtures and `GO_DIRTY` (the file stubs go):
  - `"rerun_evidence reports the root's own result"`: a skipped root with a passing package gives `.root == "skip"`; a failing root gives `"fail"`. Existing rerun tests still pass.
  - `"repeat: counts explicit root passes and failures"`: fixture runs 3 and 7 fail the root → `.complete == 20, .passed == 18, .failed == 2`, and `repeat.json` equals stdout.
  - `"repeat: a skipped root, a package-only failure or a dead run is incomplete"`: one of each → `.incomplete == 3`, counted in neither passed nor failed.
  - `"repeat: each run gets a fresh snapshot"`: a marker written in run 1 is absent in run 2.
  - `"repeat: keeps the check-mode evidence"`: after a normal gates run, `--repeat` leaves `summary.json` and the tamper findings byte-identical.
  - `"repeat: refuses without a test_defect plan"` and `"repeat: refuses without a semaphore limit"`: exit 3, nothing written.
  - `"repeat: semaphore unavailable leaves runs incomplete"`: `ARB_TEST_SEM_LIMIT=1`, the slot held by the test, `ARB_TEST_SEM_TIMEOUT=1` → `.incomplete == 20`.
- [ ] **Step 2: Run them and watch them fail:** `bats tests/arb/gates.bats -f 'repeat|root'`.
- [ ] **Step 3: Implement.** Per run: `fresh`, `sem_acquire` (failure → incomplete), `run_in ... go test -json -count=1 -timeout "$GO_TIMEOUT" -run "^($NAME)\$" "$PKG"`, `sem_release`, classify by `rerun_evidence`: `root == "fail"` → failed; `root == "pass" and pkg == "pass"` → passed; anything else, or null evidence → incomplete. Write `repeat.json` atomically.
- [ ] **Step 4: Run** the whole `tests/arb/gates.bats` and shellcheck. Expected: all pass.
- [ ] **Step 5: Mutation check:** the root/pkg classification, each refusal, `fresh` per run, and the evidence-preserving dispatch order.
- [ ] **Step 6: Commit** `feat(arb): gates.sh --repeat runs a test-defect plan's root test 20 times (decision 0066)`.

### Task 3: repro-check and the tamper gate in test-defect mode

**Files:**
- Modify: `scripts/arb/lib/repro-check.sh` (both modes, header comment)
- Modify: `scripts/arb/lib/tamper-gate.sh` (scope, around lines 307–315)
- Test: `tests/arb/repro-check.bats`, `tests/arb/tamper-gate.bats`

**Interfaces:**
- Consumes: Task 1's record and Task 2's `repeat.json`.
- Produces:
  - **Evidence check, both modes:** `repeat.json` for HEAD must exist and match HEAD, the init's `base_sha` and `run_id`, the runner check repro-check already applies (lines 102–105), the record's `plan_sha256` and `root_tests[0]` (`dir`, `name`), with `count == 20` and consistent counts. Otherwise refused, exit 3. The package passed to `go test` is the base `go.mod` module path joined with `dir`.
  - **Order:** the structural checks come first and never need evidence: red's `not_at_base`; kept's changed-path set and whether the root test is still defined in `test_file`. Only then the evidence check, and `complete == 20` (else refused, exit 3, insufficient evidence). A renamed or deleted root test is therefore `not_kept`, `root_test_not_defined`, and reaches the retry path, even though every run of it was incomplete.
  - **Red:** HEAD equals `base_sha` (else `not_red`, `not_at_base`) and `failed >= 1` (else `not_red`, `not_reproduced`).
  - **Kept:** the set of paths changed in red..HEAD is exactly `[test_file]` (an empty diff, including an empty commit, is `not_kept`, `test_file_unchanged`; any other path is `not_kept`, `outside_test_file`, with `touched`); the root test is still defined in `test_file` at HEAD (else `root_test_not_defined`); `passed == 20` (else `repeat_not_green`).
  - **Tamper gate:** with a `test_defect` record, the effective scope is `[test_file]`; any other changed path is `out_of_scope`.
  - A plan without `test_defect` behaves exactly as today.

- [ ] **Step 1: Write the failing tests.** In `repro-check.bats`, seed the root test into the fixture repo before the base commit and the approved record, and write `repeat.json` evidence directly:
  - defect red: red; `not_reproduced` on 20/20 passed; `not_at_base`; refusals for missing evidence, another sha, another plan_sha256, another root, another runner, `count: 19`, counts that do not add up, `failed: 1, complete: 1, incomplete: 19`, and 20 incomplete runs; and forged stdin (evidence fields on stdin) is ignored.
  - defect kept: `root_test_not_defined` for a renamed root whose evidence is 20 incomplete runs (not exit 3); kept on `test_file` only with 20 green; `test_file_unchanged` for an unchanged HEAD and for an empty commit; forged stdin ignored; `outside_test_file` for a production file and for a sibling test file; `root_test_not_defined` after a rename; `repeat_not_green` with one failure; refusal for evidence from another sha.
  - plain plans: the existing suite passes untouched.
  - In `tamper-gate.bats`: a test-defect record with a production edit and with a sibling-test edit inside `scope_paths` each give `out_of_scope`; an edit to `test_file` alone is clean.
- [ ] **Step 2: Run them and watch them fail.**
- [ ] **Step 3: Implement**, reading evidence only from `<trusted root>/evidence/<run_id>/<HEAD>/`.
- [ ] **Step 4: Run** both bats files and shellcheck. Expected: all pass.
- [ ] **Step 5: Mutation check** for each reason and each evidence field.
- [ ] **Step 6: Commit** `feat(arb): repro-check and the tamper gate judge test-defect plans (decision 0066)`.

### Task 4: Wire ARB-fix, and update the design

**Files:**
- Modify (repo, in the same PR): the export mirror `docs/state/orchestrator/arbitron-export/ARB-fix/{workflow.json,fix.md,review.md}`, edited to the target shape; `docs/designs/2026-11-30-arb-workflows-design.md` §9 (the ARB-fix row, the plan-format notes); `docs/decisions/0066-…md` gets a "Carried out by" line.
- Modify (live, after merge): the `ARB-fix` workflow and its files, from the mirror.

Manifest changes:
- New conditional `defect-red` (`slice.test_defect` eq true): `defect` → `repeat-base`, otherwise → `pre-repro`. The `plan-ok -pass->` edge moves to it.
- New script nodes `repeat-base` and `repeat-head`: `@lib/arb/gates.sh --init-key init --slice-key slice --repeat`, with the existing `gates` node's environment copied (`ARB_GATE_IMAGE`, the cache mounts, `ARB_TEST_SEM_LIMIT=2`) and a timeout covering 20 runs. `repeat-base` → `red-check`.
- After `is-red -not_red->`: in test-defect mode, reason `not_at_base` → new end `end-not-at-base` (outcome `halt`, "a test-defect run needs a fresh branch at the base"), reason `not_reproduced` → new end `end-not-reproduced` (outcome `not_reproduced`); otherwise → `fb-repro` as today. The routing is tested by behaviour in Step 1, not by validation alone. The conditionals test the reason with `contains` against the `reasons` array.
- New conditional `defect-kept` between `gates` and `kept-check`: `defect` → `repeat-head` → `kept-check`; otherwise → `kept-check`.
- `fb-changed` text: "The last pass failed the reproducing-test check ({{kept-check.reasons}}): {{kept-check.touched}}. In a test-defect plan, change only {{slice.test_file}}, and the root test must pass 20 runs in a row."
- `fix.md`: its two rules that forbid every test edit (lines 19 and 30) become conditional: in a `test_defect` plan the defect is in the root test; change only `test_file`, never weaken what it asserts, and a review asking for that file is not a halt.
- `review.md`: its assumption that the first commit reproduces the bug becomes conditional; in a test-defect plan there is no reproduce commit, and the review judges whether the test change removes the flake without weakening the assertion.
- `mark-changed`'s failure signature becomes `test_changed {{kept-check.reasons}} {{kept-check.touched}}`, so distinct failures on the same file (for example `root_test_not_defined`, then `repeat_not_green`) stay distinct and a rescue does not stop on a false repeat (`mark.sh` treats an identical signature during rescue as terminal).
- Re-space node positions.

- [ ] **Step 1:** Edit the mirror. Create `ARB-fix-0066-draft` live from it (an ARB- name), run `workflow_validate` on it (the tool takes a saved name), then route it by behaviour: in the draft, replace `slice` (printing an explicit `test_defect: true` record, or a plain one, per case), `repeat-base`, `red-check`, `repeat-head` and `kept-check` with stub script nodes that print fixed outputs, and trigger it once per case: red with `not_at_base` must end at `end-not-at-base`; red with `not_reproduced` at `end-not-reproduced`; a plain plan's `not_red` at `fb-repro`; kept failing three times on the same file, `root_test_not_defined` twice and then `repeat_not_green`, must reach the rescue doer again on the third strike, not stop (the old signature stops there; two strikes cannot tell them apart). Then delete the draft. Expected: valid, and each case ends where stated.
- [ ] **Step 2:** Commit the mirror and design edits with Tasks 1–3: `feat(arb): ARB-fix routes test-defect plans through repeated runs (decision 0066)`.
- [ ] **Step 3 (after merge, once dev has the new scripts):** apply the mirror to the live workflow with `workflow_update` and `workflow_write_file`, then export it and check it equals the mirror.
- [ ] **Step 4: Smoke test** on the layout flake, the first real use: `test_defect: true`, `root_test: cmd/arbitron:TestLayoutQueryE2E_HistoricalRetryAfterRenameTransferDelete`, `scope_paths: [cmd/arbitron/]`. Expected: `repeat-base` shows `failed >= 1`; red; the fix is kept with 20/20; review approves; a PR opens. If the base never fails in 20 runs, the run ends `not_reproduced`: a correct outcome, recorded in the books.

---

**Delivery:** Tasks 1–3 and Task 4's repo edits go in one library PR, built by hand per bootstrap rules, with an Astra (GPT) cross-family review before merge. The live manifest and prompts change only after that PR merges and dev has the new `@lib/arb` scripts.
