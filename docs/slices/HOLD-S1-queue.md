---
slice: HOLD-S1-queue
title: The queue starts nothing while the maintenance flag file exists
root_test: cmd/arbitron:TestMaintenanceHold_QueueStartsNothing_Root
entry_point: initDomain
scope_paths: [domain/queue/, domain/config/, adapter/filesystem/, adapter/config/, cmd/arbitron/, docs/slices/HOLD-S1-queue.md]
produces: [Hold, SetHold, HoldFlagPath, FlagFileHold, NewFlagFileHold, HoldWatcher, NewHoldWatcher]
consumes: [initDomain, Manager, NewManager, QueueConfig, Evaluate, Enqueue]
depends_on: []
---

# HOLD-S1-queue

Decision 0001: the server honours the maintenance flag file, an opt-in config
path. This slice is the queue half: while the file exists, the queue admits
nothing new. When the file goes away, queued work starts as capacity allows.

## Covered, and not covered

Covered: every fresh admission through `domain/queue.Manager` (`Enqueue` and
`Evaluate`): triggers and reruns, spawned children, scheduled and run-now
fires, both kinds of group task, delay timers that fire, and receipts that
requeue an instance waiting on a webhook. Their existing behaviour is otherwise unchanged: a webhook timeout
still fails its instance, a paused instance still handles a receipt as today,
and a schedule collision is still skipped.

