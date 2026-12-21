---
slice: engine-retry-one-walker
title: A retry starts a walker only for the failure its caller saw
root_test: domain/engine:TestEngine_ConcurrentRetriesStartOneWalker
entry_point: Retry
scope_paths: [domain/engine/, docs/slices/ENGINE-retry-one-walker.md]
depends_on: []
produces: []
consumes: [Retry, retryTransitionLocked]
---

# A retry starts a walker only for the failure its caller saw

`Engine.Retry` (`domain/engine/engine.go`) reads the instance and checks it
is failed before taking `e.walkersMu`, and `retryTransitionLocked` moves it
to running without re-checking. Two concurrent `Retry` calls on one failed
run can both pass the check and each start a walker. Re-checking the state
under the lock is not enough on its own: if the first retry's walker fails
again before the second caller takes the lock, the second caller sees
`failed` (a newer failure it never observed) and starts another walker.
Stored timestamps have one-second resolution, so they cannot tell the two
failures apart. Found by a cross-family review of the admission sweep
(record 0136) and of ARB-fix run 3e71dadb.

## The contract

- The engine keeps an in-memory retry generation per instance id: a
  `sync.Map` from instance id to `*atomic.Uint64` (it does not survive a
  restart, and neither do walkers). A missing entry is generation 0.
  Reading it never takes `e.walkersMu` and never blocks; it is only ever
  advanced inside `retryTransitionLocked`, under `e.walkersMu`.
- `Retry` reads the generation with one atomic load as its FIRST action,
  before any lock or instance read, and passes it to
  `retryTransitionLocked`. That load is the snapshot that decides
  eligibility.
- Under `e.walkersMu`, before any write (variable edits, current node,
  dismissals, the running state), `retryTransitionLocked` re-reads the
  instance from `e.instances` and requires BOTH that it is still
  `instance.StateFailed` AND that the generation is unchanged. Otherwise it
  returns an error wrapping `instance.ErrNotFailed`
  (`fmt.Errorf("instance %s is not failed (state: %s): %w", ...)`; for a
  changed generation the message says the failure was already retried) and
  writes nothing. On success it increments the generation before releasing
  the lock, and uses the re-read instance for the writes that follow.
- A rejected caller writes nothing (no variable edits, cursor, dismissal
  clear or state), records no intervention and publishes no
  `instance.retrying` event.
- Eligibility (record 0148): the boundary is the winning retry's increment
  of the generation. A snapshot taken before that increment is stale once
  that retry's transition succeeds: the caller is refused with
  `ErrNotFailed`, even when the only failure it then reads is the newer one.
  A snapshot taken after the increment sees the new generation and is judged
  by the instance it reads: still running, refused as not failed; the newer
  failure, eligible. Because the snapshot never blocks, a caller can take it
  at any moment, including while another retry holds `e.walkersMu`; which
  side of the increment it falls on is the only thing that decides.
- Precedence (record 0152): `Retry`'s existing checks keep their order and
  their errors (authorization, the initial failed state, group-task
  immutability, then the maintenance hold, as `TestRetry_MaintenanceHold`
  requires). The hold takes precedence over the new checks under
  `e.walkersMu`: while a hold is in effect, a call that reaches the locked
  transition returns the hold error before the state and generation checks,
  and writes nothing. The stale call itself is refused with the hold error;
  a later, fresh `Retry` samples the current generation again and succeeds if
  the run is still failed and eligible.
- A single `Retry` behaves exactly as today (the existing Retry tests in
  `engine_test.go` pass unchanged).

## Task 1: Two concurrent retries start exactly one walker (root test)

- [x] Add the root test domain/engine:TestEngine_ConcurrentRetriesStartOneWalker in `domain/engine/retry_concurrency_test.go`.
- [x] Build the engine the way `TestEngine_RetryFailed` (`engine_test.go`) does, seeding a failed instance with no live walker, and give it a node executor that blocks each execution on a channel the test controls (so the winning walker stays registered and observable). Wrap the instance store so its `Get` for that id blocks at a two-party barrier: both callers have read the instance (and so both saw `failed`) before either returns from `Get`. A barrier with a timeout (fail the test, never hang) is enough; later `Get` calls do not block. The test body calls `eng.Retry(ctx, id, nil)` directly from two goroutines, waits until BOTH calls have returned, then waits (bounded, failing the test on timeout) for the executor's start signal, so the admitted walker is inside the executor. With the executor still blocked, assert: exactly one error is nil; the other wraps `instance.ErrNotFailed` (`errors.Is`); exactly one walker registration exists for the id (read under `walkersMu`, as `walkers_test.go` does); exactly one node execution started; the instance store saw the running-state write exactly once. Then release the executor, join the walker (wait until no registration remains, bounded), and assert exactly one node execution in total.
- [x] Run `gofmt -l domain/engine/`; it prints nothing.
- [x] Run `go test ./domain/engine/ -run TestEngine_ConcurrentRetriesStartOneWalker -count=1 -race` and confirm it fails (both retries succeed, or two walkers register).
- [x] In `retryTransitionLocked`, after taking `e.walkersMu` and the maintenance-hold check and before any write, re-read the instance with `e.instances.Get` and return the `ErrNotFailed` error above unless it is still `instance.StateFailed` (a nil or errored read returns its error, as `authorizeIntervention` does). Use the re-read instance for the writes that follow.
- [x] Run `go test ./domain/engine/ -count=1 -race`; all pass.

