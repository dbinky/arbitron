---
slice: METHOD-A5-pause-hold-engine
title: The engine pauses with a hold key and resumes only its own pause
depends_on: [METHOD-A4-pause-hold-store]
root_test: cmd/arbitron:TestPauseHoldEngine_Root
entry_point: PauseHold
scope_paths: [domain/engine/engine.go, domain/engine/engine_spawn.go, domain/engine/pause_hold_spawn_internal_test.go, domain/engine/pause_hold.go, domain/engine/pause_hold_test.go, cmd/arbitron/, docs/slices/METHOD-A5-pause-hold-engine.md]
produces: [PauseHold, ResumeHold, PauseHoldStore, SetPauseHoldStore, ErrPauseHoldReplaced]
consumes: [PauseHeld, ClearPauseHold, RestorePausedHeld, PauseHoldOf, Pause, Resume, InstanceRepo]
---

# METHOD-A5-pause-hold-engine

The owner's answer to DR-059 (question 1, option A), engine half. METHOD-A4
stores a hold key with a pause and gives `InstanceRepo` conditional writes;
this slice adds `Engine.PauseHold` and `Engine.ResumeHold` on them, so a
resume with a key restores a run only while its current pause still
carries that key, checked in the same database write. METHOD-A6 exposes
both through REST, MCP and `arb`. It touches one risk area, the engine.

## The contract

- **Pause and resume are serialized.** `Engine` gains an unexported
  `interventionMu sync.Mutex`. `Pause`, `Resume`, `PauseHold` and
  `ResumeHold` each hold it for the whole operation: the authorization
  load, every read and write, and the cascade over the run's descendants
  (`cascadePause` and `cascadeResume` already run synchronously inside the
  call). The guarantee is about pause and resume operations only: no two
  of them interleave, so a run's state, key and cascade marker that one
  read when it started are not changed by another pause or resume before
  it writes. Other writers are not serialized and keep today's behaviour:
  a walker moving a running run, a failure, a cancel (each restoring write
  is still conditional on `state = 'paused'`), and the webhook handler,
  which can record `webhook_received_at` on a paused run;
  `resumeFromWebhookWait` reads that field as it does today and keeps
  today's concurrency behaviour with the webhook handler. None of the four calls another while
  holding the lock (the cascade helpers call `restoreFromPause` and
  `pauseDescendant`, not `Pause` or `Resume`), so the lock is never taken
  twice. The server is one process over one SQLite database, so an
  in-process lock covers every pause and resume.
- **Terminal callbacks run after the lock is released.** Child-terminal
  callbacks (`OnChildTerminal`, which for group tasks calls the
  `GroupTerminalHandler`, documented in `domain/engine/group_dispatch.go`
  to run with no engine lock held) must not run under `interventionMu`: a
  callback that pauses or resumes would deadlock. Under the lock they can
  arise from the resume paths, for example `resumeFromWebhookWait` failing
  a run whose webhook expired while paused. So the operations that hold
  the lock carry a deferral list in their context; an unexported
  `notifyChildTerminal(ctx, id)` appends to it when the context carries
  one and otherwise calls `OnChildTerminal` at once, as today; the
  `OnChildTerminal` calls in `resumeFromWebhookWait` and `failInstance`
  go through it; and each lock-holding operation releases the lock, then
  runs its deferred callbacks in order. Calls outside a lock-holding
  operation (the walker's own failures, cancel, normal completion) behave
  exactly as today.
- **A late child's cascade pause is serialized too.** A child that starts
  while its parent is paused is paused at startup by `pauseIfParentPaused`
  (`domain/engine/engine_spawn.go`, called from spawn and group-task
  startup), which reads the parent's state and marker and then writes the
  child's cascade marker. That is a cascade pause made outside the four
  methods, so it also holds `interventionMu` for its whole body: its read
  of the parent and its marker write happen together, between pause and
  resume operations, never across one. A child paused this way therefore
  carries the marker of the parent's current pause, which that pause's
  resume restores; it cannot write a marker from an earlier pause after
  that pause was resumed and a newer one cleared stale marks. Its callers
  run on walker and startup paths, never inside one of the four methods,
  so the lock is not taken twice.
- **Port.** `domain/engine/pause_hold.go` declares `PauseHoldStore` with
  A4's four methods (`PauseHeld`, `ClearPauseHold`, `RestorePausedHeld`,
  `PauseHoldOf`), and `(e *Engine) SetPauseHoldStore(s PauseHoldStore)`, as
  the other `Set...` seams do. `cmd/arbitron/main.go` calls
  `eng.SetPauseHoldStore(instanceRepo)` next to `eng.SetSpawnLinks`. With no
  store set, `PauseHold` and `ResumeHold` return an error and change
  nothing, and `Pause` and `Resume` behave as today.
