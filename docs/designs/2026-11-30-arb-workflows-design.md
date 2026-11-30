# ARB workflows: dedicated pipelines for building Arbitron

**Status:** draft for Ryan's review (2026-11-30). Nothing here is built yet.
**Source material:** CvK's operating manual (`~/Repos/CvK/docs/methodology/CvK-methodology.md`),
its orchestrator state and field notes, the 13 `CvK-*` workflows on prod, and the
remote-runners run history (`docs/plans/remote-runners/HANDOFF.md` on
`dev-remote-runners-2026-11-19-57bc840c`).

## 1. Purpose

Arbitron is built with the generic stage workflows (`feature-pipeline` and its
children, `ralph-loop`, `pr-review`). CvK showed that a dedicated set of
workflows tuned to one codebase, driven by a long-running `/goal` orchestrator,
does better than the generic pipeline on a large project. This doc proposes the
same for Arbitron: an `ARB-*` workflow set, an `@lib/arb/` private library, and
an orchestrator that dispatches, watches and keeps the books.

The generic workflows stay as they are. They are Arbitron's product (they ship
in `samples/`), and other users depend on them. `ARB-*` is our own way of
working, built beside them in the same way CvK's set was.

## 2. What went wrong with remote-runners

The remote-runners run did not stall for lack of model quality. It stalled
because of its shape:

- **One plan, one branch, 67 tasks.** Contradictions between task plans
  piled up; each implement pass found a new fixture or producer conflict. After
  five passes (47 → 47 → 43 → 39 → 20 tasks left) the run reported "no
  independently unblocked step".
- **Horizontal layering.** The startup wiring (`cmd/arbitron`, P4 T13) was the
  last task. Every Phase 4 task was "done in its package" but could not be
  accepted, because nothing proved it was wired and fed until T13 existed, and
  T13 needed everything else.
- **Design gaps found during implementation.** The first-turn ownership handoff
  and the resource-aware workspace attempt were not specified. The implementer
  correctly refused to invent them, and nothing routed the gap to a human.
- **Regressions nobody owned.** `TestGroupResolutionBridge_.../automatic-restart`
  passes on `main` and fails on the branch. Notes called it pre-existing for
  days, because no task owned "keep the suite green".
- **A baseline from another OS.** The branch-point baseline was recorded on
  macOS; the server is now Linux.

The `ARB-*` design answers each of these: small slices with their own PRs,
vertical slices that end wired at the root, gaps that become decision
requests, a regression gate against a Linux baseline, and a fix lane.

## 3. What we borrow from CvK

| CvK practice | ARB version |
|---|---|
| `CvK-phase` cuts a phase into slices with `depends_on`; a dispatcher triggers `CvK-feature` per ready slice | `ARB-epic` and `ARB-slice` |
| Risk tier computed from the paths a diff touches sets the gates | Arbitron areas table (§5) |
| Doing is cheap (GLM via LunaRoute), judging is premium and cross-family | Same routing (§8) |
| Gates are scripts; a model can void a pass but never waive a failing script | Same (§6) |
| Escalation: two strikes moves to a rescue doer; same failure twice after a fix stops | Same (§10) |
| Decision requests as one-line-answerable pages; reversible decisions proceed on the recommendation | Same (§12) |
| State on disk (`STATUS.md`, `inflight.md`, journal); hourly watch | Same (§11) |
| `CvK-sync` merges main into a reviewed branch | `ARB-sync` |
| Tamper gate with project-specific forced voids | `@lib/arb/tamper-gate.sh` wrapping the shared gate (§6) |

CvK field notes that apply directly and are designed in from the start:

- **Scope is fixed at trigger time.** A design-session answer does not widen
  `scope_paths`. The orchestrator re-triggers with widened inputs instead.
- **Every `GAP:` line halts.** Templates must say how to record a non-blocking
  note so it doesn't halt.
- **Conditional tasks need `- [n/a]`.** A box left unchecked on purpose loops
  the pass counter forever.
- **A `BLOCKED:` line burns rescue passes.** The watch looks for it and answers
  early.
- **Merge only on CI that saw current `main`.**
- **Resumed branches use the merge-base as `base_sha`.** Otherwise the tamper
  gate voids the pass.