Not covered, and not to be changed by this slice: `Engine.Retry`, interactive
turns (including a group resolution's first turn), the hold report and the
write fence are later slices. A walker that continues its own parent in place
is not a fresh admission. An explicit resume of a paused running instance is
allowed by design. Do not change `domain/engine`.

## Contract (owned by this plan)

- **Config.** `QueueConfig.HoldFlagPath string`; YAML `queue: {holdflagpath: ...}`
  (flat key `queue.holdflagpath`, registered with an empty default next to
  `queue.globalcap` and `queue.perusercap`); env `ARBITRON_QUEUE_HOLDFLAGPATH`.
  Empty (the default) disables the hold: behaviour is exactly as today.
- **Port**, in `domain/queue`: `type Hold interface { Held(ctx context.Context) bool }`.
- **Manager.** `func (m *Manager) SetHold(h Hold)`, a setter like
  `SetWebhookRegistry`; no hold means today's behaviour. The hold is read live
  at every admission:
  - `Enqueue`: after the state reload, for a row still `queued`, if held it
    returns `(false, nil)` and leaves the row queued. A missing row, a reload
    failure and a row already past `queued` behave exactly as today (an
    already-running row still returns `true`). It reads the hold again
    immediately before its own `StartInstance`, after `canStartLocked`.
  - `evaluateLocked`: checks the hold at the top of every loop iteration and
    again immediately before each `StartInstance`, after the eligibility and
    capacity lookups.
  - The read immediately before each of the two `StartInstance` call sites is
    the admission boundary.
  - Held observations are counted: every time either gate observes held it
    increments a monotonic counter (`heldSeq`). The manager also keeps the
    highest acknowledged value (`ackSeq`). Work is pending while
    `heldSeq > ackSeq`. Unexported methods give the watcher the current
    `heldSeq` and let it acknowledge a value (acknowledging never lowers
    `ackSeq`).
- **Adapter.** `adapter/filesystem.NewFlagFileHold(path string) *FlagFileHold`.
  Held when `os.Lstat(path)` succeeds (any file type, including a dangling
  symlink). Only an error that `errors.Is(err, fs.ErrNotExist)` means clear;
  any other error means held (fail closed). One warning is logged on entering
  a stat-error episode; repeats are suppressed until an observation that
  succeeds or reports absent. Safe for concurrent callers. One instance is
  shared by the manager and the watcher.
- **Watcher.** `queue.NewHoldWatcher(hold Hold, m *Manager, interval time.Duration) *HoldWatcher`
  with `Start(ctx)` and `Close()`, started on the domain stack's `Start`
  lifecycle after queue recovery and joined on `Close`. The ticker is a
  private seam for tests. Semantics:
  - It owns a retry request (a bool), set on start and whenever a sample
    changes from held to clear.
  - On each clear sample (the first is taken immediately on `Start`): if the
    retry request is set or `heldSeq > ackSeq`, snapshot `heldSeq`, call
    `Evaluate`, and on nil acknowledge the snapshot only and clear the retry
    request. Observations counted during the evaluation stay pending, so the
    next clear tick drains them. On any error, acknowledge nothing, keep the
    retry request, log, and try again on the next clear tick.
  - Held samples do nothing. Cancelling ctx or `Close` stops it.
- **Wiring.** `initDomain` builds `FlagFileHold` and calls `SetHold` when it
  constructs the queue manager, before any queue recovery or admission, so a
  restart with the flag present admits nothing. Only the watcher (2s) starts
  later, in `Start`, after queue recovery. Both only when `HoldFlagPath` is
  set.

## Task 1: The hold port and the queue gate

- [x] Add `TestManager_Hold_EnqueueStaysQueued`, `TestManager_Hold_RunningRowStillTrue`, `TestManager_Hold_EvaluateStartsNothing`, `TestManager_Hold_RaisedMidDrain` and `TestManager_Hold_RaisedDuringLookup` in `domain/queue/manager_hold_test.go`: with a fake hold returning true, `Enqueue` of a queued row returns `(false, nil)`, the starter is never called and the row stays queued; an already-running row still returns `true`; `Evaluate` with eligible rows starts none; with two eligible rows and the hold raised by the fake starter after the first start, the second is not started; the hold raised inside the fake repository's `CountRunning`, inside `CountRunningByOwner` (both before returning spare capacity, through `Enqueue`) and inside `NextEligible` (before returning an eligible row, through `Evaluate`) gives zero starts, a queued row and `heldSeq` above `ackSeq`; with the hold false everything starts as today. See them fail to compile.
- [x] Add `Hold`, `SetHold` and the pending-drain flag in `domain/queue`, gate `Enqueue` and `evaluateLocked` as the contract says; make the tests and every existing `domain/queue` test pass.
- [x] Run `go test ./domain/queue/` and `gofmt -l domain/queue`.

## Task 2: The watcher

- [ ] Add `TestHoldWatcher` in `domain/queue/hold_watcher_test.go`, table-driven over scripted samples against a manager with fake repositories (the fake queue keeps returning an eligible row from `NextEligible` until `StartInstance` succeeds for it, unlike the existing cursor mock): first sample clear evaluates once; first sample held then clear evaluates once; a hold wholly between ticks (`heldSeq` raised by an `Enqueue`, samples clear) evaluates once; repeated clear ticks with nothing pending do not evaluate again; an evaluate error (including on the first clear sample) is retried on the next clear tick and disarms after success; a clear sample whose evaluation itself observes held (raised inside `NextEligible`), with the hold cleared before the next tick, is drained on that next tick and the row starts; `Close` and ctx cancellation return. See it fail.
- [ ] Implement `HoldWatcher` with the private ticker seam; make it pass.
- [ ] Run `go test ./domain/queue/`.

## Task 3: The flag-file adapter

- [ ] Add `TestFlagFileHold` in `adapter/filesystem/flag_file_hold_test.go`: an absent path is clear; a regular file, a directory and a dangling symlink are held; a path whose parent component is a regular file (deterministic ENOTDIR) is held; the warning is logged once for error, error, then again after a recovery (error, error, absent, error gives two warnings); concurrent `Held` calls are race-free under `-race`. See it fail.
- [ ] Implement `FlagFileHold` and `NewFlagFileHold`; make it pass.
- [ ] Run `go test -race ./adapter/filesystem/ -run FlagFileHold`.

## Task 4: The config key

- [ ] Add `TestLoad_QueueHoldFlagPath` in `adapter/config/loader_test.go`: nested YAML `queue: {holdflagpath: /x}` and the env var `ARBITRON_QUEUE_HOLDFLAGPATH` each set `QueueConfig.HoldFlagPath`; with both set to different values the env wins; unset leaves it empty. See it fail.
- [ ] Add `HoldFlagPath` to `domain/config.QueueConfig`, register the empty default and load it; make it pass.
- [ ] Run `go test ./adapter/config/ ./domain/config/`.

## Task 5: Wiring, through the real stack

- [ ] Add the root test `cmd/arbitron:TestMaintenanceHold_QueueStartsNothing_Root` in `cmd/arbitron/maintenance_hold_test.go`. The workflow is one script node whose `scriptFile` is a supporting file `ok.sh` containing `printf '{}\n'` (the script executor parses stdout as JSON). Call `initDomain` directly in the test body with a temporary config (database, workspace, `queue.holdflagpath` pointing at a file that exists), register `ds.Close` immediately after `initDomain` succeeds, call `ds.Start`, and trigger through `ds.eng.Trigger` as `layout_commit_rename_test.go` does. The persisted row is the oracle. Case one: `started=false` and the row stays `queued` for 3 seconds; remove the file and the row reaches `completed` within 10 seconds. Case two (held restart): trigger while held, close the stack, reopen the same database and workspace with the flag still present, call `Start`, and the original row stays `queued` for 3 seconds; remove the flag and that same row reaches `completed`. Case three (clear restart): as case two but the flag removed before the second `Start`; the row completes. Case four: no path configured completes as today. See it fail.
- [ ] Wire `NewFlagFileHold` and `SetHold` in `initDomain` where the queue manager is built, and the watcher (2s) in `Start` after queue recovery, joined on `Close`, when `HoldFlagPath` is set; make the root test and every existing `cmd/arbitron` test pass.
- [ ] Run `go test ./cmd/arbitron/` and `gofmt -l cmd/arbitron domain adapter`.
