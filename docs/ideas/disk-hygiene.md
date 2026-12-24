# Disk Hygiene: runs clean up after themselves, and Arbitron makes sure

**Status:** idea. §3a items 1 and 4 are built (see the note below); the rest is not started.
**Written:** 2026-12-23
**Scope:** everything a workflow run leaves on the host's disk. That covers the instance workspace, files workflows write outside it (the ARB trusted root, gate snapshots, gate containers), and the caches runs fill. It also covers who removes each one: the workflow, Arbitron, or both.
**Explicitly out of scope:** the database (instances, traces and audit rows stay), remote branches and PRs, and host provisioning beyond one recommendation in §6.

---

## 1. Why this exists

The production host crashed after about a month of use. WSL kept its disk on a dynamically expanding VHD. The VHD grew to about 400 GB, fragmented across roughly 1.5 million fragments, and WSL switched the disk to read-only. More than 200 GB of it was old run state: workspaces, clones and worktrees that nothing ever removed. Recovery took hours, and every in-flight run had to be restored by hand.

Arbitron runs long, unattended loops that fail and get retried often, by design. A run that fails leaves its files behind. So does a run that gets cancelled, a gate that gets killed, or a container that loses its owner. Without a cleaner, disk use rises with the number of failures, and failures are routine.

## 2. What exists today (grounding)

### Arbitron

- **Success path.** `domain/engine/workspace.go` `cleanupWorkspace` removes the instance workspace, but only from the happy-path completion site.
- **Failure path.** `warnWorkspaceRetained` (`domain/engine/engine.go:1296,1301,1327`) keeps the workspace of a failed instance, a set-completed-failed instance, or a retained group task. It logs a warning with the size. The workspace is kept on purpose, so a human can debug it and `instance_retry` can resume in it. **Nothing ever expires it.** Cancelled instances keep theirs too.
- **Precedent.** `parallel_group` already has a real pruner (`domain/engine/group_prune.go`, `GroupResourcePruner`). It releases a group run's snapshots and task workspaces once nothing can need them. It also runs an orphan sweep with a grace period (`GroupOrphanSnapshotGrace`). That design is the right shape to generalize.
- **No free-space check.** Nothing stops a run from starting on a nearly full disk.

### Workflows (the ARB set as the worked example)

- **Trusted root.** `scripts/arb/lib/trust.sh:166` sets it to `${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}`. It holds:
  - `repos/<run_id>`: a clone per run, made by `arb_sync` (`trust.sh:206-209`). Gates and checks read it, so it **must stay outside the doer's workspace**, where the doer could tamper with it.
  - `evidence/<run_id>/<head>/`: gate logs and summaries.
  - `baselines/` and the admission ledger.
  None of these is ever deleted.
- **Gate snapshots** are `mktemp -d` trees (`gates.sh:234`) under `/tmp`. The EXIT trap removes them, but a killed gate leaves them behind.
- **Gate containers.** They're removed by the gate's trap. Since PR #316, `gate-reaper.sh` removes containers whose owning gate is gone.
- **Per-script temp files** use `trap … rm -rf "$TMP"` throughout `@lib/arb`. That cleanup is fine.

### Measured on the host after recovery

Recovery deleted most of the old state, but these are already back:

| Where | Size | Notes |
|---|---|---|
| ARB trusted root `repos/` | 37 GB | 617 run clones of about 60 MB each, the oldest from Dec 1. None removed. |
| `workspaces/instances/` | 20 GB | 44 workspaces: 21 failed, 11 cancelled, 12 live. **None from completed runs**, so the success path works. |
| `/tmp` | 5.7 GB | Mostly gate snapshots from killed gates. |
| ARB trusted root `evidence/` | 5.5 GB | Gate logs, never removed. |
| Go build cache | 7.2 GB | It only grows. Go trims entries unused for 5 days, but doesn't trim by size. |
| Docker build cache | 8.1 GB | It only grows. |

**The lesson:** the state that piles up is (a) what failed or cancelled runs keep, and (b) what workflows write outside the instance workspace. Both are invisible to the one cleaner that exists.

## 3. The idea

Use two layers with clear ownership. **Arbitron is the guaranteed cleaner, and workflows are the fast path.**

A cleanup step inside a workflow runs only if the run reaches it. The runs that leave the most behind never do: failed, cancelled, crashed, timed-out, and paused-then-abandoned runs. Retries make it worse, because a workflow can't safely delete state that a later `instance_retry` will resume in. So workflow cleanup can't be the primary. It is still worth having, because it frees space minutes after a run instead of days after.

### 3a. Arbitron (new feature: the guaranteed layer)

> **Note, 2026-12-24.** Items 1 and 4 are done ([design](../superpowers/specs/2026-12-24-workspace-expiry-design.md), [decision 0195](../decisions/0195-workspace-expiry-is-on-by-default.md)). Two differences from the text below: there is no per-workflow limit, and item 4 reports only. Directories with no run are logged, never deleted.

