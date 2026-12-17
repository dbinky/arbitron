---
slice: engine-webhook-expiry-waiting-only
title: A webhook-wait expiry fails a run only if it is still waiting
root_test: domain/queue:TestOnTimerFired_WebhookTimeout_RunRestartedMeanwhileIsUntouched
entry_point: OnTimerFired
scope_paths: [domain/queue/, adapter/sqlite/, docs/slices/ENGINE-webhook-expiry-waiting-only.md]
depends_on: []
produces: [WaitingFailer, FailIfWaiting]
consumes: [OnTimerFired, SetFailed]
---

# A webhook expiry must not fail a run that a delivery already restarted

`Manager.OnTimerFired` (`domain/queue/manager.go`) handles a webhook-wait
timeout by reading the instance, returning if it is not `waiting`, then
deactivating the webhook token, clearing the webhook fields and calling
`instances.SetFailed`. `SetFailed`'s SQL (`SetInstanceFailed` in
`adapter/sqlite/queries/instances.sql`) has no state predicate. A webhook
delivery that arrives between the read and the write requeues the run and
starts it (`adapter/http/webhook_handler.go`); the expiry then overwrites the
running run with `failed` while its walker keeps going, and notifies an
awaiting parent that the child ended. A cross-family review found it.

## The contract

- `domain/queue` declares
  `type WaitingFailer interface { FailIfWaiting(ctx context.Context, id uuid.UUID, failedNodeID string) (bool, error) }`:
  one conditional write that sets the run failed exactly as `SetFailed`
  does (`failed_node_id`, `completed_at`, `updated_at` and, for a group
  task, its terminal receipt) ONLY IF its state is still `waiting`,
  returning true when it wrote and false when the row was not waiting.
  `instance.InstanceRepository` is NOT changed.
- The SQLite instance repository implements `WaitingFailer`, with a
  compile-time assertion in `adapter/sqlite`.
- `OnTimerFired` for `TimerTypeWebhook`: when the repository implements
  `WaitingFailer`, it calls `FailIfWaiting` FIRST. On false it returns nil
  and does nothing else: no token deactivation, no clearing of webhook
  fields, no child-terminal notification. Only after true does it
  deactivate the token, clear the fields and notify. A repository that does
  not implement it keeps today's behaviour.
- The timer-delay path and every other `SetFailed` caller are unchanged.

## Task 1: The SQLite repository fails a run only while it is waiting

- [ ] Add `TestInstanceRepo_FailIfWaiting` in `adapter/sqlite/instance_repo_test.go` (or the file holding the `SetFailed` repo tests): a waiting row becomes failed with its node and `completed_at` set (true, no error); a running row is untouched (false, no error); a waiting group-task child gets its terminal receipt exactly as `SetFailed` gives it (mirror the existing `SetFailed` receipt test).
- [ ] Run `go test ./adapter/sqlite/ -run TestInstanceRepo_FailIfWaiting -count=1` and confirm it fails to build (no `FailIfWaiting`).
- [ ] Declare `WaitingFailer` in `domain/queue` (a new file `waiting_failer.go`) with the doc comment from the contract.
- [ ] Add the query `FailInstanceIfWaiting :execrows` to `adapter/sqlite/queries/instances.sql` (`SetInstanceFailed`'s UPDATE plus `AND state = 'waiting'`) and its function in `adapter/sqlite/generated/instances.sql.go`, written by hand in the same form as its neighbours. Do NOT run a blanket `sqlc generate`: it rewrites the hand-curated generated tree.
- [ ] Implement `FailIfWaiting` on the SQLite instance repository (true when one row changed) and add `var _ queue.WaitingFailer = (*<repo type>)(nil)` in `adapter/sqlite`.
- [ ] Run `go test ./adapter/sqlite/ -count=1`; all pass.

## Task 2: The expiry uses the conditional write first (root test)

- [ ] Add the root test `domain/queue:TestOnTimerFired_WebhookTimeout_RunRestartedMeanwhileIsUntouched` in `domain/queue/manager_test.go`.
- [ ] Give the queue tests' mock instance repository (`newMockInstanceRepo`) a `FailIfWaiting` that applies the write only when its stored state is waiting. In the root test the stored instance is `running` but the mock's `Get` returns a copy whose state is `waiting` (the snapshot the expiry read before a delivery restarted the run); set it up like `TestOnTimerFired_WebhookTimeout_InvokesChildTerminalHook`, with a token, a current node and a child-terminal hook. The test body calls `m.OnTimerFired(ctx, id, queue.TimerTypeWebhook)` directly. Assert: no error; the stored state is still `running`; the token was not deactivated; the webhook fields were not cleared; the child-terminal hook was not called.
- [ ] Run `go test ./domain/queue/ -run TestOnTimerFired_WebhookTimeout -count=1` and confirm the root test fails and the existing webhook-timeout tests pass.
- [ ] In `OnTimerFired`, reorder the webhook branch per the contract.
- [ ] Run `go test ./domain/queue/... ./adapter/sqlite/... -count=1`; all pass.