- **Cancelling a run does not kill its processes.** The watch reaps orphans by
  cwd, never by listing command lines: `pi` carries the LunaRoute key in its
  argv.
- **Interactive sends go over the instance WebSocket and hold the socket.** The
  MCP send gives up at about 60 s and cancels the turn.

## 4. What is different about Arbitron

1. **Arbitron builds the server it runs on.** Pipelines run on prod (WorkerBee,
   :8080). Prod also runs CvK. A restart marks running instances failed, and
   pausing does not stop an in-flight agent call. So:
   - **No pipeline ever restarts or redeploys prod.** Only `ARB-deploy` does,
     and only in a quiet window (§9).
   - **No pipeline tests against prod.** Built binaries are tested on scratch
     servers (`ARB-canary`).
   - **No pipeline edits live workflows or shared `@lib` on prod.** Lib files
     are read live, so a bad edit breaks running CvK instances. Workflow and lib
     changes reach prod through `ARB-deploy` or a `ARB-workflow` promotion step
     that Ryan approves.
2. **A regression can break the pipelines that would fix it.** `ARB-deploy`
   keeps the previous binary and a database backup, and runs canaries after the
   swap, so a bad release is one command from rollback.
3. **Some changes can't be undone on prod.** SQLite migrations run on start and
   are forward-only. A migration is R3, needs a decision request, and deploys
   only after a verified backup.
4. **Wiring is the usual failure.** A producer that exists but is not
   constructed in `cmd/arbitron` and fed real inputs is the recurring defect
   ("present but not wired"). Every slice ends wired (§7).
5. **The repo has many contract surfaces:**
   - the workflow manifest schema and node vocabulary (`domain/workflow`);
   - MCP tool schemas;
   - REST DTOs;
   - the runner wire protocol;
   - the DB schema;
   - the `@lib` script interfaces (stdin JSON in, one JSON object out).

## 5. Areas and risk tiers

A pipeline's gates are set by the highest tier its diff touches, recomputed if
the diff grows. `@lib/arb/risk.sh` maps paths to tiers.

| Area | Paths | Tier |
|---|---|---|
| Engine semantics: walk, loops, resume, spawn, interactive, conversation | `domain/engine/` | **R3** |
| Authorization and visibility | `domain/identity/`, the service-layer authz in `domain/workflow/`, `domain/instance/` | **R3** |
| Credentials, redaction, env injection | `domain/provider/` connection and key paths, the subprocess env builders, `domain/config/redact.go` | **R3** |
| DB schema | `adapter/sqlite/migrations/`, `adapter/sqlite/queries/` | **R3** |
| Wire and manifest contracts | runner protocol packages, `domain/workflow/workflow.go` vocabulary, MCP tool schemas | **R3** |
| Shared library (read live by every run) | `samples/_lib/` | **R3** |
| Queue, scheduler, workspace manager | `domain/queue/`, `domain/schedule/`, workspace adapters | R2 |
| Adapters: providers, HTTP, MCP handlers, git, filesystem | `adapter/` (outside the rows above) | R2 |
| Composition root, CLI | `cmd/arbitron/` | R2 |
| Dashboard source and embedded dist | `dashboard/`, `adapter/dashboard/dist/` | R2 |
| Bundled workflows | `samples/` outside `_lib` | R2 |
| Tooling, CI, installers | `Makefile`, `.github/`, `scripts/`, `install*` | R2 |
| Docs | `docs/` outside the orchestrator's books | R1 |
| Bookkeeping | `docs/state/`, `docs/decision-requests/` | Orchestrator writes directly |

Tier dials:

| Dial | R1 | R2 | R3 |
|---|---|---|---|
| Judges per pass | 1, other family | 1, other family | 2, both other families |
| Harden (mutation gate on changed packages) | Off | On, 70% | On, 80% |
| Refine (ralph) budget | None | Short | Full, with the paired seam review |
| Race run of touched packages | No | Yes | Yes |
| `ARB-canary` | No | If `cmd/`, `adapter/http`, `adapter/mcp` or `samples/` changed | Yes |
| Ryan's approval by decision request | No | No | Contract, migration and shared-lib changes |

## 6. Gates (scripts, not models)

`@lib/arb/gates.sh` runs the deterministic checks and emits one JSON summary.
The pass/fail verdict comes only from this script.

