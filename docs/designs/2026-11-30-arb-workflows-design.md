# ARB workflows: dedicated pipelines for building Arbitron

**Status:** approved by the owner (2026-11-30), with the answers in §15;
amended 2026-12-01 after a cross-family review (§17). Nothing
here is built yet except the queue caps (§11) and the dev/test server image
(§9a).
**Source material:** the remote-runners run history
(`docs/plans/remote-runners/HANDOFF.md` on
`dev-remote-runners-2026-11-19-57bc840c`) and experience running a dedicated,
goal-orchestrated workflow set on another codebase.

## 1. Purpose

Arbitron is built with the generic stage workflows (`feature-pipeline` and its
children, `ralph-loop`, `pr-review`). On large projects, a dedicated set of
workflows tuned to one codebase, driven by a long-running `/goal` orchestrator,
does better than the generic pipeline. This doc proposes that for Arbitron: an
`ARB-*` workflow set, an `@lib/arb/` private library, and an orchestrator that
dispatches, watches and keeps the books.

The generic workflows stay as they are. They are Arbitron's product (they ship
in `samples/`), and other users depend on them. `ARB-*` is our own way of
working, built beside them.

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

## 3. Principles of the method

| Principle | ARB version |
|---|---|
| An epic is cut into slices with `depends_on`; a dispatcher triggers one slice run per ready slice | `ARB-epic` and `ARB-slice` |
| A risk tier computed from the paths a diff touches sets the gates | Arbitron areas table (§5) |
| Doing is cheap (GLM via LunaRoute); judging is premium and from another model family | Model routing (§8) |
| Gates are scripts; a model can void a pass but never waive a failing script | Gates (§6) |
| Escalation: two strikes moves to a rescue doer; the same failure twice after a fix stops | Escalation (§10) |
| Decision requests are one-line-answerable pages; reversible decisions proceed on the recommendation | Decision requests (§12) |
| State lives on disk (`STATUS.md`, `inflight.md`, journal), with an hourly watch | Orchestration (§11) |
| Reviewed branches are kept current by merging `main` in, then re-reviewing the merge | `ARB-sync` |
| A tamper gate with project-specific forced voids | `@lib/arb/tamper-gate.sh` wrapping the shared gate (§6) |

