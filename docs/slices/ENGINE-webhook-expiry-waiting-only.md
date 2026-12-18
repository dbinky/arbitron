---
slice: engine-webhook-expiry-waiting-only
title: A webhook-wait expiry fails and unbinds a run in one guarded write
root_test: adapter/sqlite:TestWebhookExpiry_RunRestartedMeanwhileIsUntouched
entry_point: OnTimerFired
scope_paths: [domain/queue/, adapter/sqlite/, docs/slices/ENGINE-webhook-expiry-waiting-only.md]
depends_on: []
produces: [FailExpiredWebhookWait, ExpiredWebhookFailer]
consumes: [OnTimerFired, SetFailed, SetWebhookFields, NewManager]
---

# A webhook-wait expiry must fail and unbind a run in one guarded write

`Manager.OnTimerFired` (`domain/queue/manager.go`) handles a webhook-wait
timeout by reading the instance and returning unless it is `waiting`; then
it deactivates the token it read, clears the webhook fields
(`SetWebhookFields(ctx, id, nil, nil)`) and calls `SetFailed`, whose SQL has
no state predicate. Two interleavings go wrong:

1. A webhook delivery restarts the run after the read: the clearing write
   strips the running run's binding, and `SetFailed` overwrites `running`
   with `failed` while its walker keeps going; an awaiting parent is told
   the child ended.
2. The run is retried and re-arms a webhook (new token) after the read and
   after the clearing write but before `SetFailed`: the expiry fails the
   newer wait.

The startup recovery path (`RecoverWebhooks`, `domain/queue/recovery.go`)
has the same clear-then-fail pair for a wait that expired during downtime
(it already skips rows with a nil token).

Group-task terminal receipts are written by the SQLite triggers of
migration 019 on the state change, not by `SetFailed`'s Go code.

Out of scope, and the next slice (ENGINE-webhook-timer-binding): binding a
timer to the wait that scheduled it. An old callback that first reads the
instance after a NEWER wait is armed still sees that wait's token; only the
engine knows the token when it schedules the timer, so carrying it there is
an engine change.

## The contract

- `domain/queue` declares
  `type ExpiredWebhookFailer interface { FailExpiredWebhookWait(ctx context.Context, id uuid.UUID, token string, failedNodeID string) (bool, error) }`:
  ONE guarded write that, only while the row is `waiting` AND its
  `webhook_token` equals `token`, sets it failed exactly as `SetFailed` does
  (`failed_node_id`, `completed_at`, `updated_at`) AND clears
  `webhook_token`, `webhook_secret_hash` and `webhook_received_at` in the
  same statement. True when it wrote; false (no error) when no row matched.
  `instance.InstanceRepository` is NOT changed.
- The SQLite instance repository implements it (query
  `FailExpiredWebhookWait :execrows`), with a compile-time assertion in
  `adapter/sqlite`.
- `OnTimerFired` for `TimerTypeWebhook`, when the instances repository
  implements `ExpiredWebhookFailer` and the instance it read has a webhook
  token: it calls `FailExpiredWebhookWait` with that token FIRST and makes
  no other write before it (no `SetWebhookFields`). On false it returns nil
  and does nothing else (no registry deactivation, no child-terminal
  notification). Only after true does it deactivate that token in the
  registry and notify.
- When the repository implements it but the instance it read has no
  webhook token, `OnTimerFired` returns nil and writes nothing, deactivates
  nothing and notifies no one: the wait the timer was armed for is gone
  (delivery consumed it, and the walker may already be in an unrelated
  `timer_delay`). When the repository does not implement it (the fakes in
  `manager_test.go`), the behaviour is exactly today's.
  `TestGroupDispatch_WebhookTimeoutFromQueueReachesHandler` already supplies
  a token and is unaffected. `OnTimerFired`'s signature and the timer-delay
  path are unchanged.
- `RecoverWebhooks` fails an expired wait through the same guarded write
  when available (token from the row it listed) and, on false, skips that
  instance (no registry call, no notification).

## Task 1: The guarded SQLite write