| Gate | Check |
|---|---|
| Build | `go build ./...`, `go vet` on touched packages |
| Go tests | `go test ./...` compared with the **Linux** branch-point baseline: no new failures, and the slice's named tests pass |
| Race | `go test -race` on touched packages (R2/R3) |
| Dashboard | `npx tsc --noEmit && npx vitest run` when `dashboard/` changed |
| Embedded dist | `adapter/dashboard/dist` matches a fresh `npm run build` when `dashboard/` changed (`make ui` can fail on lock drift; see the memory note) |
| Scripts | shellcheck + bats + `*_test.sh` when `samples/` or `scripts/` changed |
| Format | `gofmt -l` clean on touched files |
| Layering | no `domain/` package imports `adapter/` or `cmd/` (a `go list -deps` check) |
| sqlc tree | `adapter/sqlite/generated/` changes only in files matching new or changed queries (guards the blanket-`sqlc generate` landmine) |
| Secrets | credential-shaped strings absent from the diff, fixtures, and logs written by tests |
| Tamper | `@lib/arb/tamper-gate.sh`, which wraps the shared gate and adds the rules below |
| Wiring | for slices: the slice's named root test passes (§7) |

ARB tamper-gate additions:

- **Forced void:**
  - edits to the baseline file outside `ARB-baseline`;
  - deleting or skipping (`t.Skip`) an existing test without a plan step that
    authorizes it by name;
  - raising a test timeout without such a step.
- **Judgeable findings:**
  - R3 paths outside the declared scope;
  - `go.mod`/`go.sum` changes;
  - edits under `adapter/sqlite/generated/`;
  - CI workflow edits.

**The test lock.** A full Go suite takes 10+ minutes, and with `-race` it can
use several GB. `gates.sh` takes a machine-wide semaphore (`/tmp/arb-test.sem`,
2 holders) around the Go and dashboard suites, like CvK's `/tmp/cvk-test.lock`.
Agents keep working in parallel; only the gate step queues. The wait time is
recorded in the gate summary.

**The baseline.** `ARB-baseline` records the full suite at a commit on
WorkerBee Linux (the CI runners are the same host). Every slice records its
branch point; the gate compares against the baseline of that commit, and
records one first if it is missing.

## 7. Slicing rules

`ARB-epic` cuts a design into slices. A slice plan is rejected by a
deterministic checker (`@lib/arb/slice-check.sh`) unless:

1. **It is vertical.** It names at least one root test: a test that builds the
   server (or runner) the way `cmd/arbitron` does and drives the behaviour
   through a real entry point (HTTP, MCP, engine trigger or runner protocol).
   A slice that only adds a domain type with no consumer is merged into the
   slice that consumes it.
2. **It is small.** At most about 8 plan tasks and one area of R3. Bigger
   slices are split.
3. **Producers come first.** Each type or function the slice consumes is either
   on the base branch or produced by a slice listed in its `depends_on`.
   Checked by name against the plan text (the remote-runners
   "unresolved-dep" gate, run at slice time rather than once for the whole
   plan).
4. **Every task has real `- [ ]` steps.** Conditional ones use `- [n/a]` when
   skipped. This is the stepless-plan guard.
5. **Gaps halt the slice, not the epic.** A `GAP:` or `DECISION:` line stops
   only its slice. The orchestrator turns it into a decision request, and
   independent slices keep going.

Slices PR into the epic's target branch: `main` for normal epics, or an epic
branch for work that must land together (see §14).

## 8. Model routing

New `ARB-` profiles, created from the existing ones:

| Role | Profile | Family |
|---|---|---|
| Doer: implement, fix, test strengthening, mechanical refactors, research gathering | `ARB-LR-doer` (glm-5.3, pi, LunaRoute, effort high) | GLM |
| Designer, planner, epic slicer | `ARB-design-opus` (Opus 5.5 high, claude-code, 1M) | Claude |
| Judge, plan critic, tamper judge | `ARB-judge-gpt` (gpt-6.1-sol, codex, high) or `ARB-judge-opus`, whichever family differs from the doer's | GPT / Claude |
| Rescue doer | `ARB-rescue-sonnet` (Sonnet 5.5 high, claude-code, 1M) | Claude |
| Security lens | `ARB-judge-gpt` with the security prompt (gpt-6-astra as an alternative) | GPT |