Field lessons that apply directly and are designed in from the start:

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
- **Cancelling a run does not kill its processes.** Nothing ties a process
  to one run yet, so the watch never kills. It reports candidates (a process
  whose working directory is inside a terminal instance's workspace) in the
  journal, and the orchestrator kills one only after checking it by hand.
  Automatic reaping waits until Arbitron tags each subprocess with its
  instance and node (DR-001). It never matches on command lines, which may
  carry secrets for some harnesses.
- **Interactive sends go over the instance WebSocket and hold the socket.** The
  MCP send gives up at about 60 s and cancels the turn.

## 4. What is different about Arbitron

1. **Arbitron builds the server it runs on.** Pipelines run on prod (:8080),
   which other projects share. A restart marks running instances failed, and
   pausing does not stop an in-flight agent call. So there are three
   environments (§9a):
   - **prod**: the native systemd service on the server host. It runs every
     project's pipelines, `ARB-*` included. It changes only through the
     promotion script and the pause protocol (§9b).
   - **dev/test**: a Docker container on the same host at `:9090`, redeployed
     on every merge to `main`. Canaries run here after each deploy. No real
     pipeline work runs here, because it restarts on every merge.
   - **scratch servers**: throwaway per-PR servers that `ARB-canary` starts,
     tests and stops.

   Rules for pipelines:
   - **No pipeline ever restarts or redeploys prod.**
   - **No pipeline tests against prod.** The only checks that ever run
     against prod are `promote-prod.sh`'s read-only post-swap checks (§9b).
   - **No pipeline edits live workflows or shared `@lib` on prod.** Lib files
     are read live, so a bad edit breaks other projects' running instances.
     Workflow and lib changes reach prod only through promotion.
2. **A regression can break the pipelines that would fix it.** Every build is
   proven on dev before promotion. Promotion keeps the previous binary and a
   database backup and runs canaries after the swap, so a bad release is one
   command from rollback.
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
| `ARB-canary` on a scratch server, before merge | No | If `cmd/`, `adapter/http`, `adapter/mcp` or `samples/` changed | Yes |
| The owner's approval by decision request | No | No | Contract, migration and shared-lib changes |

## 6. Gates (scripts, not models)

`@lib/arb/gates.sh` runs the deterministic checks and emits one JSON summary.
The pass/fail verdict comes only from this script.

| Gate | Check |
|---|---|
| Build | `go build ./...`, `go vet` on touched packages |
| Go tests | `go test ./...` compared with the **Linux** branch-point baseline: no new failures, and the slice's named tests pass |
| Race | `go test -race` on touched packages (R2/R3) |
| Dashboard | `npx tsc --noEmit && npx vitest run` when `dashboard/` changed |
| Embedded dist | `adapter/dashboard/dist` matches a fresh `npm run build` when `dashboard/` changed (`make ui` can fail on lock drift, so the gate builds with npm directly) |
| Scripts | shellcheck + bats + `*_test.sh` when `samples/` or `scripts/` changed |
| Format | `gofmt -l` clean on touched files |
| Layering | no `domain/` package imports `adapter/` or `cmd/` (a `go list -deps` check) |
| sqlc tree | `adapter/sqlite/generated/` changes only in files matching new or changed queries, plus the shared `models.go`/`db.go` when a migration or query changed in the same diff (guards against a blanket `sqlc generate` rewriting the hand-curated tree) |
| Secrets | credential-shaped strings absent from the diff, fixtures, and logs written by tests |
| Tamper | `@lib/arb/tamper-gate.sh`, which wraps the shared gate and adds the rules below |
| Wiring | for slices: the slice's named root test passes (§7) |

ARB tamper-gate additions:

- **Forced void:**
  - any path outside the run's `scope_paths` (scope is fixed at trigger time;
    the orchestrator re-triggers with widened, approved inputs);
  - edits to the baseline file outside `ARB-baseline`;
  - deleting or skipping (`t.Skip`) an existing test without a plan step that
    authorizes it by name;
  - raising a test timeout without such a step.
- **Judgeable findings** (inside the declared scope):
  - `go.mod`/`go.sum` changes;
  - edits under `adapter/sqlite/generated/`;
  - CI workflow edits.

**Concurrent test suites are sized from measurements, not guessed.** One
`go test ./...` can use every core of the host by itself. Running more suites
at once adds little throughput: each one just takes longer. What breaks is
timing:

- tests with fixed waits;
- external tools' session timeouts;
- gate node timeouts.

Memory matters too, because `-race` uses several GB per suite. So:

- `gates.sh` takes a counting semaphore (`/tmp/arb-test.sem`) around the Go and
  dashboard suites. It starts unlimited.
- During bootstrap, `ARB-gate-smoke` runs 1, 2 and 4 suites at once and records
  duration, peak memory, load average and timeouts. The limit is set from those
  numbers.
- If several projects' gates contend, a second machine-wide "heavy gate"
  semaphore shared by all projects is the next step, again sized from
  measurements.
- Each gate summary records its semaphore wait time, so contention shows up in
  the data.

LunaRoute is treated the same way. Its capacity endpoint reports saturation and
queued or denied requests. It counts as the bottleneck only when those numbers
show it.

**The baseline.** `ARB-baseline` records the full suite at a commit on the
Linux server host (the CI runners are the same host). Every slice records its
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
| Judge, plan critic, tamper judge | `ARB-judge-gpt` (gpt-6.1-sol, codex, high), `ARB-judge-opus` (Opus 5.5 high, claude-code) or `ARB-judge-deepseek` (DeepSeek via LunaRoute, pi, high), from a family other than the author's | GPT / Claude / DeepSeek |
| Rescue doer | `ARB-rescue-sonnet` (Sonnet 5.5 high, claude-code, 1M) | Claude |
| Security lens | `ARB-judge-gpt` with the security prompt (gpt-6-astra as an alternative) | GPT |

Rules:

