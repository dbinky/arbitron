---
slice: METHOD-A5-pause-hold-engine
title: The engine pauses with a hold key and resumes only its own pause
depends_on: [METHOD-A4-pause-hold-store]
root_test: cmd/arbitron:TestPauseHoldEngine_Root
entry_point: PauseHold
scope_paths:
  - adapter/sqlite/instance_repo.go
  - adapter/sqlite/instance_pause_hold_test.go
  - domain/engine/engine.go
  - domain/engine/engine_spawn.go
  - domain/engine/pause_cascade.go
  - domain/engine/pause_hold.go
  - domain/engine/pause_hold_test.go
  - domain/engine/pause_hold_spawn_internal_test.go
  - cmd/arbitron/
  - docs/slices/METHOD-A5-pause-hold-engine.md
produces: [PauseHeld, ClearPauseHold, RestorePausedHeld, PauseHoldOf, MarkCascadePausedHeld, CascadePauseFromHeld, PauseHoldStore, SetPauseHoldStore, PauseHold, ResumeHold, ErrPauseHoldReplaced]
consumes: [instances.pause_hold, instances_clear_pause_hold, sqlite.InstanceRepo, Pause, Resume, RestorePaused, MarkCascadePaused, ClaimCascadePause, initDomainWithModelDependencies]
---

# METHOD-A5-pause-hold-engine