1. **Expire retained workspaces.** A failed or cancelled instance's workspace is removed a configurable time after the instance turns terminal (default 7 days). A per-workflow setting can shorten or lengthen it.
   - The instance records that its workspace expired.
   - `instance_retry` on an expired instance fails clearly ("workspace expired; use rerun"). It must not resume in an empty directory.
   - `instance_rerun` is unaffected.
2. **Registered run artifacts.** A workflow can register paths *outside* the workspace that belong to a run, for example the ARB `repos/<run_id>` clone and its evidence directory, through a small port or a reserved output. Arbitron removes them on the same schedule as the workspace. This keeps the trusted-root design (the doer still can't reach those paths) while bringing them under one lifecycle. An unregistered path stays the workflow's own problem (3b).
3. **Free-space check before a run starts.** Below a threshold (say 15% free, or a fixed number of GB, whichever is larger), new triggers are refused with a notification, and running instances are left alone. A full disk then fails loudly at admission, instead of quietly breaking the filesystem under live runs.
4. **Orphan sweep.** On a timer, find instance directories with no instance row, or whose instance is past expiry, and remove them after a grace period. This mirrors `GroupOrphanSnapshotGrace`.
5. **Visibility.** `system_config` or the dashboard shows:
   - bytes held per instance state;
   - the oldest retained workspace;
   - free space;
   - what the next sweep will remove.

### 3b. Workflows (the fast path, best effort)

- Success and failure end nodes remove what the run no longer needs. The success path already loses the workspace; this is for state outside it.
- **ARB specifically:**
  - Register `repos/<run_id>` and `evidence/<run_id>` with 3a.2. Until that exists, sweep them with a script keyed to the instance's terminal state and age. The `run_id` is in each instance's `init` variables.
  - Keep a short evidence window for runs whose PR merged (say 14 days), and the full window for failed runs.
  - Install `gate-reaper.sh` on a timer. It also removes `/tmp` gate snapshots whose gate is gone.

### 3c. Shared caches

Go build cache, Docker build cache and npm cache are host-wide, not per run. A weekly size-capped trim (`docker builder prune --keep-storage`, `go clean -cache` above a cap) belongs with the host's maintenance timers, not in Arbitron's run lifecycle.

## 4. Proposal sketch

1. **ARB sweep script now**, built through ARB-fix. It removes trusted-root clones and evidence for runs that ended more than N days ago, and installs the reaper timer. This is the cheapest fix for the largest item (37 GB).
2. **Arbitron workspace expiry** (3a.1), with the retry-after-expiry behavior and its tests.
3. **Free-space admission check** (3a.3).
4. **Registered run artifacts** (3a.2). Then retire the ARB sweep script in favor of registration.
5. **Orphan sweep and visibility** (3a.4, 3a.5).
6. **Remote runners.** Once the remote-runners epic lands, runners hold workspaces on other machines. The expiry and free-space rules must apply on the runner side too: a runner should refuse work below its own threshold and expire its own retained workspaces.

## 5. Design tensions and gotchas

- **Retry needs the workspace.** Expiry and `instance_retry` pull against each other. The expiry has to be long enough for a human to notice and retry, and a retry after expiry has to fail clearly rather than resume in an empty directory.
- **Paused instances.** A paused instance isn't terminal, but one paused for weeks is effectively abandoned. Should it expire? Should it warn first?
- **Trusted state can't move into the workspace.** The ARB clone lives outside the workspace precisely so the doer can't alter what the gates read. Any fix that "just moves it into `{{workspace}}`" breaks the tamper model. That's why 3a.2 registers paths instead.
- **Evidence is part of the record.** Decision records and journals point at gate evidence for failed runs. Retention should favor keeping failed-run evidence longer than passing-run evidence, and a record should never link to evidence it knows will expire, without saying so.
- **Deleting under a live process.** A sweep must never remove a path an active gate, container or doer is using. It should key off terminal instance state plus a grace period, never off file age alone.
- **Shared library scripts are live-read.** A sweep script in `@lib` that goes wrong deletes for every run. It needs tests and a dry-run mode, and its first runs should report what they would remove before deleting anything.

## 6. Host recommendation (not an Arbitron change)

Put WSL hosts on a fixed-size VHD, or compact the dynamic one on a schedule. A fragmented dynamic VHD can be flipped to read-only by WSL with plenty of logical free space left, so free-space checks alone don't protect against it.

## 7. Open questions

1. What's the default expiry for failed or cancelled workspaces: 7 days, 14 days, or until the next successful run of the same workflow and slug?
2. Should paused instances expire, and after how long?
3. How do workflows register run artifacts: a port the script calls through the API, a reserved output variable, or a manifest-level declaration?
4. What should the free-space threshold be: a percentage, an absolute number of GB, or both? Should it refuse all triggers or only agent-heavy ones?
5. Should Arbitron also trim the shared caches (3c), or leave them to host timers?

## Appendix: related

- `domain/engine/group_prune.go` is the existing pruner and orphan-sweep pattern.
- `scripts/arb/lib/trust.sh` and `scripts/arb/README.md` describe the ARB trusted root.
- PR #316 adds race sharding and `gate-reaper.sh` (gate container cleanup).
- `docs/ideas/remote-runners.md` covers runner-side workspaces (§4 step 6).