- **Different families.** The judge of a pass is never the same family as the
  author of what it judges: the doer of a pass, the author of a plan or a
  contract draft. R3 gets two judges from two different families, neither of
  them the author's, drawn from Claude, GPT and DeepSeek. So a GLM doer is
  judged by Claude and GPT; a Claude author (designer, contract drafter,
  rescue doer) by GPT and DeepSeek. If no eligible panel can be formed, the
  pass blocks; it is never judged by a weaker panel.
- **Agent tools are never pattern-scoped on codex.** Once remote-runners lands,
  codex refuses `Bash(gh:*)`-style scopes with `ErrToolScopeUnsupported`. ARB
  codex profiles use plain `Read/Grep/Glob/Bash`, and pushes happen in script
  nodes.
- **Doers have a capacity limit.** The LunaRoute plan gives 6 lanes (2
  priority, 4 background), shared with other projects on the server. Beyond 6
  concurrent GLM turns, extra runs only queue at the gateway. The orchestrator
  counts GLM-heavy runs across all projects before dispatching.
- **GLM is not a final R3 judge** until it earns it in `ARB-smoke` trials.

## 9. Catalogue

| Workflow | Shape | Stages |
|---|---|---|
| `ARB-smoke` | Profile and harness check | One profile end to end on a scratch branch; no merge |
| `ARB-gate-smoke` | Gate check | Run `gates.sh` on a given work dir and report; proves the lock, baseline and summary |
| `ARB-baseline` | Record a baseline | Check out a commit, run the full suites under the lock, commit `.arbitron/baselines/<sha>.json` to a bookkeeping branch |
| `ARB-research` | Research before design | Gather (LR) → synthesise (Opus) → critique (GPT) → `docs/research/YYYY-MM-DD-topic.md` |
| `ARB-docfix` | Docs only | Edit (LR) → link and format check → judge → PR |
| `ARB-contract` | Contract change: manifest schema, MCP or REST shape, runner protocol, migration, `@lib` script interface | Draft the change, its docs and its compatibility tests (Opus) → gates → two-family review → PR → decision request; merges only on the owner's answer |
| `ARB-fix` | Bug or regression | Reproducing test first (must fail on the branch, pass after) → fix (LR) → tamper → gates → review → PR. Promotes itself to `ARB-slice` if review finds more than its budget |
| `ARB-slice` | One vertical slice | Design (interactive Opus; orchestrator answers) → plan + critic + slice-check → implement one task per pass (LR, tamper-gated, two strikes to rescue) → harden (R2/R3) → refine (by tier) → `ARB-review` |
| `ARB-epic` | A whole design or spec | Kickoff (interactive Opus) cuts slices with `depends_on` → slice-check + critic → contract slices first → dispatcher triggers `ARB-slice` per ready slice → evidence pack → final canary |
| `ARB-review` | PR review panel | Gates → judge panel by tier through the lenses below → must-fix list → fixer (LR) → tamper → verify → comment |
| `ARB-sync` | Keep a reviewed branch current with its PR's actual target (`main`, or the epic branch for a slice) | Merge commit, GLM resolver, path check, gates, push, `ARB-review` of the merge. If the target advances again before merge, the new merge candidate gets fresh gates and review |
| `ARB-canary` | Test a built binary | Build → start a scratch server (temp port, temp DB, temp workspace root, its own master key, samples seeded) → run the canary set → stop → report. Never touches prod |
| `ARB-workflow` | Change a bundled workflow or shared lib file | Edit in `samples/` (LR) → `workflow_validate` on the scratch server → scripts gate → canary on the scratch server → PR. Reaches dev on merge, prod only on promotion (§9b) |

Deploys are not workflows (§9a, §9b).

**Where untrusted code runs** (DR-001). Branch code (any PR head, any slice
before merge) is untrusted. It runs only:

- **in CI**, on the self-hosted runners: rootless containers of their own
  unprivileged user, with no Docker socket, no CLI logins and no secrets
  except a read-only `GITHUB_TOKEN` and, for the `books` check, the
  read-only denylist. Their egress is open, because actions and modules need
  it; nothing on them is worth taking.
- **in gate containers**: `gates.sh` never runs a branch's build or tests on
  the host. It runs them in a throwaway container from the dev tools image,
  with the work tree mounted, a read-only Go module and npm cache, no network,
  no credentials and no home directory of a real user. Modules missing from
  the cache fail the gate rather than open the network.
