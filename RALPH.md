# RALPH — arb CLI refinement loop

## Goal

Refine branch `dev-arb-cli-2026-12-04-c6e9ea51` (work branch `dev-arb-cli-2026-12-04-c6e9ea51`) until every behaviour it promises is **wired-and-fed** in production and fails safely. The branch delivers the `arb` CLI and the convergence that goes with it (spec: `docs/specs/2026-12-04-arb-cli-spec.md`, designs: `docs/designs/2026-12-04-arb-cli-design-phase-1.md` … `-phase-5.md`):

- every retained MCP capability is reachable through REST and an `arb` command, with equal JSON answers, the same access restrictions and the same secret redaction;
- MCP tools return the canonical REST shapes and coded errors; the nonfunctional subscribe tools are removed;
- `arb` has a documented exit-code contract, server selection with an extra CA only, a version handshake, watch commands with a shared reconnect policy, and an interactive send that waits on a durably stored accepted turn;
- a read-only `arb workflow check-refs` finds references to removed tools and obsolete fields;
- `arb` ships, installs and is documented as the default for agents and scripts.

## Scope

- **Scope method:** `merge-base` against `main` (merge-base `22709990b9e21e7b3b9c7c16d4351acd493251d2`). The 685 changed files are all this branch's work; no foreign changes are in scope.
- The file list handed to the seeding run was truncated after roughly 300 paths (it stops in `cmd/arbitron/`). The plan was built from the full list (`git diff --name-only 22709990 HEAD`, 685 files): 244 under `cmd/arbitron` (110 tests, 124 REST golden and parity fixtures), 72 `adapter/mcp`, 56 `adapter/arbcli`, 52 `adapter/apimap`, 48 `adapter/http`, 18 `adapter/apidto`, 10 `adapter/apiparity`, plus domain, install, release, docs and samples changes.
- **Reviewed as reference, not as areas:** `docs/plans/**`, `docs/designs/**`, `docs/specs/**` (the branch's own planning record) and `.arbitron/pipeline/*.json` (pipeline bookkeeping). They are read to understand promises; they carry no runtime behaviour.
- **Owner decisions already recorded** (read before raising the same question): `docs/plans/arb-cli/` — DEP-SECRET-OUTPUT, DEP-CHECK-REFS-SCOPE, DEP-SAMPLES-CLEAN, and the parity-browser blockers.

## Test commands

The seeding input for test commands arrived unresolved (`{{record-baseline.test_commands}}`). The commands below are the ones the record-baseline stage actually ran, copied verbatim from `.arbitron/pipeline/arb-cli.baseline.json`. Do not invent others.

| Suite | Command | Paths it covers |
|---|---|---|
| go | `go test -timeout 30m ./...` | adapter, cmd, domain, plugin, test, go.mod, go.sum, Makefile |
| scripts-bats | `bats $(find samples -name '*_test.bats')` | samples |
| scripts-sh | `sh samples/**/scripts/*_test.sh` | samples |
| dashboard | `cd dashboard && npx tsc --noEmit && npx vitest run` | dashboard |

Narrow them when running targeted tests: `go test ./adapter/arbcli/ -run 'TestName' -count=1`, `cd dashboard && npx vitest run src/routes/Settings.test.tsx`. The install and release bats suites (`tests/install`, `tests/release`, `tests/arb`, `tests/deploy`) are run with `bats <file>` when Area 16 or Area 6's install-lib check changes them.

## Branch-point baseline (failures that existed before this branch)

The baseline input also arrived unresolved (`{{record-baseline.test_baseline}}`); this is the recorded baseline from `.arbitron/pipeline/arb-cli.baseline.json`:

- **go** — builds; 4 failures, all `test/lunaroute > TestPiModelControlsInstalledSchema` (and its subtests `glm-5.3`, `glm-5.3-flash`, `deepseek-4.1-flash`).
- **scripts-bats** — builds; 3 failures: `bats 81` (dotnet test inside the sandbox), `bats 713` and `bats 714` (concurrent append retry).
- **scripts-sh** — builds; 0 failures.
- **dashboard** — **not run at baseline** (`INCOMPLETE: dashboard node_modules not installed`). There is no dashboard baseline; see the open gap in `docs/reference/gaps-identified.md`.

These failures are not this branch's job and never block the loop.

## Pass budget

| | Count |
|---|---|
| Single-system areas | 17 (each needs 2 passes, one per lens) |
| Paired seams | 11 (1 pass each, both directions) |
| Implied minimum passes | 2 × 17 + 11 = **45** |
| Budget | 500 × 0.35 = **175** |

45 ≤ 175. The headroom covers gap closing, regression fixes and re-reviews (the measured ratio is about 2.6× the minimum, i.e. about 117 passes).

## Mutation survivors (evidence, not a seed)

No seed file was named for this run, so no id is mandatory. The harden stage's survivors (`.arbitron/pipeline/arb-cli.survivors.json`, score 80.96%, 341 survivors) are still proven test gaps; each `harden:` id is cited in the Seed evidence of the area whose path holds the file, as Review-1 evidence. `harden:other` (37 mutants over 24 small files) is split across areas by file.

## Plan files

- `docs/reference/focus-areas.md` — 17 single-system behaviours, highest risk first, each with a wiring-lens and a failure-lens checklist.
- `docs/reference/paired-reviews.md` — 11 seams, each one row covering both directions; `## No seam` records every pairing considered and rejected.
- `docs/reference/gaps-identified.md` — the open-gap ledger; read only its open items.

## Definition of done

The repo may already be red on arrival. Pre-existing failures are not this branch's job and must not block the loop. Done means all of:

- Every single-system review has **2 approvals**, one per lens; every paired review has **1**, covering both directions.
- No unchecked items remain in `docs/reference/gaps-identified.md`.
- Every area is **wired-and-fed**, verified by grep rather than by a green isolated test.
- Every paired row's **BREAK** has been shown impossible or caught.
- **No NEW test failures** beyond the recorded baseline, and nothing that built at baseline is broken.

An unfed production path is never "acceptable": it is a gap to fix or an explicit escalation to the owner (spec: unclear permission differences, repairs that change workflow behaviour, or dashboard changes needing a product decision go to the owner).

## Loop protocol

## Role: single-review-1

*The WIRING lens: does the path exist and is it fed? Refined and assessed by two
different model families. The first independent look at an area.*

### Constraints
- **Do NOT use sub-agents.** Work by hand, one component at a time.
- **Read before you write.** Read a file before modifying it; verify before declaring anything fine.
- **One single-system area per iteration.** Fix the most important issue, then stop.
- **Do NOT invent new functionality.** Log gaps in `docs/reference/gaps-identified.md`; out-of-scope items go under `Won't Fix`.
- **The refiner never ticks a box; the approver never writes production code.** They run on different model families on purpose.

### Iteration Structure
1. **Read tracking** — `RALPH.md`, the assigned row and its `### Area N` block in `docs/reference/focus-areas.md`, and the OPEN items in `docs/reference/gaps-identified.md` (grep for `[ ]`; do not read the closed history).
2. **Read the code** — every file in the area's **Files** list, entry to sink.
3. **Cross-reference** — work the area's **Review 1 — wiring lens** checks with real greps; record findings in `docs/reference/gaps-identified.md`.
4. **Fix the most important issue** — ONE issue, fixed well across all affected files.
5. **Write/verify tests** — happy, success, failure, error, edge. Strict TDD when adding behaviour.
6. **Run targeted tests** — the tests covering what you changed, using `go test -timeout 30m ./...`, `bats $(find samples -name '*_test.bats')`, `sh samples/**/scripts/*_test.sh` and `cd dashboard && npx tsc --noEmit && npx vitest run`'s toolchains narrowed to the package or name filter. Do not re-run whole suites: the verify-tests script re-runs every touched suite against the recorded baseline after you commit. Fix NEW failures only.
7. **Assess, then proceed to Wrap Up regardless of the outcome.** Do not go back to step 4.

### Wrap Up
**Step A** — Does the area meet every wiring-lens check?

**Step B** — Record a recommendation; tick NOTHING. The approver ticks Review 1 Status in `docs/reference/focus-areas.md`.

**Step C** — Commit, and never push: the workflow pushes the pass once the tamper gate has ruled on it. Your work is valuable regardless of review status.

**Step D** — One line: `Progress: <what advanced>` — the fix you landed, the gap you closed, the component you wired, or explicitly what did not advance and why. The progress assessor has no tools and sees only your response.

**Step E** — Check the tracking files, then output exactly one tag:
- All reviews approved AND no open gaps: `<promise>FINIT</promise>`
- Otherwise: `<promise>CLOSER</promise>`

**Stop after the tag every time.**

## Role: single-review-2

*The FAILURE lens: how does it fail? Review 1 already passed on the wiring lens.
This pass asks a different question, on a different model family — that
difference is the entire reason two approvals exist.*

### Constraints
- **Do NOT use sub-agents.** Work by hand, one component at a time.
- **Read before you write.** Read a file before modifying it; verify before declaring anything fine.
- **One single-system area per iteration.** Fix the most important issue, then stop.
- **Do NOT invent new functionality.** Log gaps in `docs/reference/gaps-identified.md`; out-of-scope items go under `Won't Fix`.
- **The refiner never ticks a box; the approver never writes production code.** They run on different model families on purpose.

### Iteration Structure
1. **Read tracking** — `RALPH.md`, the assigned row and its `### Area N` block in `docs/reference/focus-areas.md`, and the OPEN items in `docs/reference/gaps-identified.md` (grep for `[ ]`; do not read the closed history).
2. **Read the code** — every file in the area's **Files** list, entry to sink.
3. **Cross-reference** — work the area's **Review 2 — failure lens** checks: nil and empty inputs, timeouts, partial failure and rollback, concurrency, ordering; record findings in `docs/reference/gaps-identified.md`.
4. **Fix the most important issue** — ONE issue, fixed well across all affected files.
5. **Write/verify tests** — happy, success, failure, error, edge. Strict TDD when adding behaviour.
6. **Run targeted tests** — the tests covering what you changed, using `go test -timeout 30m ./...`, `bats $(find samples -name '*_test.bats')`, `sh samples/**/scripts/*_test.sh` and `cd dashboard && npx tsc --noEmit && npx vitest run`'s toolchains narrowed to the package or name filter. Do not re-run whole suites: the verify-tests script re-runs every touched suite against the recorded baseline after you commit. Fix NEW failures only.
7. **Assess, then proceed to Wrap Up regardless of the outcome.** Do not go back to step 4.

### Wrap Up
**Step A** — Does the area meet every failure-lens check?

**Step B** — Record a recommendation; tick NOTHING. The approver ticks Review 2 Status in `docs/reference/focus-areas.md`.

**Step C** — Commit, and never push: the workflow pushes the pass once the tamper gate has ruled on it. Your work is valuable regardless of review status.

**Step D** — One line: `Progress: <what advanced>` — the fix you landed, the gap you closed, the component you wired, or explicitly what did not advance and why. The progress assessor has no tools and sees only your response.

**Step E** — Check the tracking files, then output exactly one tag:
- All reviews approved AND no open gaps: `<promise>FINIT</promise>`
- Otherwise: `<promise>CLOSER</promise>`

**Stop after the tag every time.**

## Role: paired-review

*Phase 2: runs only once every single-system box is ticked. One row is one seam,
reviewed in BOTH directions in the same pass. Refined and assessed by two
different model families.*

### Constraints
- **Do NOT use sub-agents.** Work by hand, one component at a time.
- **One seam per iteration, both directions; batch further rows only when they share the context you have already loaded.** Fix the most important issue, then stop.
- **Read before you write.** Read a file before modifying it; verify before declaring anything fine.
- **Do NOT invent new functionality.** Log gaps in `docs/reference/gaps-identified.md`; out-of-scope items go under `Won't Fix`.
- **The refiner never ticks a box; the approver never writes production code.** They run on different model families on purpose.

### Iteration Structure
1. **Read tracking** — `RALPH.md`, the assigned row in `docs/reference/paired-reviews.md`, the `### Area` blocks of both behaviours it joins, and the OPEN items in `docs/reference/gaps-identified.md` (grep for `[ ]`).
2. **Read the code** — both sides of the seam and the seam itself, following the row's TRACE.
3. **Cross-reference** — demonstrate that the row's BREAK cannot happen: a test that goes red, or a cited guard at `file:symbol`; check what each side assumes about the other; record findings in `docs/reference/gaps-identified.md`.
4. **Fix the most important issue** — ONE issue, fixed well across all affected files.
5. **Write/verify tests** — happy, success, failure, error, edge. Strict TDD when adding behaviour.
6. **Run targeted tests** — the tests covering what you changed, using `go test -timeout 30m ./...`, `bats $(find samples -name '*_test.bats')`, `sh samples/**/scripts/*_test.sh` and `cd dashboard && npx tsc --noEmit && npx vitest run`'s toolchains narrowed to the package or name filter. Do not re-run whole suites: the verify-tests script re-runs every touched suite against the recorded baseline after you commit. Fix NEW failures only.
7. **Assess, then proceed to Wrap Up regardless of the outcome.** Do not go back to step 4.

### Wrap Up
**Step A** — Is the seam sound in both directions, with its BREAK demonstrated impossible or caught?

**Step B** — Record a recommendation per row; tick NOTHING. The approver ticks each row it can verify in `docs/reference/paired-reviews.md`, each cited separately.

**Step C** — Commit, and never push: the workflow pushes the pass once the tamper gate has ruled on it. Your work is valuable regardless of review status.

**Step D** — One line: `Progress: <what advanced>` — the fix you landed, the gap you closed, the component you wired, or explicitly what did not advance and why. The progress assessor has no tools and sees only your response.

**Step E** — Check the tracking files, then output exactly one tag:
- All reviews approved AND no open gaps: `<promise>FINIT</promise>`
- Otherwise: `<promise>CLOSER</promise>`

**Stop after the tag every time.**