Rules:

- **Different families.** The judge of a pass is never the same family as its
  doer. R3 gets judges from both other families.
- **Agent tools are never pattern-scoped on codex.** Once remote-runners lands,
  codex refuses `Bash(gh:*)`-style scopes with `ErrToolScopeUnsupported`. ARB
  codex profiles use plain `Read/Grep/Glob/Bash`, and pushes happen in script
  nodes.
- **Doers have a capacity limit.** LunaRoute gives 6 lanes (2 priority, 4
  background) shared with CvK. Beyond 6 concurrent GLM turns, extra runs only
  queue at the gateway. The orchestrator counts GLM-heavy runs across both
  projects before dispatching.
- **GLM is not a final R3 judge** until it earns it in `ARB-smoke` trials.

## 9. Catalogue

| Workflow | Shape | Stages |
|---|---|---|
| `ARB-smoke` | Profile and harness check | One profile end to end on a scratch branch; no merge |
| `ARB-gate-smoke` | Gate check | Run `gates.sh` on a given work dir and report; proves the lock, baseline and summary |
| `ARB-baseline` | Record a baseline | Check out a commit, run the full suites under the lock, commit `.arbitron/baselines/<sha>.json` to a bookkeeping branch |
| `ARB-research` | Research before design | Gather (LR) → synthesise (Opus) → critique (GPT) → `docs/research/YYYY-MM-DD-topic.md` |
| `ARB-docfix` | Docs only | Edit (LR) → link and format check → judge → PR |
| `ARB-contract` | Contract change: manifest schema, MCP or REST shape, runner protocol, migration, `@lib` script interface | Draft the change, its docs and its compatibility tests (Opus) → gates → two-family review → PR → decision request; merges only on Ryan's answer |
| `ARB-fix` | Bug or regression | Reproducing test first (must fail on the branch, pass after) → fix (LR) → tamper → gates → review → PR. Promotes itself to `ARB-slice` if review finds more than its budget |
| `ARB-slice` | One vertical slice | Design (interactive Opus; orchestrator answers) → plan + critic + slice-check → implement one task per pass (LR, tamper-gated, two strikes to rescue) → harden (R2/R3) → refine (by tier) → `ARB-review` |
| `ARB-epic` | A whole design or spec | Kickoff (interactive Opus) cuts slices with `depends_on` → slice-check + critic → contract slices first → dispatcher triggers `ARB-slice` per ready slice → evidence pack → final canary |
| `ARB-review` | PR review panel | Gates → judge panel by tier through the lenses below → must-fix list → fixer (LR) → tamper → verify → comment |
| `ARB-sync` | Merge `main` into a reviewed branch | Merge commit, GLM resolver, path check, gates, push, `ARB-review` of the merge |
| `ARB-canary` | Test a built binary | Build → start a scratch server (temp port, temp DB, temp workspace root, its own master key, samples seeded) → run the canary set → stop → report. Never touches prod |
| `ARB-workflow` | Change a bundled workflow or shared lib file | Edit in `samples/` (LR) → `workflow_validate` on the scratch server → scripts gate → canary on the scratch server → PR. Promotion to prod's live copy happens only in `ARB-deploy` |
| `ARB-deploy` | Release to prod | See below |

**Review lenses** (`ARB-review`): hexagonal layering; authorization in the
service layer (handlers and MCP tools never bypass services); credential
safety; engine semantics (loops, resume, spawn and interactive rules from
`AGENTS.md`); migration safety; wiring and data provenance (every new producer
is constructed at the root and fed real inputs); dashboard behaviour; and test
honesty (no green theater).

**The canary set.** It is Arbitron's analogue of CvK's golden replays. Kept in
`test/canary/`, run against a scratch server through MCP and REST:

- a stub-provider run through every node type;
- a loop with a back-edge;
- spawn in both modes;
- pause and resume;
- a restart in the middle of a run;
- an interactive turn;
- one cheap real LunaRoute call;
- a remote-runner dispatch once that ships.

The set grows with each epic's evidence pack.

**`ARB-deploy`** stages:

1. **Preconditions.** The candidate is a tagged `main` commit, its CI is green,
   and its canary passed.