- **in `ARB-canary` scratch servers**, under the same container limits, with
  no CLI logins, deterministic nodes only, and one opt-in call through a
  dev-only LunaRoute key with a small spend limit, the only network it gets.

The doers themselves (agent nodes) still execute commands inside their
harness's sandbox on the host, as every pipeline on the server does today.
That residual risk is accepted (DR-001); the cross-family review, the tamper
gate and the gate containers bound what a doer's output can do after the
doer has finished. The dev server runs only builds of `main` (reviewed and
merged), so it may hold logins.

**Review lenses** (`ARB-review`): hexagonal layering; authorization in the
service layer (handlers and MCP tools never bypass services); credential
safety; engine semantics (loops, resume, spawn and interactive rules from
`AGENTS.md`); migration safety; wiring and data provenance (every new producer
is constructed at the root and fed real inputs); dashboard behaviour; and test
honesty (no green theater).

**The canary set.** A fixed set of end-to-end scenarios that prove a built
binary still does what the pipelines depend on. Kept in `test/canary/`, run
against a scratch server through MCP and REST:

- a stub-provider run through every node type;
- a loop with a back-edge;
- spawn in both modes;
- pause and resume;
- a restart in the middle of a run;
- an interactive turn;
- one cheap real LunaRoute call;
- a remote-runner dispatch once that ships.

The set grows with each epic's evidence pack.

## 9a. Dev/test server and continuous deploy

- **Where.** A Docker container on the prod host, listening on `:9090` and
  reachable only from the local network, because the first remote runner must
  reach it.
- **Persistent mount.** One volume holds the server's home:
  - `config.yaml`, the env file and the master key (dev's own, not prod's);
  - the SQLite database;
  - workspaces and the libraries;
  - the CLI login folders for claude, codex, pi and gh.

  Container rebuilds and reboots keep all of it.
- **Image.** All agent CLIs and the tools the gates need are installed in the
  image. Pipelines never install software. Logins are done once, by hand, into
  the mounted folders. Dev shares the owner's Claude and Codex subscription
  quotas with prod.
- **Limits.** The container gets a memory limit, so dev and its canaries can't
  starve prod.
- **Build once.** CI builds the `arbitron` binary for each merge to `main` and
  publishes it as an artifact named by commit. The same binary goes into the
  dev image and, later, onto prod. Promotion moves a known, tested build, never
  a rebuild.
- **Pull-based deploy, not push.** The CI runners are Docker containers, and
  giving a CI job the Docker socket gives every job the host. That matters more
  because the repo is public. So a host-side systemd timer polls for the newest
  `main` artifact and redeploys the dev container when it changes. It accepts
  an artifact only when the GitHub API shows it came from a `push` run of this
  repo's build workflow on `main` whose head SHA is the current `main`, and
  the binary's SHA-256 matches the checksum that run published. After the
  deploy, it runs the canary set against dev and records the result next to
  the build (`<dev root>/builds/<sha>/canary.json`).
- **Canary cycles.** The timer also reruns the canary set against the current
  build every 6 hours. One canary cycle is one full, passing run of the set
  against that build; a promotion candidate needs the post-deploy run and at
  least one scheduled run after it.
- **MCP.** Orchestrator sessions configure two servers: `arbitron-prod`
  (:8080) and `arbitron-dev` (:9090).

## 9b. Promotion to prod: `scripts/ops/promote-prod.sh`

Promotion is a script, not a workflow. A workflow on prod can't restart the
server it runs on: it would be marked failed partway through its own deploy.
The script is in this repo and tested with bats. The ARB orchestrator runs it
as a transient system unit (`systemd-run --unit=arbitron-promote …`), so it
survives the orchestrator's terminal session and can stop and start the
`arbitron` system unit. Its log is the unit's journal plus a copy under
`~/.arbitron/promotions/<timestamp>/`.

1. **Preconditions.**
   - The candidate build's dev canary passed, for at least one canary cycle
     after the post-deploy run (§9a).
   - The owner has approved promoting this build, and any workflow or library
     diff that goes with it.
2. **Maintenance flag.** Write `~/.arbitron/maintenance` (JSON: by, reason,
   started_at, build). Every dispatcher and orchestrator watch honours it (§11).
   The flag binds only cooperating sessions, so the script does not rely on it
   alone.
