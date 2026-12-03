# Remote Runners — Handoff (2026-11-30)

This file holds the operator and session state that lives outside the pipeline
manifest. It was written when the work moved from the Mac "dev" Arbitron to the
WorkerBee "prod" Arbitron. The machine-readable state is in
`.arbitron/pipeline/remote-runners.json` (stage history) and
`.arbitron/pipeline/remote-runners.baseline.json` (branch-point test baseline).
Both are committed on this branch.

## Where things stand

- **Branch:** `dev-remote-runners-2026-11-19-57bc840c`. At handoff it was
  521 commits ahead of `main` and 49 behind.
- **Stages:** ideate, spec, design and plan are done. implement is `blocked`.
  harden, refine (ralph-loop) and review have not run.
- **Last run (dev):** feature-pipeline `0e5afbce` and its implement child
  `9028c97b` ran from 2026-11-27 to 2026-11-28. The run halted cleanly as
  `blocked` (it did not crash). All of its work is pushed; the last commit is
  `df3f3093 chore(pipeline): record implement blocked`.
- **Implement progress across passes:** 47 → 47 → 43 → 39 → 20 tasks with
  unchecked steps.

### Last blocked reason

> Phase 3 Task 11 (final verification gate) blocked: existing verification
> failures plus missing session recovery/resource producers, and the pass found
> no remaining step that could proceed on its own; 20 tasks remaining.

### Open tasks (unchecked steps / `> BLOCKED` notes)

| Phase | Task | Open | Notes | Subject |
|---|---|---|---|---|
| 3 | 11 | 1 | 11 | Stale copies, copy inventory, workspace removal |
| 3 | 13 | 3 | 26 | Group workspace integration + P3 composition root |
| 3 | 15 | 5 | 12 | Advertised native agent sources, local execution |
| 3 | 16 | 2 | 6 | Local checkpoints for non-portable homes (RR-17) |
| 4 | 1 | 1 | 6 | Session config, migration 045 |
| 4 | 4 | 1 | 1 | Claude Code SessionPortability (RR-13) |
| 4 | 5 | 1 | 1 | Codex SessionPortability |
| 4 | 6 | 2 | 8 | Atomic session/workspace turn checkpoints |
| 4 | 7 | 3 | 6 | Interactive placement pinning |
| 4 | 8 | 3 | 7 | Session mover |
| 4 | 9 | 10 | 4 | Mid-turn recovery |
| 4 | 10 | 24 | 6 | Between-turn recovery, startup scan, drain |
| 4 | 11 | 11 | 7 | Portable group-resolution staging resources |
| 4 | 12 | 12 | 9 | Remote token streaming, session protocol |
| 4 | 13 | 20 | 4 | P4 composition root, e2e session continuity |
| 4 | 14 | 5 | 3 | Runner detail pinned sessions |
| 5 | 3 | 1 | 3 | Pool view |
| 5 | 5 | 1 | 2 | Runner detail view |
| 5 | 7 | 2 | 8 | Run graph runner colours, move badges |
| 5 | 8 | 1 | 3 | Wiring (Pool routes, NavBar, embedded dist) |

Phases 1 and 2 have no unchecked steps. Several P1 notes still describe
fixture or gate problems that were worked around, not fixed: P1 T10 Codex
enforcement, P1 T13 FullHost source count (7 vs 8), and P1 T16 root-gate
timeouts. Read them before trusting a "Phase 1 done" claim.

## How to unstick (what worked on 2026-11-23)

The implement loop cannot resolve these blockers by itself. A human-directed
pass edits the plans (docs only), then implement resumes.

1. Read the newest `> BLOCKED` note in each open task. Sort each one into a
   bucket:
   - **Missing producer:** a task consumes a type or function that no task
     builds. Add the producer step to the right task.
   - **Fixture or test contradiction:** the plan's immutable test conflicts
     with existing code or another plan. Authorize the exact fixture edit in
     the plan.
   - **Gate fails on unrelated tests:** a broad "whole suite must pass" step
     fails on pre-existing or out-of-scope failures. Relax that step to the
     baseline-relative rule: no NEW failures vs `remote-runners.baseline.json`,
     and the step's own named tests pass.
   - **Real decision:** needs the user. Ask, then record the answer in the
     plan and in `2026-11-20-contracts.md`.
2. Every task must keep real `- [ ]` checkbox steps. The implement preflight
   (`stepless` guard) treats a checkbox-less plan as done.
3. Commit the plan edits on this branch and push. Then resume the pipeline.

## Locked decisions (user, 2026-11-23)

- **P1 T10:** build Codex context/tool enforcement. Refuse any scope that
  codex-cli cannot enforce, with `ErrToolScopeUnsupported`; never widen access
  silently.
- **Also accepted at their recommended answers:**
  - boot-ID stale-holder recovery;
  - transcript-rebuild moves for opencode and pi;
  - recoverable errors keep a turn intent pending;
  - the e2e test runs the runner binary as a subprocess;
  - a `ToolPolicy` capability field;
  - `<ConfigDir>/capabilities.yaml`;
  - symlinks kept as written;
  - `Store.Prune`.

## Phase 4 recovery and resolution contract corrections