2. **Quiet window.** Wait until no instance is in `running` with an agent node
   in flight, or until Ryan approves an interruption. Running CvK work is never
   interrupted silently.
3. **Backup.** Copy the SQLite DB with the online backup API and verify it;
   keep the previous binary.
4. **Swap.** Stop the `arbitron` unit, swap `~/.arbitron/bin/arbitron`, start
   it, and wait for health.
5. **Post-checks.** Run the canary set against prod using a scratch owner, and
   check that `instance_list` shows nothing newly failed.
6. **Rollback** on any failure: restore the binary and (if a migration ran) the
   DB, restart, and journal it.
7. **Promote workflow and lib changes** marked for prod, with a diff shown in a
   decision request.

This is also the "CD from main" step in the WorkerBee plan.

## 10. Escalation

- **Two strikes.** A task voided twice by the tamper gate, or failing its gates
  twice, moves to the rescue doer.
- **Review over budget.** More must-fix findings than the shape allows promotes
  the work (`ARB-fix` → `ARB-slice`).
- **Gaps.** A slice blocked on a gap becomes a decision request, and only that
  slice waits.
- **Repeat failure.** The same failure twice after a fix stops the pipeline and
  reaches Ryan as a decision request.
- **Regressions get owners.** A gate failure that is not in the baseline and
  not caused by the slice's own diff becomes an `ARB-fix` run, dispatched at
  once. It never becomes a standing `BLOCKED` note.

## 11. Orchestration

A Claude Code session on WorkerBee, in tmux, running under a `/goal` (draft
below). It follows CvK's cycle: read state → check runs → act → dispatch →
write the books → sleep. It also runs an hourly watch (CronCreate) for stalls,
waiting interactive steps, quota and provider errors, unrecorded endings and
orphan processes.

**State** lives in this repo:

| Path | Contents |
|---|---|
| `docs/state/orchestrator/STATUS.md` | One page: current epics, in flight, blocked, open decision requests, next 3 actions. Overwritten |
| `docs/state/orchestrator/inflight.md` | Every in-flight run: instance id, workflow, branch, purpose, started, last checked, state |
| `docs/state/orchestrator/journal/YYYY-MM-DD.md` | Append-only log, including a summary of every interactive session answered on Ryan's behalf |
| `docs/state/epics.md` | Each epic's slices, their status and evidence |
| `docs/decision-requests/` | DR pages and `index.html` (CvK format) |

Bookkeeping PRs touch only these paths, run no CI and are self-merged.

**Concurrency.** The per-user cap is 12 (raised 2026-11-30). CvK keeps its 5.
ARB gets up to 6, and one slot stays free for hand-triggered work. Two changes
make the split hold:

- `ARB-epic`'s dispatcher counts only `ARB-*` runs against its share.
- CvK's `dispatch.sh` counts every running instance on the server, so ARB runs
  would eat CvK's slots. It needs a one-line change to count only `CvK-*` runs.
  That's a CvK workflow, so it is Ryan's call (open question 3).

**Draft goal:**

> **Goal.** Land Arbitron work through `ARB-` pipelines that the orchestrator
> dispatches and keeps the books on, starting with remote runners live on
> prod. Every change merged to `main` came from an `ARB-` run (bookkeeping
> excepted). Every pass is judged by a family other than its doer's. Gates are
> scripts. Gaps become decision requests and are never filled silently. Prod is
> changed only by `ARB-deploy`, and never interrupts running work without
> Ryan's approval. Stop and ask when a decision can't be undone and the docs
> don't answer it, when the same failure repeats after a fix, or when something
> would touch prod outside `ARB-deploy`, money or another person. Never modify
> `CvK-*` workflows, `@lib/cvk/*`, the generic shared workflows on prod, or the
> shared `@lib` on prod.

**Done when** (first goal): the remote-runners epic is merged to `main`,
deployed by `ARB-deploy`, and the canary set includes and passes a
remote-runner dispatch on prod.

## 12. Decision requests

Same format and flow as CvK: one self-contained HTML page per request in
`docs/decision-requests/`, published as a private artifact, answered with one
line (`Answers to DR-NNN: 1A, 2B`), and closed with a decision record. Here,
decision records are a short "Decisions" section in the affected design or
`2026-11-20-contracts.md`-style file, not a separate `docs/decisions/` tree
(open question 5).