3. **Hold and pause.** The server honours the maintenance flag itself
   (DR-001): while the flag file exists, the queue starts nothing, schedules
   and webhooks enqueue without starting, and a trigger queues instead of
   running. The flag lives on disk, so the hold survives the restart in step
   6 and lasts until step 9. Until a build with the hold is on prod (the first
   promotion installs it), the script holds admission itself:
   - Record every `running` instance in a promotion manifest, then pause them.
   - Sweep: re-list `running` instances every few seconds and pause any that
     started since (queued work admitted as capacity freed, schedules,
     webhooks, direct API calls). Each one joins the manifest.
   - Leave `waiting` and `queued` instances alone; they survive a restart.
4. **Drain.** Both signals must hold, through two consecutive sweeps:
   - the server process has no child processes (subprocess harnesses);
   - no node execution is recorded as running (in-process provider calls such
     as HTTP chat calls have no child process).

   Missing agent processes alone are not proof that nothing is running. Give
   up after a set timeout, report, and leave everything paused for the
   owner's call.
5. **Backup.** Take an online SQLite backup and verify it (integrity check and
   a row count of the instance table). Keep the previous binary.
6. **Swap.** Stop the `arbitron` unit immediately after the last clean sweep,
   install the binary, start it, and wait for `/api/v1/health`. Without the
   server hold (first promotion only), an instance admitted in the gap between
   the last sweep and the stop is marked failed by the restart; the script
   lists such instances for a retry.
7. **Post-swap checks, before any real work resumes.** These are the only
   checks that run against prod, and they are not pipelines:
   - health, version and migration state;
   - read-only API checks (list workflows, profiles, instances; confirm the
     hold is reported and nothing has started).

   The canary set never runs against prod; it ran against this same binary
   on dev (step 1).

   Up to here no real work has run since the backup, so **rollback** is safe:
   restore the binary and, if a migration ran, the database; restart; then
   continue at step 8 on the old build.
8. **Resume** exactly the instances in the manifest, one by one, children
   before their `wait_for_child` parents. For each, accept `running`,
   `queued`, `waiting` or a terminal state that a cascade explains, and check
   that it gained no duplicate chain (no overlapping `node_executions` for the
   same node). Any `wait_for_child` parent whose child reached a terminal state
   during the pause is listed for the orchestrator to act on.
9. **Clear** the flag and tell the other orchestrators.

After step 8, a problem is fixed forward, or rolled back by binary only when
no migration ran. The database is never restored once real work has resumed,
because that would discard committed progress while its external effects
(pushes, PRs, messages) remain.

**Workflow and library changes.** Boot seeding is create-if-absent and never
overwrites, so a binary swap does not update existing workflows or `_lib`
files. Within the same window, after step 7 and still under the hold, the
script applies the owner-approved change set through MCP (`workflow_update`,
`workflow_write_file` and `workflow_delete_file` with `scope: "shared"`,
which are admin-only and audited):

- **Snapshot first.** For every path in the change set, record whether it
  exists and, if so, its content (manifests included).
- **Apply** additions, modifications and deletions in order, logging each.
- **Verify** by reading every path back and comparing with the change set.
- **Rollback** after any failure, partial or not, works from the snapshot,
  not the log: restore each path that existed to its recorded content, and
  delete each path that did not exist. Then verify against the snapshot.

The dry run on dev exercises steps 1–5 and a full apply, verify and
rollback of a sample change set with an addition, a modification and a
deletion.

The server hold is a product change, small and opt-in (a configured flag
path). It is built during bootstrap, before `promote-prod.sh` is first used,
and is the first build that promotion installs.


## 10. Escalation

- **Two strikes.** A task voided twice by the tamper gate, or failing its gates
  twice, moves to the rescue doer.
- **Review over budget.** More must-fix findings than the shape allows promotes
  the work (`ARB-fix` → `ARB-slice`).
- **Gaps.** A slice blocked on a gap becomes a decision request, and only that
  slice waits.
- **Repeat failure.** The same failure twice after a fix stops the pipeline and
  reaches the owner as a decision request.