- **`PauseHold(ctx, id uuid.UUID, key string) error`.** Authorized as
  `Pause` is (`authorizeIntervention`). An empty key is refused. For a
  `running` or `waiting` run it pauses the run with `PauseHeld` (state and
  key in one write, which also drops any stale cascade marker), then does
  exactly what `Pause`'s own-pause path does after its state write: the
  `instance.paused` event, the capacity notice for a running run, the
  intervention record, and the cascade to the run's children
  (`cascadePause`). Only the named run carries the key; its children carry
  the cascade marker as today. A run in any other state, including one
  already paused (by anyone, or by an ancestor's cascade), returns
  `instance.ErrNotRunning` and changes nothing: the skill records only runs
  it paused itself.
- **A plain pause keeps today's marker behaviour.** `pauseOwn` is not
  changed: a stale cascade marker left on a run that failed and was
  retried is today's behaviour for plain pauses, and decision 0134
  concerns the hold. A held pause never keeps one (`PauseHeld` clears it
  in its own write).
- **A later pause replaces the key.** `Pause` on a run that is already
  paused (`repause`) now first clears its key (`ClearPauseHold(ctx, id)`),
  so a hold-keyed pause someone else has re-paused is no longer the hold's.
  When that cleared a key, the call had an effect: like today's claim of a
  cascade-paused run, it records the pause intervention and returns nil,
  without today's sweep of descendants. When no key was cleared,
  `repause` does exactly what it does today (claim a cascade marker, or
  sweep descendants, or return `instance.ErrNotRunning` when neither has
  an effect). Every write that takes a run out of
  `paused` clears the key too (A4's trigger). `ClearPauseHold` touches a
  run only when it has a key and never changes its state or `updated_at`,
  so a repeated plain pause of a run with no key behaves exactly as today,
  including its error and its API-visible timestamp.
- **A fresh held pause starts with no stale marks.** A run's descendants
  can still carry its cascade marker from an earlier pause that ended
  without resuming them: an operator pauses a parent (cascade-pausing its
  child), the parent fails and is retried, and the child stays paused with
  the parent's marker. If the parent is then held, the new cascade skips
  the already-paused child, but the hold's resume would claim that old
  marker and lift the child. A4's `PauseHeld` clears those marks in the
  same transaction as its pause write, only when that write succeeds, so
  `PauseHold` needs no separate step: a losing pause leaves the
  descendants untouched, and a crash or a failed statement leaves neither
  change. Those descendants stay paused as plain pauses, and the hold's
  resume restores only descendants its own cascade marked. A plain
  `Pause` keeps today's behaviour for descendants' marks (out of scope
  here: decision 0134 concerns the hold).
- **A cascade never lifts a held pause.** A held run never carries a
  cascade marker: `PauseHeld` refuses a paused run and clears the marker
  in its write. A cascade resume only restores runs whose marker names its
  ancestor (`ClaimCascadePause`), so it leaves every held run paused, with
  its key, and the cascade code in `pause_cascade.go` is unchanged.
- **`ResumeHold(ctx, id uuid.UUID, key string) error`.** Authorized as
  `Resume` is. It does what `Resume` does for a run's own pause, except
  that its restoring write is `RestorePausedHeld` with the key instead of
  `RestorePaused`. In `engine.go`, the body of `restoreFromPause` moves to
  a new `restoreFromPauseWith(ctx, inst, from, write)`, and the helpers it
  calls (`resumePaused`, `resumeFromWebhookWait`, `resumeFromTimerWait`,
  `resumeFromRunning`) take the restoring write as a parameter.
  `restoreFromPause` keeps its signature and calls `restoreFromPauseWith`
  with `RestorePaused`, so `Resume` and the cascade's call in
  `pause_cascade.go` (`resumeDescendant`) are unchanged and that file is
  not edited. `ResumeHold` calls `restoreFromPauseWith` with a closure over
  `RestorePausedHeld`. Before any write, `ResumeHold` checks the run: not
  `paused` returns `instance.ErrNotPaused`; paused with a different key or
  none (`PauseHoldOf`), or carrying a cascade marker, returns
  `ErrPauseHoldReplaced` (a new sentinel in `pause_hold.go`, wrapping
  `instance.ErrNotPaused`). If the held write still matches no row (the
  engine's own writes moved the run), `ResumeHold` reads the run: still
  `paused` returns `ErrPauseHoldReplaced`, otherwise
  `instance.ErrNotPaused`. On any of these there is no walker, no resumed
  event, no intervention record and no cascade resume. On success the
  cascade resume of the run's own subtree happens as in `Resume`.

## Task 1: Pause with a key, resume only that pause (root test)

- [ ] Add the root test `cmd/arbitron:TestPauseHoldEngine_Root` in
  `cmd/arbitron/pause_hold_engine_test.go`. It boots the production domain
  stack with `bootGraphStateStack(t)` (`cmd/arbitron/graph_state_e2e_test.go`)
  and creates runs through `ds.instanceRepo`, as
  `queue_ancestors_wire_test.go` does. The runs are owned by a non-admin
  user seeded through `ds.userRepo.Create` (as
  `mcp_shapes_admin_test.go` seeds `shapeUserID`), because the
  intervention recorder skips an owner acting on their own run; the test
  calls `ds.eng` under `adminCtxForLocalUser(t, ds)`, a different user, so
  the pause and resume rows are recorded. One subtest each:
  - a waiting run (with `WaitingUntil` in the future) is paused with
    `PauseHold(ctx, id, "hold-1")`, then `ResumeHold(ctx, id, "hold-1")`
    returns it to `waiting`, with the pause and resume intervention rows
    recorded;
  - after `PauseHold` with `hold-1`, a plain `Pause` of the same run
    (already paused) makes `ResumeHold` with `hold-1` return
    `ErrPauseHoldReplaced` (and `errors.Is(err, instance.ErrNotPaused)`),
    the run stays `paused`, and a plain `Resume` then restores it;
  - `ResumeHold` with `hold-2` after `PauseHold` with `hold-1` returns
    `ErrPauseHoldReplaced` and leaves the run paused;
  - after `PauseHold` and a cancel, `ResumeHold` returns
    `instance.ErrNotPaused` and the run stays `cancelled`;
  - `PauseHold` on a run that is already paused returns
    `instance.ErrNotRunning`;
  - a parent paused with `PauseHold` cascade-pauses its spawned child, and
    `ResumeHold` of the parent resumes both; `ResumeHold` on the child
    (cascade-paused, no key) returns `ErrPauseHoldReplaced` and resumes
    nothing.
- [ ] Run `go test ./cmd/arbitron/ -run TestPauseHoldEngine_Root -count=1`
  and confirm it fails to compile.
- [ ] Add `domain/engine/pause_hold_test.go` with
  `TestResumeHold_ConditionalWrite`, using a fake `PauseHoldStore` whose
  `RestorePausedHeld` returns `instance.ErrNotPaused` while the run stays
  paused: `ResumeHold` returns `ErrPauseHoldReplaced`, starts no walker,
  publishes no `instance.resumed` event and records no intervention. Also
  `TestPauseHold_NoStore`: with no store set, both methods return an error
  and the run is unchanged. Also `TestInterventions_Serialized`, two
  cases, each on a fresh running run: a fake store whose `PauseHeld`
  blocks on a channel until released; while one goroutine's `PauseHold` is
  blocked inside it, a second goroutine starts the competing operation,
  which does not reach the repository (a recording fake) until the channel
  is released, and then sees the held pause. In the first case the
  competing operation is a plain `Pause`, which then clears the key and
  leaves the run paused; in the second it is a plain `Resume`, which then
  restores the run. Also
  `TestCascadeResume_LeavesHeldChildPaused`: a parent and a running child;
  the child is paused with `PauseHold(..., "h1")`, then the parent with a
  plain `Pause` (the held child is already paused, so the cascade does not
  mark it); `Resume` of the parent restores the parent and leaves the
  child paused with key `h1`, and `ResumeHold` of the child with `h1` then
  resumes it. Also, in `domain/engine/pause_hold_spawn_internal_test.go`
  (an internal test, `package engine`), `TestPauseIfParentPaused_Serialized`:
  a parent paused with `PauseHold(..., "h1")` and a child created through
  the repository; an instance repository fake blocks
  `pauseIfParentPaused`'s read of the parent until released. While it is
  blocked, `ResumeHold(..., "h1")` is started from a second goroutine; the
  test checks it has not reached the store, releases the read, and waits
  for that `ResumeHold` to return nil. The child was paused with the
  parent's marker during `h1` and restored by `h1`'s resume. Only then, in
  sequence, does the test call `PauseHold(..., "h2")` and
  `ResumeHold(..., "h2")` of the parent: both succeed, and the child ends
  running, with no marker. Also `TestTerminalCallbackOutsideLock`: a
  group task whose `GroupTerminalHandler` fake calls `Pause` on an
  unrelated run when invoked; the task is paused while waiting on a
  webhook whose timeout then expires; `Resume` of the task returns (within
  five seconds, so no deadlock), and the handler ran once, after `Resume`
  released the lock, and its `Pause` succeeded. Also
  `TestLosingPause_LeavesDescendantMarks`: a parent and its child paused
  with the parent's marker (written as a cascade does), the parent then
  failed and retried; a fake store's `PauseHeld` returns
  `instance.ErrNotRunning` (the parent finished first); `PauseHold` of the
  parent returns that error and the child keeps its marker and from-state.
  Also `TestResumeHold_LeavesEarlierCascadeChildPaused`: a
  parent and a running child; a plain `Pause` of the parent cascade-pauses
  the child; the parent is moved to `failed` and back to `running` through
  the repository (the child keeps the parent's marker); `PauseHold` of the
  parent with `h1`, then `ResumeHold` with `h1`, restores the parent and
  leaves the child paused, and a plain `Resume` of the child then restores
  it. Also
  `TestRepause_ClaimsHeldPause`: a leaf paused with
  `PauseHold(..., "h1")`, then a plain `Pause` returns nil, records a pause
  intervention, leaves the leaf paused with no key, and `ResumeHold` with
  `h1` then returns `ErrPauseHoldReplaced`. And
  `TestRepause_NoKeyLeavesTimestamp`: a plain `Pause` of a paused leaf with
  no key and no other effect returns `instance.ErrNotRunning` as today and
  leaves its `updated_at` unchanged. Run
  `go test ./domain/engine/ -run 'ResumeHold|PauseHold|Interventions_Serialized|CascadeResume_LeavesHeld|Repause_|PauseIfParentPaused_Serialized|TerminalCallbackOutsideLock|LosingPause' -count=1`
  and confirm they fail to compile.
- [ ] Add `domain/engine/pause_hold.go` (the port, `SetPauseHoldStore`,
  `ErrPauseHoldReplaced`, `PauseHold`, `ResumeHold`), add `interventionMu`
  to `Engine` and take it in `Pause`, `Resume`, `PauseHold` and
  `ResumeHold`, add `restoreFromPauseWith` and give the resume helpers in
  `engine.go` the restoring write as a parameter (keeping
  `restoreFromPause`'s signature), make `pauseIfParentPaused` hold
  `interventionMu`, add the deferral list and `notifyChildTerminal`, and
  make `repause` clear the key with `ClearPauseHold`. Wire
  `eng.SetPauseHoldStore(instanceRepo)` in `cmd/arbitron/main.go`.
- [ ] Run the root test and the new engine tests and see them pass, then
  `go test ./domain/engine/ ./cmd/arbitron/ -count=1`; all pass, including
  every existing pause and resume test (`pause_cascade_test.go`,
  `pause_terminal_race_test.go`, `pause_resume_rerun_test.go`).
- [ ] Run `gofmt -l domain cmd` and
  `go vet ./domain/engine/ ./cmd/arbitron/`; both are clean.
