# ARB-fix for the dashboard: a Vitest reproduction changes one variable

Status: draft, trimmed after Astra round 2 (2026-12-09): identity and same-reason checks move to the judge.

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

### Three kinds of file

Every changed path under `dashboard/` is one of three kinds.

- **Build inputs** decide how the production build is made and which
  dependencies it uses: `package.json`, `package-lock.json`, every
  `vite.config.*` and the local files it imports, every `tsconfig*.json`,
  every `.env*` file, and every local script the production build command
  runs (for example `scripts/build-font-coverage.mjs`) with the files those
  scripts read. They may change on neither side. A fix that needs
  one changed stops as a gap. This narrows 0035, which let red change
  config, so it goes to the owner as a decision request (see "Open
  points"). Until then the check applies the narrower rule, which fails
  closed.
- **Shipped** files are part of the production dashboard (0036): a module
  in the graph of the production `vite build`, an asset that build emits
  (by its original file name), or any file under `dashboard/public/`, which
  Vite copies without an import. A module id with a query suffix
  (`schema.json?raw`) counts as its backing file. The list is the union of
  the base, red and head builds, so a new shipped module counts, and so
  does a file only red's build reads (a sample a glob picks up).
- **Test side** is everything else under `dashboard/`. Some files are test
  side by name, whatever the graph says: the plan's root files, test and
  spec files, the setup files the Vitest config names, and anything under
  `testdata/`, `fixtures/`, `__snapshots__/` or `test-utils/`. If any of
  the base, red or head builds reads one of these, the check refuses: a
  red edit to it, and a head import that pulls it in.
- **Two blunt refusals** close what the module list cannot see:
  - **Symlinks.** Any change under `dashboard/` that adds, removes or
    retargets a symlink is refused, on either side. Vite resolves links to
    their real paths, so a link can change what runs while appearing in no
    module list and leaving production bytes equal.
  - **HTML references.** Every local path that a production HTML entry
    references (`src`, `href`, and the like) at base, red or head counts as
    shipped, whether Vite emits it or inlines it. The entries are the ones
    the Vite config lists as build inputs (today `index.html` and
    `render.html`), read from each of the three builds. So a fixture first
    referenced from either page at head is refused, like any head import of
    a named fixture.

Outside `dashboard/`, a path is allowed only if it is the generated
`adapter/dashboard/dist`, which the embedded-dist gate checks against the
source. Any other non-dashboard path in a dashboard fix is refused, as it is
today.

The module list comes from a plugin the gates add to the production build.
In `generateBundle` it reads each chunk's `moduleIds`,
`this.getModuleIds()` and each emitted asset's original file names. It
keeps the ids that resolve to existing repository files and writes them
repository-relative. Building `base`, `red` and `head` costs three
production builds per check. Missing or unreadable build evidence refuses the check.

**When the list is final.** The head build exists only once the fix is
committed. So the red check is provisional: at red it classifies
`base..red` against the base build. Kept then rechecks **both** diffs,
`base..red` and `red..head`, against the final union. The recheck is
bound to the recorded `base`, `red`, `head` and plan hash. A file the
fix's imports pull into the build after red edited it is caught there.

### One run, one file, one attempt

Every isolated run the check makes (red, kept and revert) is the same. The
full dashboard gate at red (red rule 4) collects every test file, as it
always does.

- The root file runs alone, from a fresh snapshot of the commit, with
  `--retry=0`.
- The reporter's record must list exactly the root file as collected, and
  no file with zero cases.
- Every collected case ends passed or failed; none is skipped, todo or
  pending.
- Cases are joined by Vitest's run-local task id, never by title. Each
  case gets its state, its attempt count and where its failure came from.
- A credited result, pass or fail, must come on the first attempt.

Three runs of each tree filter out common flakes, not all of them. A test
that depends on timing can fail at red under load and pass at head on an
idle worker. The scripts record each run's outcome, including mixed
outcomes across gate retries, for the judge.

### Red (0035)

1. `base..red` changes only test-side files.
2. Red's production build output is byte-identical to base's (the whole
   `vite build` output directory, built clean under the same conditions).
   This is the direct form of "red changes nothing shipped", and it catches
   what a path classifier can miss: a retargeted symlink, an asset Vite
   inlines into the HTML, a sample a production glob picks up. A
   difference refuses red.
3. At `red`, `npx tsc --noEmit --noCheck false --listFiles` passes, and its
   file list includes every root file. A root that `tsconfig` excludes is
   refused.
4. The full dashboard gate at `red` collects each root file and fails it.
5. Each root file runs alone three times. Every time, at least one case
   fails inside its own callback. The check records `F_red`: each failing
   case's title and the line in the root file where its failure was
   raised.

Because nothing shipped changed, the red tree runs the new test against
`base`'s shipped code by construction. No base run is needed.

A failure counts only when it comes from the case's callback. A throwing
`beforeEach`, a collection error, an import error, a skipped or todo case,
or an `it.fails` inversion does not count.

### Kept (0035)

1. `red..head` changes only shipped files, plus `adapter/dashboard/dist`.
   The dist must change: a fix whose production build is byte-identical to
   red's has not changed shipped behaviour.
2. Kept rechecks both diffs against the final union (above).
3. At `head`, `tsc` passes and includes every root file, as at red.
4. Each root file runs alone three times. Each run exits 0, and every case
   passes on its first attempt.

Whether a row that failed at red still runs at head, or was replaced by a
different input under the same title, is left to the judge (see
"Residuals"). A script rule for it either accepts substitutions or refuses
legitimate fixes that grow a table.

### Wiring for ARB-fix (0037)

1. `entry_module` must exist at `red`, and its content must differ between
   `red` and `head` (any byte; the behavioural evidence decides whether the
   change matters). If it does not exist at red, the check refuses the slice with a message that ARB-fix reproduces bugs
   in existing code.
2. A third tree is `head` with only `entry_module` restored to its `red`
   version. `tsc` must pass there. A mixed tree that does not type-check
   is inconclusive, and the check refuses.
3. Each root file runs alone there three times. In every run, at least one
   case fails inside its own callback. The scripts record each failure's
   title, line and message beside `F_red`; no script compares them across
   trees. Whether the revert reproduces the red failure, rather than
   breaking something else, is the judge's call (see "Residuals").

With the judge's comparison, this shows that the planned module's change is necessary for the same
check that failed at red. It does not show that it is sufficient: a fix may
also need changes elsewhere, and that is allowed. The cost is that a fix
whose entry change cannot be reverted alone is refused. The doer then
names the module whose change is self-contained.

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
- **The reporter's case join**, rekeyed. #82 grouped cases by file and
  title and refused duplicate titles. The port joins by Vitest's run-local
  task id, reconciles the collected cases with the final results, and keeps
  the attempt count and the callback-boundary check. Its tests use real
  Vitest runs, among them a cleanup registered inside a callback that
  throws after the assertion passed.
- **Forced semantic `tsc`**, with its file list. `--noCheck false` stops a
  config from turning type checking off, and `--listFiles` shows that the
  compiler included each root file.
- **The collected-file check**, narrowed. #82 refused a run that collected
  another file's cases. The port requires exactly the root file to be
  collected, with no zero-case files.
- **Reserved names.** A repository file may not use the names of the
  gates' injected modules.

## How each review family fares

DR-012 grouped the 117 findings into five families. For each one, the
rebuild's tests include at least one case built from a real finding.

| Family | Under the new rule | Test case (bats, `repro-check`) |
|---|---|---|
| Inputs: an expected file read via `?raw`, a glob, a symlink, a setup file or a plugin hook | Any change to it beside the fix is a test-side change in `red..head`, so it is refused. How the test reads it no longer matters. | A fix that also edits a fixture read through `import x from './golden.json?raw'` is refused by kept rule 1. |
| Case identity: renumbered rows, a prepended failing row, duplicate titles, a case moved from another file | No script tracks a case across commits by identity. The scripts record each tree's titles, counts, failure lines and messages; the judge decides identity (see "Residuals"). | A root with two cases of the same title, one failing at red, passes red; at head, one still failing is refused by kept rule 4. A table that grows by a passing row at head is not refused by a script, and its evidence reaches the judge. |
| Isolation: concurrency, case-level retry, a timer firing in the next case, a hook widening `include` | Every isolated run uses the same command, `--retry=0`, and must collect exactly the root file. Three runs per side catch common flakes; rarer ones stay a judge residual. | A case that passes on its second attempt at head is refused. A case that fails one red run in three is refused. A config hook that adds a second file to the run is refused. |
| Wiring probe: a stubbed entry, a regenerated entry, a second file in the run | For ARB-fix the probe is replaced by the revert tree, which must fail again; the judge compares its failures with red's. | An `entry_module` change whose revert leaves the root green is refused by wiring rule 3. A revert that makes an unrelated case throw reaches the judge with both trees' failures recorded. |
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
  `src/api/types.ts`, `src/graph/types.ts` and `src/vite-env.d.ts`. They
  stay test side; see the second open point below.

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
- a module that is both shipped and used by tests, where the fix changes
  only the part tests use (the judge reads the changed export and its
  production caller; kept rule 1 already refuses a fix that leaves the
  production build byte-identical);
- flakes rarer than three in three, and timing-dependent tests, with every
  run's outcome recorded;
- a red failure that predates the bug but that the fix also cures.
- case identity across trees: that a row which failed at red still runs at
  head and was not swapped for another input under the same title (the
  scripts record each tree's collected titles and counts for this);
- on all three trees, that the reproduction input reaches its behavioural
  assertion: trace it at red, head and on the revert tree, and on the
  revert tree tell a wrong returned value from a rejected operation even
  when both point to the same assertion line and message.

## Open points for review

1. **Build inputs.** 0035 lets red change config, which is test side. A red
   commit that changes how the production build is made or which
   dependencies it uses (a lockfile, a `vite.config` or a local file it
   imports, a `tsconfig`, an `.env` file, a local build script) can change what fails at red and
   pull test-side files into the head build. The note freezes build inputs
   on both sides and treats a needed change as a gap. This narrows 0035, so
   it goes to the owner as a decision request. Until it is answered, the
   check applies the narrower rule, which fails closed.
   The request states the concrete cost: the build script reads
   `src/graph/arranged/fonts.ts` to verify its twelve stylesheet imports,
   and that file also holds the runtime font loader. Freezing whole files
   refuses a correct fix to font loading even when the twelve imports stay
   the same. The owner chooses between accepting that gap and allowing
   edits to such a file when what the build script verifies is unchanged.
2. **Type-only files stay test side**, as 0036 says. The spike found three
   (`src/api/types.ts`, `src/graph/types.ts`, `src/vite-env.d.ts`) that the
   build erases. Letting them change on either side was considered and
   dropped: a test can read a type file as text, or derive its keys from it,
   so a change beside the fix could move the expectation. A fix that needs
   an interface change therefore stops as a gap, for the owner to decide
   case by case.
3. **Cost.** Each check makes three production builds (base, red and head) and
   nine alone runs (three red, three kept, three revert). In the replay each
   run took seconds. They run under the gates' test semaphore like every
   other gate run.

## Build order

1. The owner answers open point 1.
2. A new branch from `main`. Port the carried-over pieces with their tests.
   Two existing pieces need changing before any dashboard slice can run:
   - **The plan format.** `slice-check.sh` accepts a Go root
     (`dir:TestName`) or, for ordinary slices, a bats root paired with a
     path entry point (decisions 0116 and 0120), but no dashboard root; and
     ARB-fix's reproduction stage (`repro-check.sh`) accepts only a failing
     Go test defined in a `_test.go` file. `plan-strict.pl` has no
     `entry_module` key. Both
     learn a dashboard root (a `dashboard/...` path ending in `.test.ts`
     or `.test.tsx`) and `entry_module`, with bats cases for both suffixes.
   - **The reproduction and fix prompts.** `repro.md` allows only
     `*_test.go` and `testdata/` changes and tells the doer to run
     `go test`; `fix.md` likewise. Both learn the dashboard paths and the
     Vitest command, live and in the export.
   - **ARB-fix's red gate.** It runs `build,go-tests` only. A dashboard plan
     must select the dashboard gate there, so red rule 4 has a result to
     credit. That is a live edit to `ARB-fix`, mirrored in the export.

   One dashboard plan, rooted in `dashboard/src/routes/QueueView.groups.test.tsx`
   (the load-more case named for the rollout), is then taken through
   slice-check approval, a real reproduction doer run on the updated
   prompt (not a prepared red commit), red gate selection and
   `repro-check` end to end before step 7.
3. Add the shipped-module plugin, the classifier and the red build
   comparison, with tests built from the spike's 42/5 disagreements, from
   `public/` assets, and from three real-commit cases: a retargeted
   symlink, an asset inlined into `index.html`, and a red sample under
   `presets/fixtures/` that a production glob includes while the emitted
   bytes stay identical (for example a glob read only for its keys), so red
   is recorded as passing first; head then narrows the glob, and kept must
   refuse, naming the earlier red edit. Also a fixture first referenced
   from `render.html` at head (a small SVG Vite inlines), refused, and a symlink retarget whose
   production bytes are unchanged, refused. Plus a two-file suite where
   the full gate credits the failing root and an isolated run that collects
   both files is refused.
4. Add the red, kept and revert-tree checks, with the family cases above.
   Write each test red first, then mutation-check each guard.
5. Review by a model family other than the author's.
6. Close #82 with a pointer to the new PR, and keep its branch.
7. Run ARB-fix on the three dashboard flakes (decision 0032).