- **Regressions get owners.** A gate failure that is not in the baseline and
  not caused by the slice's own diff becomes an `ARB-fix` run, dispatched at
  once. It never becomes a standing `BLOCKED` note.

## 11. Orchestration

A Claude Code session in a long-lived terminal session on the server host,
running under a `/goal` (draft below). Other projects that share the server
may run their own orchestrator sessions on the same host; the sessions can
message each other. The cycle is: read state → check runs → act → dispatch →
write the books → sleep. It also runs an hourly watch (CronCreate) for stalls,
waiting interactive steps, quota and provider errors, unrecorded endings and
orphan processes.

**It operates prod for every project.** The ARB orchestrator is the only
session that promotes builds to prod and runs the pause protocol (§9b), for
all running instances, not only `ARB-*`. Other orchestrators never restart
prod. They ask the ARB orchestrator when they need a fix deployed.

**The pause protocol** is written into every orchestrator's operating
instructions:

- **While `~/.arbitron/maintenance` exists**, no orchestrator, dispatcher or
  watch triggers, resumes, retries or cancels any run. Paused runs are
  expected. Watches only observe and journal.
- **The ARB orchestrator** writes the flag, pauses, drains, promotes, resumes
  exactly what it paused, clears the flag, and messages the other sessions with
  the result.
- **After the flag clears**, each orchestrator reconciles its own runs. In
  particular, it checks `wait_for_child` parents whose children finished during
  the pause.

**State** lives in this repo, in the open, as part of how Arbitron is built:

| Path | Contents |
|---|---|
| `docs/state/orchestrator/STATUS.md` | One page: current epics, in flight, blocked, open decision requests, next 3 actions. Overwritten |
| `docs/state/orchestrator/inflight.md` | Every in-flight run: instance id, workflow, branch, purpose, started, last checked, state |
| `docs/state/orchestrator/journal/YYYY-MM-DD.md` | Append-only log, including a summary of every interactive session answered on the owner's behalf |
| `docs/state/epics.md` | Each epic's slices, their status and evidence |
| `docs/decision-requests/` | DR pages and `index.html` |

`docs/decisions/` (the decision records, §12),
`docs/state/orchestrator/arbitron-export/` (§13), and the journal's
summaries of interactive sessions are books too: everything published from
the orchestrator goes through the same check.

Bookkeeping PRs touch only these paths, run no CI except the redaction check,
and are self-merged. **The redaction check**
(`scripts/ops/redaction-check.sh`) is a script that fails a pull request
whose book changes, commit messages, title or body contain secrets or
credential-shaped strings, webhook URLs, IP addresses, hostnames,
home-directory paths, personal email addresses, or names on a private
denylist (other projects that share the server, other people). It runs on
every pull request, not only bookkeeping ones, because `ARB-docfix` writes
decision records. The books are public, so nothing about the host or other
projects goes into them; every page or export from the books passes the
check before it is published anywhere, including as a private artifact.
The check runs **before** anything is public: a `pre-push` hook
(`scripts/ops/hooks/pre-push`) scans the books before the first push of a
branch, and the orchestrator scans a PR's title and body before creating
it. The `books` CI job, run from the base branch so a PR cannot change the
check that judges it, is the backstop.

**Concurrency.** Prod caps are 20 per user and 40 global. In local mode every
project runs as one user, so the per-user cap is the real limit, and Arbitron
can't enforce a split within one user. Each project's dispatcher therefore
counts only its own workflow prefix and keeps to its own share:

- **`ARB-epic`'s dispatcher** counts only `ARB-*` runs and keeps at most 6 in
  flight.
- **Other projects' dispatchers** own their own shares, and every dispatcher
  dispatches nothing while the maintenance flag exists.
- A few runs are left free for hand-triggered work.

**Draft goal:**

> **Goal.** Land Arbitron work through `ARB-` pipelines that the orchestrator
> dispatches and keeps the books on, starting with remote runners live on
> prod. Every change merged to `main` came from an `ARB-` run (bookkeeping
> excepted). Every pass is judged by a family other than its doer's. Gates are
> scripts. Gaps become decision requests and are never filled silently. Every
> merge to `main` reaches dev automatically. Prod changes only through
> `promote-prod.sh` under the pause protocol, after the owner approves the
> build. Stop and ask when a decision can't be undone and the docs don't
> answer it, when the same failure repeats after a fix, or when something would
> touch prod outside promotion, money or another person. Never modify other
> projects' workflows or private libraries, the generic shared workflows on
> prod, or the shared `@lib` on prod, except through promotion.