[Decision 0134](../decisions/0134-the-pause-skill-resumes-only-its-own-pauses-by-a-hold-key.md)
ties the hold key to each run's current pause and requires the restoring
write to check that key. A5 consumes migration 043's nullable column and
clearing trigger from the [A4 handoff](METHOD-A4-pause-hold-store.md#handoff-to-method-a5).
It implements the repository methods and wires them into the production
engine. [A6](METHOD-A6-hold-and-dismissed-flags.md) exposes `PauseHold`,
`ResumeHold` and the existing not-paused conflict mapping through REST, MCP
and `arb`. The engine is A5's only R3 area. The SQLite changes are confined
to the two Go files in scope.

## Repository and port

Define `PauseHoldStore` in `domain/engine/pause_hold.go` and follow the
existing setter pattern with `SetPauseHoldStore`. Implement the port on
`*sqlite.InstanceRepo` in `adapter/sqlite/instance_repo.go` using the
existing statement and rows-affected patterns. Keep the SQL in this file.
Wire `eng.SetPauseHoldStore(instanceRepo)` next to `eng.SetSpawnLinks` in
`cmd/arbitron/main.go`. An engine without a hold store rejects keyed calls
without any mutation and continues to serve plain pause and resume.

- `PauseHeld` conditionally changes a running or waiting named run to
  paused, sets its key and clears its stale cascade marker and
  `paused_from_state` in the same update. Zero rows returns
  `instance.ErrNotRunning`.
- `MarkCascadePausedHeld` mirrors `MarkCascadePaused` and writes the key
  in the same update as the paused state, the ancestor marker and the
  run's prior state. The update is conditional on running, waiting or
  queued, and returns false when it matches no row. Every already-paused
  run retains its own key, marker, restore state and timestamp. A losing
  pause writes nothing. Do no subtree marker cleanup.
- `PauseHoldOf` reads the run's nullable key. `CascadePauseFromHeld` reads
  `paused_from_state` from a descendant still paused with the requested
  key and ancestor marker, and reports whether the read matched. The read
  leaves the row intact.
- `RestorePausedHeld` reuses the four state-specific writes of
  `RestorePaused`. The executed `UPDATE` must require the target ID,
  `state = 'paused'` and equality to the bound key. The named-run form
  requires an absent cascade marker. The descendant form also requires the
  expected ancestor marker and clears both marker fields in the restoring
  update. A zero-row update returns `instance.ErrNotPaused`. Keep the
  existing queued timestamp and failed-node writes. A4's trigger clears
  the key on a successful state exit.
- `ClearPauseHold` acts only on a currently paused row carrying a key and
  reports whether it cleared one. It leaves state and `updated_at` alone.
  For plain repause of a keyed cascade descendant, combine key removal
  with the existing operator claim of its marker and prior-state fields
  in the same write. An unkeyed row continues through today's plain
  repause path.

## Engine behavior

- **Named pause.** `PauseHold(ctx context.Context, id uuid.UUID, key string) error` uses
  `authorizeIntervention` and refuses an empty key. After a successful
  `PauseHeld` it uses the plain own-pause path's effects: publish
  `instance.paused`, notify capacity if the run was running, record the
  intervention and cascade. An already-paused named run returns
  `instance.ErrNotRunning`, including one paused by an ancestor.
  A plain `Pause` of an already-paused run first tries `ClearPauseHold`.
  A successful clear records a pause intervention and returns without
  sweeping descendants. With no key to clear, plain `Pause` uses its
  existing claim, sweep and no-effect paths.
- **Named resume.** `ResumeHold(ctx context.Context, id uuid.UUID, key string) error`
  authorizes the named run. A non-paused run returns
  `instance.ErrNotPaused`. A paused run with no matching key or carrying
  a cascade marker returns `ErrPauseHoldReplaced`, which wraps
  `instance.ErrNotPaused`. A zero-row restoring write also maps to
  `ErrPauseHoldReplaced` if a re-read finds the run still paused, and
  otherwise to `instance.ErrNotPaused` when the run has left paused.
  Propagate storage errors. On success, record the resume and walk the
  named run's subtree with the same key and ancestor ID.
- **Cascades.** Carry the key through the walks in `pause_cascade.go`.
  Run `authorizeIntervention` for each descendant before reading its
  pause metadata or writing its row. Keep the visited set, cancellation
  detachment and existing rules for skipping a run and for stopping a
  branch on authorization or storage errors. A keyed pause uses
  `MarkCascadePausedHeld` on each eligible descendant. A keyed resume
  reads that descendant's own key, ancestor marker and saved state through
  `CascadePauseFromHeld`, then hands the saved state to the shared restore
  path with a closure over `RestorePausedHeld`. The read does not use
  `ClaimCascadePause`. A missing match leaves the descendant alone and
  continues the walk through its branch. The write rechecks the key and
  consumes the matching marker before any restore effects. The plain
  cascade uses its existing marker-based calls.
- **Shared restore.** Keep `restoreFromPause` for plain callers and route
  it and keyed callers through `restoreFromPauseWith`. Pass the selected
  restoring write into `resumePaused` and its running, timer and webhook
  helpers in `engine.go`. A child paused from queued keeps its original
  `queued_at`. Keep handling of timers and webhooks, including a webhook
  recorded while paused or one that expired. Keep the write and the
  existing walker handoff under `walkersMu` for a running restore.
  Publish events, notify capacity, start or hand off walkers, call
  terminal handlers and record interventions only after a successful
  restoring write.
- **Serialization and startup.** Hold an engine-local `interventionMu`
  across each of `Pause`, `Resume`, `PauseHold` and `ResumeHold`, from
  authorization through the cascade. The four operations never call one
  another under the lock. Cancel, failure, walker and webhook writes
  continue concurrently, so the storage predicates remain necessary.
  Also hold the lock throughout `pauseIfParentPaused` in
  `engine_spawn.go`. For a paused parent, read its current key and
  marker under the lock. Use the same authorized descendant pause
  path, with that key and with the parent's pausing ancestor, or the
  parent itself if it was paused directly. This covers the existing
  startup paths for both spawned workflows and group tasks.
- **Terminal callbacks.** Keep `OnChildTerminal` and the group terminal
  handler outside `interventionMu`. Under that lock, pass an operation
  context with a deferral list through the restore paths. Use
  `notifyChildTerminal(ctx, id)` from `resumeFromWebhookWait` and
  `failInstance` to append when that list is present and to notify
  immediately otherwise. Unlock before draining the list in order,
  including when a later descendant fails. Preserve the current detached
  callback context.

## Task 1. Wire durable keyed pause and resume through production

- [ ] Add `adapter/sqlite:TestRestorePausedHeld_UpdateChecksKey` in
  `adapter/sqlite/instance_pause_hold_test.go`. Wrap the existing SQLite
  driver in a test-only connector that records the executed statement and
  bound arguments while forwarding them to real SQLite. Run the real
  migrations and create paused fixtures. For each restore target
  (`running`, `waiting`, `queued`, `failed`), call `RestorePausedHeld` in
  a separate subtest with a matching key. Assert that the executed
  `UPDATE` has the paused-state and key equality predicates in its `WHERE`, with the
  requested key bound to the key predicate. Exercise the named and
  cascade forms including the marker predicate and consumption on the
  cascade form, the saved queue timestamp and the failed-node data. With
  a matching key but the wrong ancestor, assert the cascade write leaves
  the row intact.
  Give a paused row the wrong key for the restore and compare its state,
  key, marker, saved state, queue timestamp and `updated_at` before and
  after. Use a fixture `updated_at` distinct from the write clock. Run
  `go test ./adapter/sqlite/ -run '^TestRestorePausedHeld_UpdateChecksKey$' -count=1`
  and confirm the missing method fails the test build.
- [ ] Add the root test `cmd/arbitron:TestPauseHoldEngine_Root` in
  `cmd/arbitron/pause_hold_engine_test.go`. Use `initStartedDomain` for
  the production stack, as `bootGraphStateStack` does, and
  `maintenanceHoldConfig` for a reusable config with a temporary database
  and an existing queue hold file. Seed runs through `ds.instanceRepo`
  with real spawn links. Seed a non-admin owner through `ds.userRepo.Create`
  and use `adminCtxForLocalUser` for a distinct actor. Call
  `ds.eng.PauseHold(ctx, id, key)` and `ds.eng.ResumeHold(ctx, id, key)`
  directly in the root test's subtests. Inspect the persisted row
  metadata through the test database and audit through the engine. Set
  a distinct fixture `updated_at` before snapshotting a row that the
  operations must leave alone.
  - A run waiting on a future timer returns to waiting after a keyed
    pause and resume, with the pause and resume intervention rows.
    The wrong key leaves its pause intact. A plain repause replaces the
    key and leaves the run paused, so the former key gets
    `ErrPauseHoldReplaced` (also `instance.ErrNotPaused`) and a plain
    resume still restores the run. On separate fixtures, a keyed pause
    refuses an already-paused run and a keyed resume refuses a cancelled
    run with `instance.ErrNotPaused`.
  - Recreate an earlier cascade pause by plainly pausing a waiting
    parent with a queued child, then moving the parent through failure
    and back to a pausable state through the repository without resuming
    the child. Add a second queued child with its own known queue time.
    Use different timestamps and a same-priority queue peer to check
    ordering. Keyed pause of the parent stamps its key on the parent
    and the second child. Assert the first child's key, marker, saved
    state, queue time and `updated_at` are intact. Close the first stack
    and open a fresh one using the same config and SQLite file. Verify
    that the new stack sees the stored key and marker on the second
    child. A direct keyed resume of that child returns
    `ErrPauseHoldReplaced` and leaves its ancestor's pause intact. Keyed
    resume of the parent restores that child to queued at
    its original timestamp and consumes its key and marker. The
    earlier child still has the same paused row and metadata. A direct
    plain resume then restores the earlier child to queued at its
    original timestamp. Check the resulting ordering through
    `ds.queueMgr.QueuePositions` while the configured admission hold
    stays in place across both boots.
  - Use a non-admin department lead on a parent in the lead's department
    and a linked child visible to the lead but owned by another user in
    a department the lead does not lead. After the lead's keyed pause
    and keyed resume of the parent, compare the child's row with its
    original row after each call. Independently, use an admin to
    keyed-pause the parent and child, assert the child's matching key
    and marker, then keyed-resume the parent as the lead. Verify the
    parent resumes and the child's key, marker, saved state, state and
    timestamp are unchanged. This exercises resume authorization on a
    descendant otherwise eligible to restore.
  Run `go test ./cmd/arbitron/ -run '^TestPauseHoldEngine_Root$' -count=1`
  and confirm the missing keyed methods fail the test build.
- [ ] Add focused engine regressions in `domain/engine/pause_hold_test.go`.
  `TestResumeHold_ConditionalWrite` has a fake store refuse a restoring
  write while the row remains paused. For the named run, assert
  `ErrPauseHoldReplaced`, no walker, no resume event, no intervention and
  no cascade. For a matching cascade descendant whose write is refused,
  assert its marker survives and it has no restore effects.
  `TestPauseHold_NoStore` checks both keyed calls leave the run intact.
  `TestInterventions_Serialized` blocks a keyed pause inside its write
  using a channel and starts a competing plain pause or plain resume.
  Check that the competing call waits before its repository access and
  observes the held pause once released.
  `TestLosingPause_LeavesDescendantMarks` refuses the named pause write
  and checks that no descendant was written.
  `TestCascadeResume_LeavesHeldChildPaused` covers an independently held
  child under a plain parent pause and resume, and an earlier keyed
  cascade child with the same ancestor marker and a different key under
  a later keyed parent pause and resume. Compare the earlier child's
  key and restore metadata.
  `TestRepause_ClaimsHeldPause` covers the named pause and a keyed
  cascade descendant: the plain repause returns success, records the
  intervention, drops the key without changing the timestamp, and keeps
  the now operator-paused child paused through its ancestor's resume.
  `TestRepause_NoKeyLeavesTimestamp` checks the no-effect error and
  unchanged timestamp for an unkeyed paused leaf. Use fixture timestamps
  distinct from the write clock so unintended writes are visible.
- [ ] In `domain/engine/pause_hold_spawn_internal_test.go` add
  `TestPauseIfParentPaused_Serialized`. Block the late child's read of its
  paused parent and start the parent's keyed resume concurrently. Verify
  it cannot reach the store until startup releases the lock. Check that
  startup writes both the key and the pausing ancestor's marker, including
  for a parent paused by its ancestor. The corresponding resume restores
  the child and clears its key and marker. Add
  `TestTerminalCallbackOutsideLock` with a group terminal handler that
  calls plain `Pause` on an unrelated run. Resume a paused group task
  whose webhook expired and require the handler to run once and its pause
  to succeed, with a bounded completion check for a lock regression. Run
  `go test ./domain/engine/ -run 'ResumeHold|PauseHold|Interventions_Serialized|CascadeResume_LeavesHeld|Repause_|PauseIfParentPaused_Serialized|TerminalCallbackOutsideLock|LosingPause' -count=1`
  and confirm the regressions fail before implementation.
- [ ] Implement the repository methods, the engine port, the named paths
  and both keyed cascades above. Keep the per-row restore guard in the
  common SQL execution path for all four targets. Wire the real store in
  the composition root and include the startup serialization and terminal
  callback deferral in the same change.
- [ ] Run the repository test, the root test and the focused engine tests
  and see them pass. As a local negative control, remove only the key
  equality predicate and its bound argument from the restoring
  `UPDATE`, keeping any prior read and both state and marker predicates.
  Rerun `TestRestorePausedHeld_UpdateChecksKey` and observe its
  executed-statement assertion fail for all four restore targets. Restore
  the predicate and binding before completing the task and rerun the test.
- [ ] Run `go test ./adapter/sqlite/ ./domain/engine/ ./cmd/arbitron/ -count=1`,
  including the existing cascade, cancellation race and walker handoff
  tests. Run `gofmt -l` on the changed Go files and
  `go vet ./adapter/sqlite/ ./domain/engine/ ./cmd/arbitron/`. Require
  clean results and the ARB-slice gates on the completed change.
