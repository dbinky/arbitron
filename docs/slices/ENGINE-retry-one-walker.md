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

- The engine keeps an in-memory retry generation per instance id, guarded
  by `e.walkersMu` (like the walker registrations; it does not survive a
  restart, and neither do walkers). A missing entry is generation 0.
- `Retry` reads the generation (under `e.walkersMu`) BEFORE its first read
  of the instance, and passes it to `retryTransitionLocked`.
- Under `e.walkersMu`, before any write (variable edits, current node,
  dismissals, the running state), `retryTransitionLocked` re-reads the
  instance from `e.instances` and requires BOTH that it is still
  `instance.StateFailed` AND that the generation is unchanged. Otherwise it
  returns an error wrapping `instance.ErrNotFailed`
  (`fmt.Errorf("instance %s is not failed (state: %s): %w", ...)`; for a
  changed generation the message says the failure was already retried) and
  writes nothing. On success it increments the generation before releasing
  the lock, and uses the re-read instance for the writes that follow.
- A rejected caller records no intervention and publishes no
  `instance.retrying` event.
- A fresh `Retry` issued after the newer failure reads the new generation
  and succeeds.
- A single `Retry` behaves exactly as today (the existing Retry tests in
  `engine_test.go` pass unchanged).

## Task 1: Two concurrent retries start exactly one walker (root test)

- [ ] Add the root test domain/engine:TestEngine_ConcurrentRetriesStartOneWalker in `domain/engine/retry_concurrency_test.go`.
- [ ] Build the engine the way `TestEngine_RetryFailed` (`engine_test.go`) does, with a failed instance, but wrap the instance store so its `Get` for that id blocks at a two-party barrier: both callers have read the instance (and so both saw `failed`) before either returns from `Get`. A barrier with a timeout (fail the test, never hang) is enough; later `Get` calls do not block. The test body calls `eng.Retry(ctx, id, nil)` directly from two goroutines and collects both errors. Assert: exactly one error is nil; the other wraps `instance.ErrNotFailed` (`errors.Is`); at most one walker registration exists for the id at any point (read the engine's walker registrations under `walkersMu`, as `walkers_test.go` does); the instance store saw the running-state write exactly once.
- [ ] Run `gofmt -l domain/engine/`; it prints nothing.
- [ ] Run `go test ./domain/engine/ -run TestEngine_ConcurrentRetriesStartOneWalker -count=1 -race` and confirm it fails (both retries succeed, or two walkers register).
- [ ] In `retryTransitionLocked`, after taking `e.walkersMu` and the maintenance-hold check and before any write, re-read the instance with `e.instances.Get` and return the `ErrNotFailed` error above unless it is still `instance.StateFailed` (a nil or errored read returns its error, as `authorizeIntervention` does). Use the re-read instance for the writes that follow.
- [ ] Run `go test ./domain/engine/ -count=1 -race`; all pass.

## Task 2: A retry of an already-retried failure is refused

- [ ] Add `TestEngine_RetryAfterRefailRejectsStaleRetry` in `domain/engine/retry_concurrency_test.go`, reusing Task 1's barrier store with an asymmetric release: both callers read the failed instance; caller A is released first and its retry succeeds; the test then sets the stored instance back to `failed` (a newer failure, as the walker's own failure would) BEFORE caller B is released. Assert: B's error wraps `instance.ErrNotFailed`; exactly one running-state write and one walker registration came from the two calls; then a third, fresh `eng.Retry(ctx, id, nil)` (no barrier) succeeds.
- [ ] Run `gofmt -l domain/engine/`; it prints nothing.
- [ ] Run `go test ./domain/engine/ -run TestEngine_RetryAfterRefailRejectsStaleRetry -count=1 -race` and confirm it fails (B's retry succeeds).
- [ ] Add the per-instance retry generation to `Engine` (a map keyed by instance id, guarded by `walkersMu`), read it in `Retry` before the first instance read, pass it to `retryTransitionLocked`, require it unchanged there and increment it on success, per the contract.
- [ ] Run `go test ./domain/engine/ -count=1 -race`; all pass.