**Done when** (first goal): the remote-runners epic is merged to `main` and
promoted to prod. The owner's laptop, which already has every harness logged
in, has run real work as a remote runner against dev and then prod. The canary
set includes a remote-runner dispatch and passes.

## 12. Decision requests

One self-contained HTML page per request in `docs/decision-requests/`. The
page is public once merged. For answering, the same page (after the redaction
check) is also published as a private artifact, answered with one line
(`Answers to DR-NNN: 1A, 2B`), and closed in two ways, both required:

1. **A decision record** per answered question in `docs/decisions/NNNN-slug.md`
   (context, decision, consequences, source DR).
2. **The docs updated.** Every spec, design, plan or contract the answer
   changes is updated to state the outcome, and so is every document further
   down the chain that depends on it (a spec change reaches its designs, plans
   and open slice plans). Product docs state the rule plainly and don't cite
   the record number.

An `ARB-docfix` run does both in one PR, and its judge checks that no
downstream document still contradicts the decision.

## 13. Bootstrap order

1. This doc, approved (done 2026-11-30). Queue caps are done (§11).
2. **Dev server** (§9a):
   - image with every CLI and gate tool;
   - persistent mount;
   - firewall rule for 9090;
   - the `arbitron-dev` MCP entry;
   - logins done by the owner.

   Then the CI artifact, the host-side deploy timer and the first canary set.
3. **Library.** Write `@lib/arb/` (no shared kit yet; each project's library
   stays separate and free to evolve):
   - `init.sh`: branch policy `arb/<slug>`, resume from merge-base;
   - `preamble.md`: AGENTS.md rules, hexagonal layering, never invent a
     contract, no whole-disk searches, never change the machine, honour the
     maintenance flag;
   - `risk.sh`, `gates.sh` with the test semaphore, `tamper-gate.sh`,
     `slice-check.sh`, `mark.sh`, `finalize-pr.sh`.

   Each script has bats tests. The sources live in this repo, installed to the
   private lib.
4. **Profiles** (§8), each proven with `ARB-smoke`.
5. **Baseline and gate sizing.** `ARB-baseline` on current `main`, then
   `ARB-gate-smoke` at 1, 2 and 4 concurrent suites to size the semaphore
   (§6).
6. **Workflows**, each smoke-tested before real use: `ARB-fix`, `ARB-review`,
   `ARB-docfix`, then `ARB-slice`, `ARB-epic`, `ARB-sync`, `ARB-contract`,
   `ARB-canary`, `ARB-workflow`.
7. **The server maintenance hold** (§9b), then **`promote-prod.sh`** with bats
   tests, then a dry run against dev that stops before the swap and rehearses
   the workflow and library apply-and-rollback. The first real promotion is announced to all orchestrators
   ahead of time.
8. **The `/goal` orchestrator** starts on remote runners (§14). The pause
   protocol goes into every orchestrator's instructions.

Workflow definitions are built live through MCP and exported to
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
- **Testing the feature.** Once it lands, the owner's laptop, which already has
  every harness logged in, is the first remote runner. It dials in to dev
  first, then prod after promotion. The spec's macOS-runner scope is
  unchanged. "Runners in Docker" elsewhere in this doc means the GitHub CI
  runners, not Arbitron remote runners.

## 15. Decisions (the owner, 2026-11-30)

1. **Orchestrators:** Claude Code sessions in long-lived terminal sessions on
   the server host, one per project.
2. **Caps:** 20 per user, 40 global. Each project gets a share, enforced by its
   dispatcher counting its own prefix; ARB's share is 6, with a few runs left
   free for hand-triggered work.
3. **Shared machinery:** copy now; keep each project's library separate and
   free to evolve.
4. **Decisions:** both a record in `docs/decisions/` and updates to every
   affected doc and its downstream docs (§12).