The Phase 4 plans were corrected to match the answered Phase 4 gaps:

- **First turns after a restart** are stopped and re-run, never adopted live. The
  server proves the old first turn stopped (for a remote runner, its terminal
  result after a cancel), releases its workspace claim and then its turn
  lease, and re-runs the step with the same rendered prompt and nonce, with a
  visible restart notice. A durable query on pending first-turn intents keeps
  hub reconnects, generic crash recovery and pool recovery off those runs
  from the first connection, whether or not the startup scan has run. A
  first-turn intent that can never resume is closed with a recorded outcome.
  Resolution first turns follow the same rule. Later turns keep the
  adopt-or-stop-and-resend rule.
- **Workspace attempts** for a step carrying a resource (a merge resolution) key
  their claim, workspace home and generation, checkpoint storage and transfer
  token to that resource; otherwise they key to the run as before. The job key
  and ledger fences keep the parent run. The workspace dispatch and the runner
  carry `RunID` (the parent run) and `StorageID` (the run or the resource);
  `BaseRef` and the fence key name `StorageID`. Stream operations may use a
  workspace when a resource descriptor is present. There is one move path.
- **Closed resolutions.** Once a resolution attempt is closed, nothing more is
  copied in from it. The close is retried until it holds, including when the
  session already ended. A discarded committed result is recorded as a visible
  event. A normal end closes the resource after its result is applied, and
  private resource copies are cleaned up after close.

Contracts §26 is the authoritative statement of these rules. The design, spec
and ideas pages state them in prose. The checked steps of every plan are
unchanged: they record what was built and verified, which is run-keyed
workspace and recovery code. Live first-turn adoption was never built: it
existed only as unchecked plan text (P4 T10 Cycles 4 and 6, for example
`AdoptedTurns`), which is now marked superseded, and the engine has no
`ResumeFirstTurn` yet. Each affected plan gains an unchecked,
requirement-level section with named failing tests; the implementing run
writes the code under TDD. This adds implementation work, in this order:
migration 049 (P4 T1 Cycle 2b) and the registry producers (P4 T11 Cycle 8
R0) first; then P4 T2/T3 and P3 T5–T9 (P3 T7 includes the move-import
lookup P4 T8 needs); then P3 T10–T14 and P4 T8; then P4 T10–T12; P4 T13 last.


| Plan | New unchecked section |
|---|---|
| P3 T5 | Resource-keyed promotion and replay |
| P3 T6 | Resource-keyed workspace attempts |
| P3 T7 | Resource-scoped transfers |
| P3 T8 | Resource-keyed workspace dispatch |
| P3 T9 | Terminal result after cancel (replaces the typed stopped acknowledgment); resource-keyed runner workspaces |
| P3 T10 | Resource-keyed recovery and the first-turn barrier |
| P3 T11 | Resource-keyed copy deletion |
| P3 T12 | Resolution homes in drain, revocation and maintenance |
| P3 T13 | Stop evidence is the terminal result |
| P3 T14 | Resolution homes in runner detail |
| P4 T1 | Cycle 2b, migration 049 |
| P4 T2 | Cycle 2b follow-up, recovered-release marker |
| P4 T3 | Closed-intent outcome follow-up |
| P4 T8 | Cycle 4b, resource-keyed move and import ownership |
| P4 T10 | First-turn recovery under DR-002 (governs Cycles 4–7) |
| P4 T11 | Cycle 8, first-turn re-run, resource attempts, closed resolutions |
| P4 T12 | Cycle 7, resource storage through the session protocol |
| P4 T13 | Cycle 5, DR-002 wiring |

## Merge-time TODO

`reviewer-codex-medium` and `security-astra-high` have `allowed_tools` with
`Bash(gh:*)` / `Bash(git:*)`. After this branch is merged and deployed, P1 T10's
Codex policy refuses those scopes, so every launch of those profiles fails.
pr-review uses both. At merge, switch both profiles to a Claude backend
(MCP `profile_update`) and re-check pr-review's profile mapping. Do this on
every server that runs pr-review.

## Moving to WorkerBee prod: caveats

- **Instance history stays on dev.** Prod is a fresh database. A new
  feature-pipeline run in `resume` mode reads the manifest and skips the done
  stages. Nothing needs to be imported.
- **Baseline OS.** The baseline was recorded on macOS: 4 failing tests, all
  `test/lunaroute TestPiModelControlsInstalledSchema/*`. On Linux the
  pre-existing failures may differ, for example darwin-only or Seatbelt tests,
  and the gate would count those as NEW. Before resuming, run the baseline
  suites on Linux at the branch point (`git merge-base origin/main HEAD`) and
  compare. If they differ, re-record the baseline and commit it with a note.
- **harden** uses a sandboxed mutation run. Its sandbox suite behaviour was
  only proven on macOS (Seatbelt). Expect to check it on Linux when the run
  gets to harden.
- **Behind main.** Consider merging `origin/main` into this branch before the
  next pass. The 49 commits include CI on the WorkerBee runners (#13) and
  pipeline fixes.
- **Feature scope:** the feature is about macOS runners dialing in to the
  server. The server now runs on Linux, so the Linux server path is now the
  real deployment case, not a side case.