## Task 2: A retry of an already-retried failure is refused

- [ ] Add `TestEngine_RetryAfterRefailRejectsStaleRetry` in `domain/engine/retry_concurrency_test.go`. Seed a failed instance whose failed node's executor fails on the first retry and succeeds afterwards; pin the store's clock (or the timestamps it writes) so both failures carry the SAME stored timestamp at one-second precision, so a timestamp-based check cannot pass. Reuse Task 1's barrier store with an asymmetric release: both callers A and B read the failed instance; A is released first and its retry succeeds; the real walker then runs the node, fails it at the same node, and the test waits until that failure is persisted and A's walker has exited (no registration for the id) before releasing B. B calls `eng.Retry` with distinct variable edits and as an authorized non-owner identity. Before B is released, install recorders for the instance store's state, variable, cursor and dismissal writes (Task 1's state-write recorder reused), the intervention recorder and the event publisher. Assert after B returns: B's error wraps `instance.ErrNotFailed`; across B's call there was no state, variable or cursor write, no dismissal clear, no intervention and no `instance.retrying` event; no walker is registered; the stored instance is still the newer failure (state failed on the same node). Then a third, fresh `eng.Retry(ctx, id, nil)` succeeds and its walker executes the node (exactly one new node execution).
- [ ] Add `TestEngine_RetryOverlappingAnotherRetryIsRefused` in the same file: caller B samples the generation and then stalls before its first instance read (a hook in the wrapped store's `Get` for B only, released by the test); meanwhile caller A's retry succeeds and its walker fails again at the same node and exits; then B is released, reads the newer failure, and is refused with `ErrNotFailed`, with no writes (same recorders as above). A fresh `Retry` afterwards succeeds.
- [ ] Run `gofmt -l domain/engine/`; it prints nothing.
- [ ] Run `go test ./domain/engine/ -run 'TestEngine_RetryAfterRefailRejectsStaleRetry|TestEngine_RetryOverlappingAnotherRetryIsRefused|TestEngine_RetryEnteringDuringTransitionIsRefused|TestEngine_StaleRetryDuringMaintenanceHoldGetsHoldError' -count=1 -race` and confirm both fail (B's retry succeeds).
- [ ] Add `TestEngine_RetryEnteringDuringTransitionIsRefused` in the same file, using only repository barriers that exist before the generation change: block caller A in the wrapped store's running-state write (A then holds `e.walkersMu` and has not yet started its walker); start caller B and require that B reaches its first instance `Get` while A is still blocked; hold that `Get` (a second barrier) while A is released, A's walker fails again at the same node and exits (no registration for the id); then release B's `Get`, so B reads the newer failure. Assert B is refused with `ErrNotFailed`, wrote nothing (the recorders from above), and exactly one walker ran. Run it before the change and confirm it fails because B is admitted and starts a second walker (the Task 1 state check alone cannot refuse it, since B reads a failed instance).
- [ ] Add `TestEngine_StaleRetryDuringMaintenanceHoldGetsHoldError` in the same file: as in `TestEngine_RetryAfterRefailRejectsStaleRetry`, but set a maintenance hold after A's walker has failed again and before B is released. Assert B returns the maintenance-hold error (not `ErrNotFailed`), with no writes, no intervention and no event; after the hold is cleared, a retry with B's old snapshot is impossible, and a fresh `Retry` succeeds.
- [ ] Add the per-instance retry generation to `Engine` (a `sync.Map` of `*atomic.Uint64`, read with one atomic load as `Retry`'s first action, advanced only under `walkersMu`), pass it to `retryTransitionLocked`, require it unchanged there and increment it on success, per the contract.
- [ ] Run `go test ./domain/engine/ -count=1 -race`; all pass.