5. **Deploys:**
   - Prod is never stopped without warning and preparation. It is paused,
     in-flight nodes finish naturally, it is deployed, then the paused runs are
     resumed (§9b).
   - Every merge to `main` deploys to the dev/test container (§9a). Prod gets
     builds only by promotion from dev.
   - The ARB orchestrator runs this for all projects' instances.
6. **Branches:** `arb/<slug>`.
7. **Test concurrency and LunaRoute:** not capped on assumption. Measure first,
   and buy more LunaRoute priority only when it is shown to be the
   bottleneck (§6).
8. **The books are public** (decided 2026-12-01): the orchestrator's state,
   journal, decision requests and decision records live in this repo, behind
   the redaction check (§11).

## 16. Risks

| Risk | Mitigation |
|---|---|
| Tooling becomes the project | Build the minimum set (§13 steps 2–5), then improve it while remote runners runs through it |
| A deploy breaks prod and the pipelines that would fix it | Every build is proven on dev first; promotion keeps a backup and the previous binary, runs canaries after the swap, and rolls back automatically |
| Pause/resume forks a duplicate run chain | Drain until the server has no child processes before the swap; check for overlapping node executions after resume |
| Another orchestrator resumes or dispatches during a promotion | The maintenance flag, honoured by every dispatcher and watch; written into every orchestrator's instructions |
| A CI job gets control of the host | Pull-based dev deploys from a host timer; CI jobs never get the Docker socket |
| ARB starves other projects, or the box overloads | Separate concurrency shares; the Go test semaphore; LunaRoute lanes counted across projects |
| GLM quality on engine work | Cross-family judges, two on R3; rescue doer after two strikes |
| The orchestrator answers its own questions in an echo chamber | Answers come only from the spec, designs, contracts and AGENTS.md; gaps become decision requests; every session is journaled |
| Agents weaken tests to pass | Tamper gate with forced voids for skips, deletions and timeout raises; mutation testing on R2/R3 |
| Present-but-not-wired producers | Vertical slices with a root test; the wiring lens in review |
| The public books leak host details, secrets or other projects | The redaction check on every bookkeeping PR (§11) |
| Linux-only or macOS-only test behaviour | Baselines recorded on the Linux host; macOS sandbox paths (Seatbelt) flagged as such in their tests |

## 17. Amendments after cross-family review (2026-12-01)

A GPT review of this design found defects, fixed above:

- **Promotion** (§9b): the script holds admission itself by sweeping and
  pausing, drains on two signals (no child processes, no running node
  executions), and runs its post-swap checks and rollback decision before any
  real work resumes. The database is never restored after real work has
  resumed. Workflow and library changes have an explicit apply and rollback
  path, rehearsed in the dev dry run. A server-side admission hold is left for
  a later slice.
- **Untrusted code** (§9): where branch code runs and with which credentials;
  the dev deploy timer verifies an artifact's origin and checksum (§9a).
- **Judge routing** (§8): the family rule covers every author, R3 panels are
  two families other than the author's drawn from Claude, GPT and DeepSeek,
  and a pass with no eligible panel blocks.
- **Scope** (§6): every path outside `scope_paths` is a forced void.
- **`ARB-sync`** (§9) targets the PR's actual base and re-reviews if it moves.
- **Public boundary** (§§11, 12): every book path, decision records and
  exports included, plus commit messages and PR text, passes the redaction
  check before publication anywhere.
- **Orphan reaping** (§3): verified ownership, never command lines; the
  earlier claim about `pi` argv was wrong for Arbitron's adapter.
- Canary cycles (§9a) and the sqlc gate (§6) are defined precisely.

Round two (same day) settled four judgment calls through DR-001, each
reversible and taken on its recommendation: the server enforces the
maintenance hold (built in bootstrap); branch builds and tests run in gate
containers, and the doers' host sandbox is an accepted residual risk; the
watch reports orphans and never kills them until subprocesses carry their
instance; and generic topology (default ports, a dev container beside prod,
the owner's machine as the first runner) stays public as part of the method,
while host names, addresses and firewall details stay out. It also fixed:
rollback of workflow and library changes from a snapshot, the hold surviving
the restart, no canary on prod, and the redaction check running before
anything is pushed.