- [ ] Add `TestInstanceRepo_FailExpiredWebhookWait` in `adapter/sqlite` (next to the existing `SetFailed` repo tests), seeding all three webhook columns (`webhook_token`, `webhook_secret_hash`, `webhook_received_at`): a waiting row with token T becomes failed with its node and `completed_at` set and all three webhook columns NULL (true, no error); a running row with token T is untouched, webhook columns intact (false, no error); a waiting row whose token is T2 is untouched when called with T (false); a waiting group-task child gets its terminal receipt exactly as `SetFailed` gives it (mirror the existing `SetFailed` receipt test). Prove atomicity with a test-local SQLite trigger created in the test database (`AFTER UPDATE ON instances` inserting the NEW state and the three NEW webhook columns into a test-local log table): the successful call records exactly ONE update of that row, in which the state is already `failed` and all three webhook columns are already NULL.
- [ ] Run `go test ./adapter/sqlite/ -run TestInstanceRepo_FailExpiredWebhookWait -count=1` and confirm it fails to build (no `FailExpiredWebhookWait`).
- [ ] Declare `ExpiredWebhookFailer` in `domain/queue` (a new file `webhook_expiry.go`) with the doc comment from the contract.
- [ ] Add the query `FailExpiredWebhookWait :execrows` to `adapter/sqlite/queries/instances.sql` (`SetInstanceFailed`'s SET list plus the three webhook columns set to NULL, `WHERE id = ? AND state = 'waiting' AND webhook_token = ?`) and its function in `adapter/sqlite/generated/instances.sql.go`, written by hand in the same form as its neighbours. Do NOT run a blanket `sqlc generate`: it rewrites the hand-curated generated tree.
- [ ] Implement `FailExpiredWebhookWait` on the SQLite instance repository (true when one row changed) and add the compile-time assertion `var _ queue.ExpiredWebhookFailer = ...` in `adapter/sqlite`.
- [ ] Run `gofmt -l domain/queue/ adapter/sqlite/`; it prints nothing.
- [ ] Run `go test ./adapter/sqlite/ -count=1`; all pass.

## Task 2: The expiry uses the guarded write (root test)

- [ ] Add the root test adapter/sqlite:TestWebhookExpiry_RunRestartedMeanwhileIsUntouched in `adapter/sqlite/webhook_expiry_test.go`.
- [ ] Build it on a real migrated SQLite database and the real SQLite queue and instance repositories, wired into `queue.NewManager` as `cmd/arbitron` wires them, with a recording webhook registry and a recording child-terminal hook. Put the run in a webhook wait (token T) through the repositories. Wrap the instance repository in a test type that embeds it and overrides `Get` so that, after the real read and before returning the waiting snapshot, it commits the delivery's restart through the real repositories (`SetWebhookReceived`, then the run back to `running` as the webhook handler's requeue-and-start does). The test body calls `m.OnTimerFired(ctx, id, queue.TimerTypeWebhook)` directly. Assert, reading back from SQLite: the run is `running`; its webhook token is still T; the registry saw no deactivation; the child-terminal hook was not called. Also wrap the repository's `FailExpiredWebhookWait` (embedding the real one) to record that it was called exactly once, with token T, and that no other instance write reached the repository before it.
- [ ] Add `TestWebhookExpiry_RetryArmedNewWaitDuringExpiryIsUntouched` in the same file: the `Get` wrapper, after the real read and before returning the snapshot for token T, commits a retry that re-arms a new wait on the same node with token T2 (`SetWebhookFields` with T2 and its secret hash, then `SetWaiting`). Call `OnTimerFired`. Assert: waiting with token T2 and its secret hash intact; no deactivation; no hook call.
- [ ] Add `TestWebhookExpiry_CompetingCommitJustBeforeGuardedWrite` in the same file: the `Get` wrapper returns the real snapshot unchanged, and the `FailExpiredWebhookWait` wrapper commits the delivery's restart (as in the root test) immediately BEFORE delegating to the real method with the token it was given. Assert: the real method returned false; the run is `running` with token T; no deactivation; no hook call. This pins that the guard is the write itself, not a second read.
- [ ] Add `TestWebhookExpiry_TokenlessWaitIsNoOp` in the same file: a run that is `waiting` in a `timer_delay` with all three webhook columns NULL (delivery consumed the earlier wait). Call `OnTimerFired(ctx, id, queue.TimerTypeWebhook)`. Assert, from SQLite: the whole instance row is unchanged (read every column of the row before and after, including `state`, `current_node_id`, `failed_node_id`, `completed_at`, `updated_at` and the three webhook columns); no deactivation; no hook call.
- [ ] Add `TestWebhookExpiry_ExpiredWaitFails` in the same file: no interleaving; `OnTimerFired` fails the run on its node, clears all three webhook columns, deactivates T once and calls the hook once; when the registry and the hook are invoked, each reads the row back from SQLite and records that it is already failed with all three webhook columns NULL.
- [ ] Add `TestRecoverWebhooks_ExpiredWaitRestartedMeanwhileIsUntouched` in the same file, on the same real SQLite wiring with a recording registry and hook: the run's wait expired during downtime; a wrapper around the repository's waiting-webhook listing commits a restart after `RecoverWebhooks` listed it; assert the run is running with its three webhook columns intact, the registry saw ZERO calls of any kind for that token (no deactivation, no registration), and the hook was not called.
- [ ] Add `TestRecoverWebhooks_ExpiredWaitFailsAndUnbinds` in the same file: an expired wait with no interleaving; assert the run is failed on its node with all three webhook columns NULL, the registry deactivated its token once, the hook was called once, and both happened only after the guarded write (the recording registry and hook read the row when called and see it already failed).
- [ ] Run `gofmt -l domain/queue/ adapter/sqlite/`; it prints nothing.
- [ ] Run `go test ./adapter/sqlite/ -run 'TestWebhookExpiry|TestRecoverWebhooks' -count=1` and confirm every one of these tests fails: the two live interleaving tests, the competing-commit and tokenless tests, both recovery tests, and `TestWebhookExpiry_ExpiredWaitFails` (today expiry deactivates the token before it clears the webhook fields and fails the run, so the registry's read-back of a failed, unbound row fails; the hook's read-back already passes and is kept as a guard against reordering).
- [ ] Change `OnTimerFired`'s webhook branch and `RecoverWebhooks` per the contract.
- [ ] Run `go test ./domain/queue/... ./adapter/sqlite/... ./domain/engine/ -count=1`; all pass.
