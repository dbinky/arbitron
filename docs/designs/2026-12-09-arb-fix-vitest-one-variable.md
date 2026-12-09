# ARB-fix for the dashboard: a Vitest reproduction changes one variable

Status: draft for cross-family review (2026-12-09). Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §§4, 9. Decisions: [0032](../decisions/0032-arb-fix-reproduces-dashboard-bugs.md), [0034](../decisions/0034-evidence-gates-assume-a-fallible-doer.md), [0035](../decisions/0035-vitest-reproduction-changes-one-variable.md), [0036](../decisions/0036-shipped-means-in-the-production-build.md), [0037](../decisions/0037-fix-wiring-reverts-the-entry-module.md), [0038](../decisions/0038-vitest-check-rebuilt-from-main.md). Decision request: [DR-012](../decision-requests/DR-012.html).

## Why

ARB-fix fixes a bug test first. The doer commits a test that fails (red),
then a fix that makes it pass without editing it (kept). Scripts judge both
steps. For Go the check has been short and stable: it fixes which files
each commit may touch and lets the run decide.

The first Vitest check (#82) instead compared runs of trees that differed in
more than the fix, then tried to prove that the other differences did not
matter. That needed a complete list of what a Vitest run can read, a stable
identity for a case across commits, and proof that an isolated run was
isolated. Sixteen cross-family review rounds found 117 must-fix holes in
those three jobs, and the count per round did not fall. DR-012 records the
history. The owner chose to rebuild the check on the Go check's idea: only
one variable, the shipped code, may differ between the red run and the
kept run.

## Scope

This note covers the Vitest part of `@lib/arb/repro-check` for **ARB-fix
roots under `dashboard/`**. It covers:

- the red and kept checks;
- the line between shipped and test-side files;
- the wiring check for ARB-fix;
- what carries over from #82.

Out of scope:

- Go roots, which keep their current rules.
- The wiring probe for feature slices (decision 0033). Their entry may be a
  new module, so there is nothing to revert. The probe stays as it is.
- Whether the test describes the reported bug. That stays the judge's call.

## The rule

Three commits matter: `base` (the branch point), `red` (the last commit of
the reproduction) and `head` (the fixed tip). The plan names the root test
files and, for ARB-fix, one `entry_module`.

### Shipped and test side (0036)

A file under `dashboard/` is **shipped** when it is a module in the graph of
the production `vite build`. The check builds both `base` and `head` and
takes the union of their module lists. The union is needed because a fix
may add a new shipped module, which exists only in the head build. Every
other file under `dashboard/` is **test side**: tests, helpers, fixtures,
testdata, snapshots, setup files and config.

The module list comes from a plugin the gates add to the production build.
In `generateBundle` it reads each chunk's `moduleIds` and
`this.getModuleIds()`, keeps the ids that are existing repository files,
and writes them repository-relative. The build is one the embedded-dist gate
already makes, so the cost is one extra output file.

Outside `dashboard/`, a path is shipped only if it is the generated
`adapter/dashboard/dist`, which the embedded-dist gate checks against the
source. Any other non-dashboard path in a dashboard fix is refused, as it is
today.

### Red (0035)

1. `base..red` changes only test-side files.
2. At `red`, `npx tsc --noEmit --noCheck false` passes.
3. Each root file runs alone three times, with the same command and a fresh
   snapshot each time. In every run, at least one of its cases fails inside
   its own callback.

Because nothing shipped changed, the red tree runs the new test against
`base`'s shipped code by construction. No base run is needed.

A failure counts only when it comes from the case's callback. A throwing
`beforeEach`, a collection error, an import error, a skipped or todo case,
or an `it.fails` inversion does not count. The reporter's case join from
#82 provides this: each case joins exactly one reporter record with its
state, its attempt count and where its failure came from.

### Kept (0035)

1. `red..head` changes only shipped files, plus `adapter/dashboard/dist`.
2. At `head`, each root file runs alone three times with the same command.
   Each run exits 0, every case passes, and every case passes on its first
   attempt.

Nothing on the test side can change between the red runs and the kept runs.
So whatever the test reads, and however it reads it, the only thing that
can cause the flip is the shipped change.

### Wiring for ARB-fix (0037)

A third tree is `head` with only the plan's `entry_module` restored to its
`red` version. Each root file runs there alone three times. Every run must
fail, with at least one case failing inside its own callback.

This shows that the planned module's change is necessary. It does not show
that it is sufficient: a fix may also need changes elsewhere, and that is
allowed. If `entry_module` does not exist at `red`, the check refuses the
slice with a message that ARB-fix reproduces bugs in existing code.

## What this removes from #82

These were all added to answer "did the test read something that changed?"
or "is this the same case?". Under the rule above, neither question
arises, so they go:

- the config-phase recorder and its READ/PROBE/COPY/DIR hooks;
- the module-graph input reduction (`ARB_VT_ALONE_JQ`);
- the static source scanner;
- the base run and the alone-run records;
- donors, title rules and the foreign-case rule.

## What carries over from #82

These pieces from branch `arb/vitest-repro` (head 087c8221) are ported with
their tests:

- **The snapshot runner.** Each run starts from a fresh copy of the commit's
  tree, so one run cannot prime the next.
- **The reporter's case join.** Each case gets its state, its attempt count
  and where its failure came from, and must match exactly one record.
- **Forced semantic `tsc`.** `--noCheck false` stops a config from turning
  type checking off.
- **Reserved names.** A repository file may not use the names of the
  gates' injected modules.

## How each review family fares

DR-012 grouped the 117 findings into five families. For each one, the
rebuild's tests include at least one case built from a real finding.

| Family | Under the new rule | Test case (bats, `repro-check`) |
|---|---|---|
| Inputs: an expected file read via `?raw`, a glob, a symlink, a setup file or a plugin hook | Any change to it beside the fix is a test-side change in `red..head`, so it is refused. How the test reads it no longer matters. | A fix that also edits a fixture read through `import x from './golden.json?raw'` is refused by kept rule 1. |
| Case identity: renumbered rows, a prepended failing row, duplicate titles, a case moved from another file | Nothing is matched across commits. Red asks whether some case failed in its body; kept asks whether every case passed. | A root with two cases of the same title, one failing at red, passes red. At head, one still failing is refused by kept rule 2. |
| Isolation: concurrency, case-level retry, a timer firing in the next case, a hook widening `include` | Every run uses the same command and the same repository config on both sides. Three runs per side observe a flake instead of reasoning about it. | A case that passes on its second attempt at head is refused (first-attempt rule). A case that fails one red run in three is refused. |
| Wiring probe: a stubbed entry, a regenerated entry, a second file in the run | For ARB-fix the probe is replaced by the revert tree. | A fix whose `entry_module` change is cosmetic, with the real change elsewhere, is refused because the root still passes with the entry reverted. |
| Tests of the check: fixtures that could not come from their commits, ignored exit statuses | Each test builds real commits in a temporary repository and asserts the check's exit status and message. | Every case above runs against real commits; a mutation pass flips each guard and expects a failing test. |

## Evidence from the spike (2026-12-08)

The spike was run against the dashboard on `main` before this note.

### Classifier

The build-graph rule and the path rule from #82 were compared on the 283
files under `dashboard/` (excluding `node_modules`).

| | Build: shipped | Build: not shipped |
|---|---|---|
| **Path rule: shipped** | 99 | 5 |
| **Path rule: not shipped** | 42 | 137 |

- **The 42 the path rule missed** are shipped, and the build is right. They
  are CSS modules, `theme.css`, `index.html`, `render.html` and the JSON
  contracts. Under the path rule, a fix could not have touched them, and
  red could have edited them beside the test.
- **Two of the 5:** `InstanceRow.tsx` and `OriginBadge.tsx` are dead code
  that only tests import. Test side is correct for them.
- **Three of the 5** are type-only files that the build erases:
  `src/api/types.ts`, `src/graph/types.ts` and `src/vite-env.d.ts`. See the
  first open point below.

### Replay of past fixes

The 36 dashboard fix commits on `main` were listed. 28 of them touch both
tests and non-tests. Each candidate was replayed under the new rule: the red
tree is the fix's parent plus the commit's test-side files. Each root ran
three times at red and three times at the fix with the JSON reporter.
Fourteen replays completed:

- **10 accepted:** red failed three times in a case body and head passed
  three times. The commits are e4ecf6c6, d9cf7bc4, 82b2364b, a8b02949,
  a2e96f7e, 55f0ce9e, 6774d6ac, 68599a23, 03b4924c and 011da63a.
- **2 refused at red, correctly by the rule:** 43543009 and bef90f7f. Their
  tests import a module the fix creates, so red fails at import, not in a
  case body. Under ARB-fix the doer would reach the bug through the
  existing module instead.
- **2 refused at red as not reproductions:** 3fe2c5e2 and 32511e34. The new
  test already passes against the old code. These commits added coverage
  beside a fix but did not reproduce it.

### Wiring

The revert tree was tried on two accepted fixes, restoring one changed
shipped file at a time:

- **d9cf7bc4:** reverting `HierarchyRows.tsx` or `useRunHierarchy.ts` makes
  the root fail. Reverting its `.module.css` leaves it passing.
- **03b4924c:** reverting `loopEdgeRouting.ts`, `ArbitronNode.tsx` or
  `useGraphLayout.ts` makes the root fail. Reverting `LoopBackEdge.tsx`,
  `ArbitronNode.module.css` or `WorkflowReview.tsx` leaves it passing.

So the revert separates the modules the root depends on from those it does
not. A plan that names a style-only file as `entry_module` would be
refused.

## Residuals for the judge

These are what the scripts do not prove. The judge's prompt names each one:

- the test describes the reported bug;
- the test is not weak, for example asserting against a shipped constant
  that the fix also changes (a file both shipped and read as an
  expectation);
- flakes rarer than three in three;
- a red failure that predates the bug but that the fix also cures.

## Open points for review

1. **Type-only files.** Under 0036 as written, erased type-only files are
   test side. So a fix that changes an interface in `src/api/types.ts`
   beside its implementation is refused by kept rule 1. Changing them cannot
   change a run's outcome, because they are erased before anything runs,
   and `tsc` checks both trees. The proposal is to let erased type-only
   files change on either side. Until the owner answers that as a decision
   request, the check applies 0036 as written and refuses such fixes, which
   fails closed.
2. **Build configuration in red.** 0035 lets red change config, which is
   test side. A red commit that changes the build's configuration (the
   `vite.config` build options, `package.json`, the lockfile, `tsconfig`)
   could pull a test-side file into the head build. That would make the
   file count as shipped, so the fix could edit it. The proposal is that
   red may not change files that configure the production build, and that
   such a change is a gap, as a Vitest config change already is. This
   narrows 0035, so it goes to the owner as a decision request too.
3. **Cost.** Each check makes nine alone runs: three red, three kept and
   three revert. In the replay each run took seconds. They run under the
   gates' test semaphore like every other gate run.

## Build order

1. A new branch from `main`. Port the carried-over pieces with their tests.
2. Add the shipped-module plugin and the classifier, with tests built from
   the spike's 42/5 disagreements.
3. Add the red, kept and revert-tree checks, with the family cases above.
   Write each test red first, then mutation-check each guard.
4. Review by a model family other than the author's.
5. Close #82 with a pointer to the new PR, and keep its branch.
6. Run ARB-fix on the three dashboard flakes (decision 0032).