## 13. Bootstrap order

1. This doc, approved.
2. **Library.** Write `@lib/arb/`: `init.sh` (branch policy `arb/<slug>`, resume
   from merge-base), `preamble.md` (AGENTS.md rules, hexagonal layering,
   never-invent-a-contract, no whole-disk searches, never change the machine),
   `risk.sh`, `gates.sh` with the test semaphore, `tamper-gate.sh`,
   `slice-check.sh`, `mark.sh`, `finalize-pr.sh`. Each with bats tests, in this
   repo under `samples/_lib`-style layout but installed to the private lib.
3. **Profiles** (§8), each proven with `ARB-smoke`.
4. `ARB-baseline` on current `main`, then `ARB-gate-smoke`.
5. `ARB-fix`, `ARB-review`, `ARB-docfix`, then `ARB-slice`, `ARB-epic`,
   `ARB-sync`, `ARB-contract`. Each one is smoke-tested before real use.
6. `ARB-canary` with the first canary set, then `ARB-deploy` with a dry run
   that stops before the swap.
7. The `/goal` orchestrator starts on remote runners (§14).

Workflow definitions are built live through MCP (like CvK) and exported to
`docs/state/orchestrator/arbitron-export/` for recovery.

## 14. Applying this to remote runners

The steps that come first (agreed 2026-11-30):

1. Settle the two design gaps:
   - the P4 T10 first-turn ownership handoff;
   - the P4 T11 resource-aware workspace attempt, plus the materialization
     rule for closed resolutions.
2. Fix the branch regressions, starting with `automatic-restart`.
3. Housekeeping:
   - merge `origin/main` in;
   - record the baseline again on Linux;
   - correct fixtures and gate wording.

Then, instead of resuming `feature-pipeline`:

- The branch becomes the **epic branch**. `ARB-epic` takes the 20 open tasks,
  re-cuts them into vertical slices (most of Phase 4 becomes a handful of
  slices that each end in a root test), and dispatches `ARB-slice` runs that PR
  into the epic branch.
- The final epic PR into `main` gets the R3 panel and a full canary.
- An alternative to weigh at kickoff: land Phases 1–3 plus the runner core
  first as their own PR, and make Phase 4 (session mobility) and Phase 5 its
  own epic.

## 15. Open questions for Ryan

1. **Orchestrator placement:** a second `/goal` session on WorkerBee next to
   CvK's, or driven by hand at first?
2. **Concurrency split:** CvK 5, ARB 6, 1 free?
3. **CvK dispatcher fix:** may the ARB bootstrap change CvK's `dispatch.sh` to
   count only `CvK-*` runs, or should the CvK orchestrator make that change?
4. **Copy or extract:** copy CvK's machinery into `@lib/arb/` now (recommended),
   and extract a shared "project kit" only once a third project wants it?
5. **Decision records:** a `docs/decisions/` tree like CvK, or decisions folded
   into the designs they change?
6. **Deploy interruptions:** may `ARB-deploy` ever interrupt running CvK work
   (for example after a 24 h wait), or always ask?
7. **Branch prefix:** `arb/<slug>`, or keep `dev-<slug>-<date>-<id>`?

## 16. Risks

| Risk | Mitigation |
|---|---|
| Tooling becomes the project | Build the minimum set (§13 steps 2–5), then improve it while remote runners runs through it |
| A deploy breaks prod and the pipelines that would fix it | Canary before deploy, backup and previous binary kept, canary after swap, automatic rollback |
| ARB starves CvK, or the box overloads | Separate concurrency shares; the Go test semaphore; LunaRoute lanes counted across projects |
| GLM quality on engine work | Cross-family judges, two on R3; rescue doer after two strikes |
| The orchestrator answers its own questions in an echo chamber | Answers come only from the spec, designs, contracts and AGENTS.md; gaps become decision requests; every session is journaled |
| Agents weaken tests to pass | Tamper gate with forced voids for skips, deletions and timeout raises; mutation testing on R2/R3 |
| Present-but-not-wired producers | Vertical slices with a root test; the wiring lens in review |
| Linux-only or macOS-only test behaviour | Baselines recorded on the Linux host; macOS sandbox paths (Seatbelt) flagged as such in their tests |
