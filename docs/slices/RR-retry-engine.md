---
slice: RR-retry-engine
title: Resume a manually reopened invocation's retry budget across restart
depends_on: [RR-retry-store]
root_test: cmd/arbitron:TestRetryAfterRestartRerunsFailedNodeRoot
entry_point: initDomain
scope_paths: [domain/engine/, cmd/arbitron/, docs/slices/RR-retry-engine.md]
produces: []
consumes: [initDomain, buildWorkspaceMobility, engine.RetryProgressStore, engine.RetryProgress, engine.SetRetryProgressStore, engine.InvocationStore, engine.StepIdentity, engine.StepCommitter, engine.Retry, engine.RecoverRunningInstances, engine.GetTrace, sqlite.NewInvocationRepo, sqlite.NewStepCommitRepo, sqlite.StepCommitRepo, sqlite.CommitRetryFailure, ReopenRetryBudget, LoadRetryState, NextRetryAttempt, runner.JobKey, runner.StepDispatcher]
---

# RR-retry-engine

DR-080, records 0183 (corrected) and 0184 as supplied in the brief. Slice 2
of 2 of the remote-runners retry-after-restart repair. Tier R3, one R3 area:
engine retry and recovery. `RR-retry-store` is merged, including migration
051 and the three concrete methods on `*sqlite.StepCommitRepo`. This slice
extends the existing domain port and consumes those methods. It needs no
SQLite edit, including no SQL, migration, or generated query change. The
existing compile-time assertion in `adapter/sqlite/step_commit_retry.go`
already verifies the concrete repo against `engine.RetryProgressStore`.

## Grounding

- `docs/ideas/remote-runners.md` §8, remote-runners contracts
  `2026-11-20-contracts.md` §§3, 21, 24 (Retry progress and terminal failure
  replay), P1 T2, P3 T5, T10 and T13 establish invocation identity, the
  journal, completion fences, job adoption, and their composition root.
  Use the landed implementation and the additional contract in
  `docs/slices/RR-retry-store.md` (Store contract).
- `Engine.Retry` authorizes a failed run, performs its hold check, edits,
  cursor change, dismissal clear and running transition through
  `retryTransitionLocked`, and launches the normal walker. Its walker
  calls `executeWithRetry`, which begins/reuses an open invocation, loads
  `LoadRetryProgress`, and immediately returns the recorded failure if
  exhausted. That returns the run to failed without an executor call.
  An in-process Retry has the same defect. Closing the stack and rebuilding
  it through `initDomain` makes the durable exhausted position unavoidable.
- `domain/engine/invocations.go` and `adapter/sqlite/invocation_repo.go`
  give one invocation ID per graph visit. Failure at a halt leaves it open.
  Advancing closes it; a back-edge gets a different ID and attempt 1.
  `StepIdentity` is stamped before execution. `StepDispatcher.Dispatch`
  derives `runner.JobKey` from run, invocation, operation and attempt;
  `EnsureIntent` and the existing adopter use that key to find the same
  operation on re-entry. Source reroutes and generation bumps remain within
  one workflow attempt.
- `cmd/arbitron/main.go` (`initDomainWithModelDependencies`) constructs
  `NewInvocationRepo(db)`, calls `SetInvocationStore`, and obtains
  `mobility.Commits` from `buildWorkspaceMobility` in `runner_mobility.go`.
  That is the real `NewStepCommitRepo(db)`, passed directly to
  `eng.SetRetryProgressStore(mobility.Commits)` beside the step committer
  and adopter wiring, before `Start` can run recovery. Extending that port
  therefore wires all three methods through the existing assignment. Keep
  this path and prove it through real execution at the root. There is no
  engine-facing adapter wiring change required on this base.
- `domain/engine/recovery.go` and `cmd/arbitron/model_dependencies.go`
  re-enter running nodes through `RecoverRunningInstances` and
  `StartInstance` after pool recovery. The existing dispatcher adopts a
  retained remote job, or uses the established stop/fence/restore path for
  interrupted built-in work. Re-entry must read the journal before deciding
  which attempt to execute. Preserve the committed-result replay that
  precedes `executeWithRetry`, and the established non-resumable steps,
  suspension, receipt validation, release and restoration rules.
- Decision 0046 keeps newest-execution reads for their existing consumers.
  Never derive a retry attempt by matching a trace's node ID, timestamps,
  highest attempt or latest execution. Use the invocation journal. Do not
  change trace ordering or `GetByInstanceAndNode` behaviour to repair Retry.

## Contract

Extend `domain/engine/retry_progress.go`'s `RetryProgressStore` with the
exact signatures implemented by slice 1. Preserve its existing methods and
`RetryProgress` shape.

```go
ReopenRetryBudget(ctx context.Context, invocationID uuid.UUID, additionalAttempts int) error
LoadRetryState(ctx context.Context, invocationID uuid.UUID) (progress RetryProgress, budget *int, reopened int, err error)
NextRetryAttempt(ctx context.Context, invocationID uuid.UUID) (int, error)
```

- The workflow **snapshot** supplies the retry policy (contracts §24,
  `Engine.run`, `parseWorkflowGraph`, `resolveErrorBehavior`). Resolve the
  failed node's own error behavior with the same fallback to the workflow
  default and then halt. Record 0184 describes the budget in total allowed
  attempts, the same units as `executeWithRetry`'s existing `maxAttempts`:
  1 for halt/skip/route or no positive configured automatic retries, and
  `1 + eb.Retries` for `retry` with positive retries. NULL budget uses this
  count. A manual reopen adds this count of allowed attempts for the node,
  including the immediate new attempt. For example, a halt exhausted at
  attempt 1 grants one more attempt (budget 2); a retry policy allowing two
  total attempts exhausted at 2 grants two more (budget 4). The existing
  retry delay comes from the same resolved policy.
- A workflow edit/republication between attempts does not change the
  existing run's policy. README and
  `domain/engine:TestEngine_WorkflowSnapshotImmutableAfterRePublish` keep
  the captured manifest immutable. Thus there is no need to choose which
  live manifest's retry count should override a reopened budget. Read the
  captured snapshot for the increment and use the persisted non-NULL budget
  as the absolute limit on re-entry. If work reveals a supported path that
  actually changes the captured retry policy itself, record the unresolved
  contract under the ARB gap rule before implementing that case.
- Only a manual `Retry` of an exhausted, open invocation reopens its budget.
  Use the failed node/cursor that the existing Retry/run path re-enters and
  `InvocationStore.Begin` to obtain the visit ID. `LoadRetryState` tells
  whether it is exhausted. `ReopenRetryBudget` atomically extends the
  limit, increments reopened, clears exhaustion and advances the durable
  position. An invocation with no journal starts at 1. A live position,
  including one already reopened, is resumed without another grant. A new
  graph visit gets its own initial position and NULL budget. No reset or
  deletion of old execution/failure receipts.
- Perform any reopen before the existing running state transition and
  walker registration, within the Retry transition's hold/registration
  boundary. If a store error prevents the reopen, propagate it and do not
  publish retrying, enter running or launch a walker. The separate instance
  state write may fail after a successful durable grant (or the process may
  stop between the two writes). In that case the run is still failed and
  its live journal records the grant. A subsequent Retry must use that
  live grant, not grant more attempts or return a reopen conflict. Once
  running, recovery reuses the same state without a new grant. Keep the
  existing authorization, immutable group terminal, maintenance hold,
  variable edit, dismissal, pin, intervention and registration semantics
  (decisions 0001, 0022, 0030 and `HOLD-S2-engine`). If there is no resolvable
  node in the snapshot, the existing walker validation owns that case; do
  not manufacture an invocation for it.
- `executeWithRetry` uses `LoadRetryState` for the coherent durable position,
  last execution, deadline and nullable budget. Exhausted state on
  ordinary re-entry still replays the recorded failure with no executor
  call. For an eligible position the attempt comes from
  `NextRetryAttempt(ctx, invocationID)`, checked against the loaded live
  position and limit. The persisted budget governs both attempt validation
  and exhaustion after failure, including after restart. Use the absolute
  persisted `RetryNotBefore` to wait only the remaining delay. An exhausted
  invocation's next number alone is not permission to execute it.
- After a real failed attempt, release that attempt's receipts through the
  existing logic before `CommitRetryFailure`. Supply a deadline only if
  another attempt is allowed by the effective total budget; nil exhausts
  the journal. Carry forward the returned durable position and deadline,
  with the next attempt read by invocation ID. Keep failure journaling and
  successful `CommitStep` as the existing persistence boundaries. No
  storage or ownership error is a provider retry. Keep per-attempt timeout
  scaling and its existing restart behaviour, fresh placement/completion
  sinks for each attempt, and existing halt/skip/route and cancellation
  handling. The nil retry-store path used by legacy unit fixtures retains
  its existing behaviour.

## Task 1: Reopen, execute and recover the exact visit through the real root

- [x] Write `cmd/arbitron:TestRetryAfterRestartRerunsFailedNodeRoot` first, fresh in `cmd/arbitron/retry_after_restart_root_test.go`. Use a private workflow in a `t.TempDir()` workspace and a file-backed database/config, local auth, hermetic harness fixture and existing test environment helpers. A one-node `script` workflow with default halt executes a real shell script that appends to a counter outside the rollback-managed run workspace, fails on its first call, and emits a successful JSON output on its second. Pass the counter path as a fixture input/argument; use the ordinary script-file resolution and built-in runner. Call `initDomain(ctx, configPath)` directly in the test body on BOTH boots (entry point), seed as in the existing seed-only root tests, and drive `ds.eng.Trigger` with `adminCtxForLocalUser`. Await the failed state and finish its walker; require the sole execution's status failed and attempt 1, exactly one native call, an exhausted position with NULL budget and zero reopens, and record its open invocation ID and execution ID. Close the first stack completely (including the owner lock, decision 0052) before rebuilding on the same config/database/workspace; never retain an engine, journal or invocation store from the old stack. On the rebuilt stack require the same failed instance, call `reopened.eng.Retry` with the authorized context, and await a terminal state. Require completed, exactly two script invocations, the successful output persisted in variables, and `GetTrace` containing precisely the original failed attempt 1 and a distinct succeeded attempt 2 for that node. Read the real invocation/ledger/commit sinks: the second job's key has the original invocation ID, operation and attempt 2, the original failure is preserved, the success is committed for the same visit, and the budget is 2 with reopened=1. Match trace records by ID/attempt, not timestamp order. Register cleanup on both stacks, with bounded waits. Run `go test ./cmd/arbitron/ -run '^TestRetryAfterRestartRerunsFailedNodeRoot$' -count=1` now and observe the behavioural RED (Retry returns nil but the run fails again, no second script call or trace attempt). Keep the test.
- [x] Write `cmd/arbitron:TestManualRetryRestartAdoptsRunningAttempt` in the new root test file. Reuse `bootP3Stack`, `startWorkspaceRunner`, gate files and `crashAndRestart` from `runner_mobility_helpers_test.go` and the real native failure/adoption pattern in `runner_retry_e2e_test.go`. A hermetic remote harness fails attempt 1 under halt, then holds its manually retried attempt 2, recording every native launch outside any restored workspace. Trigger, await failed and join the original walker, read the open invocation and real exhausted journal, then call `Retry`. Require the concrete `LoadRetryState` sees budget=2, reopened=1, live attempt=2, nil deadline; wait for the actual native hold and read the ledger's running job with invocation/attempt/operation key and job ID. Cut the runner connection, abruptly restart on the same DB while the manual attempt is live (the existing crash helper closes the old DB and releases its owner lock; do not gracefully drain the attempt). Reconnect that same runner and release the hold. The new `Start` must run real recovery. Require completion and the expected committed output; exactly two native launches total, exactly one original failed and one succeeded trace execution, the same attempt-2 job ID/key completed, a `job.adopted` event for it, no third job/attempt and the single durable reopen. No retry-state seeding, second manual Retry after restart or test-supplied executor on the new stack. Ensure release/cancel cleanup for both boots and the runner even on assertion failure. Run this test alone before production changes and observe RED at the missing live reopened state/assignment.
- [x] Write `cmd/arbitron:TestManualRetryRestartPreservesRemainingDelay` in the new root test file, using the file-backed P3 stack and native command counter pattern from `TestPhase3E2E_RestartPreservesRemainingRetryDelay`. Use the normal retry policy with two total attempts and a positive delay, including a case inheriting the workflow's default policy. Let the real command fail attempts 1 and 2 and the run reach failed; join that walker. Call Retry and require a live grant of budget 4, reopened=1, attempt 3, nil deadline. Make attempt 3 fail and attempt 4 succeed. Observe the third failure persisted with a live attempt 4 and its non-nil absolute retry deadline, while the fourth job has not been assigned. Capture the deadline and all relevant journal fields, then abruptly restart in that interval through the existing crash helper. Assert the new stack boots before the original deadline and reads the same attempt, budget, deadline, reopen count and last failed execution. Observe a real attempt-4 assignment at or after that deadline. Make the interval long enough that a known portion has elapsed before reboot and a known portion remains when startup returns. Assert the assignment is also before a new full delay measured from the reboot, with margin for the database's second precision and fixture dispatch overhead. Bound the scenario by the existing gate limits. Require exactly four native calls, ledger keys for attempts 1, 2, 3 and 4 under the original invocation, trace entries 1/2/3 failed and 4 succeeded, one committed success and completed instance. Exercise the exhausting variant too, where attempt 4 fails: await failed, require four failed entries, the durable position exhausted at 4 with nil deadline and no fifth call, then close and rebuild and require the same terminal state and counts. Use real journal commits, never fabricated retry rows. Run this test alone before production changes and observe RED at the missing grant/third attempt. Preserve the existing automatic-retry restart tests.
- [x] Write `domain/engine:TestManualRetryNextAttemptIsPerInvocationSameSecond` in `domain/engine/retry_progress_test.go` or a new test file beside it. Use `newTestFixtures`, the existing memory invocation store and journal fake, and `testing/synctest` (already used in engine tests) to keep the first visit's success and the next visit's failure/creation in the same second, with no real-time race or skipped assertion. Use a real cyclic graph A -> B -> A with A's default halt and a terminating port from B. Trigger, fail A at attempt 1, join, manually Retry and succeed at attempt 2, then route B back to A which fails at attempt 1 of its new visit. Join and manually Retry that visit, succeeding at attempt 2 and exiting through B. Require exact A executor `StepIdentity` sequence [1, 2, 1, 2], two distinct invocation IDs with both attempts of each visit sharing its own ID, same-second timestamps (including visit 2 creation), correct trace statuses, separate journal/commit positions and completed run. Record `NextRetryAttempt` calls by invocation in the fake and require that both manual starts use the method with the correct visit ID. This fails any implementation that scans a same-second node trace and chooses attempt 3. Slice 1 already exercises the same-second condition on real SQLite; this test drives the engine's actual graph and Retry transitions deterministically. In the test fixture only, extend `memRetryStore` with the three store methods, modelling the precise slice-1 invariants and recording calls, so this and the remaining new tests can run before the production port changes. Preserve existing load recording and all existing assertions: one full-state load per ordinary visit and no extra entries in that fixture's load list from its separate next-attempt reads. Run the new test alone, observe RED on the first manual Retry (or the missing second execution), before implementing the fix.
- [x] Write `domain/engine:TestManualRetryGrantSurvivesTransitionFailure` and `domain/engine:TestManualRetryReopenFailureLeavesRunFailed` using that same journal fake and normal Trigger/Retry path. In the former, fail the first execution, inject the existing instance mock's `updateStateErr` for the running transition, and require Retry returns an error, the row stays failed, no new execution/walker is launched, but a single live grant is durable. Remove the error, build a fresh engine on the same test stores using `restartedEngine`, manually Retry and require exactly one further attempt of the same invocation, at 2, then completion with reopened=1. In the latter, inject a journal-load/reopen error on the exhausted invocation; require Retry returns the error, still failed, no retrying event or new registration/execution and the journal exactly unchanged. Remove the injection and require a real Retry completes. Include a held/unauthorized refusal with no new grant, and two concurrent requests while the accepted attempt is held: one grant and one executing walker, with the other request refused for the now-running state. Use channels to hold the execution and arrange both callers' initial authorization reads while the instance is failed, so the second request exercises the transition's state revalidation. Run the new tests before production changes and see the missing grant/error handling fail. Keep `TestRetry_MaintenanceHold`, `TestEngine_RetryClearDismissalError` and existing intervention/registration tests intact.
- [ ] Extend `RetryProgressStore` with the three exact declarations above. Ensure every concrete implementation and test double satisfies it; the existing `StepCommitRepo` assertion and `initDomainWithModelDependencies` setter must compile with the extended port. In `cmd/arbitron` preserve construction of the real shared database repo and setter before startup, with no additional test-only wiring. This is the composition-root edge of the new methods. No SQL edits. Do not replace the journal with in-memory retry state or add a second repo or optional interface assertion to bypass the required port.
- [ ] In `domain/engine/engine.go` change `Retry`/`retryTransitionLocked` as specified. Resolve the retry budget from the captured snapshot with a shared calculation used by `executeWithRetry`; use the same failed-node/cursor selection as the existing walker, including the existing initial-entrypoint fallback. Preserve existing walker handling for missing or unparseable graphs. Capture needed store references outside the `walkersMu` section (`Engine.mu` and `walkersMu` must never be nested). Under the transition lock keep the live maintenance read and re-read the instance before writes, revalidating failed state and using the fresh cursor/variables so two stale authorizations cannot both grant a running visit or register duplicate walkers. Use `Begin` and `LoadRetryState` for the visit; if exhausted, call `ReopenRetryBudget` once after the preceding fallible Retry edits/cursor/dismissal writes and before `enterRunningLocked`. For a live/unstarted journal position do not reopen. Keep the existing instance and invocation error propagation, existing group task refusal and authorization ordering; no grant for a refused intervention. Do not derive an invocation by querying the trace and do not create a replacement visit for the ordinary exhausted failure. Check the failed-to-running write error path preserves a retryable failed row and an already-live grant for the next Retry. Only a successful running transition permits publishing retrying, recording intervention and launching the walker.
- [ ] Change `executeWithRetry` to load full `LoadRetryState` for its open invocation. Use non-NULL budget as the absolute attempt ceiling, otherwise the existing resolved snapshot total. Retain exhausted replay for ordinary restart. For a live position read `NextRetryAttempt` by that exact ID; treat invalid/inconsistent positions and store failures through `stepPersistenceError` rather than resetting or dispatching. Stamp the durable attempt into `StepIdentity`, `NodeExecution` and the existing receipt sink. Use the persisted deadline on re-entry and after failures; journal each failed attempt against the effective limit, continuing from the returned live progress and the store's `NextRetryAttempt` rather than a trace-derived number. Preserve the no-store path and the existing timeout and error routing semantics. Recovery enters the same code after pool preparation, so an in-flight manual attempt goes to the existing dispatcher/adopter with the identical job key and a delayed manual attempt waits until its original deadline. Do not bypass the already committed result path, create a new job identity, reopen on startup, or modify runner policy/protocol/SQL. Verify the previously RED running and delayed restart tests actually cross the new engine instance through `Start`, not a second explicit Retry.
- [ ] Run every new test alone for GREEN, including the exact root command from the first step, and verify the same-second test's fixture still establishes the time collision. Run the original `domain/engine:TestEngine_RestartResumesLiveSecondAttempt`, `domain/engine:TestEngine_RestartDoesNotResetExhaustedRetryBudget`, `domain/engine:TestEngine_NewVisitResetsRetryProgress`, `cmd/arbitron:TestPhase3E2E_RestartAdoptsSecondWorkflowAttempt`, `cmd/arbitron:TestPhase3E2E_RestartKeepsExhaustedRetryBudget`, `cmd/arbitron:TestPhase3E2E_RestartPreservesRemainingRetryDelay`, `cmd/arbitron:TestPhase3E2E_CrashAfterCommitReplays` and `cmd/arbitron:TestMaintenanceHold_EngineRefusesAndReports_Root`. Exercise the snapshot policy with a live manifest edit between failure and manual Retry, asserting the captured policy and persisted grant remain authoritative; include this in the transition test's fixture rather than editing an existing snapshot test. Inspect the concrete call sites of all three new port methods and the existing root setter. Verify that removing the reopen, ignoring the durable budget/deadline, or choosing a different visit/attempt makes the relevant new test fail; restore any temporary deliberate break before proceeding.
- [ ] Require GREEN for all four existing baseline-failing regressions `cmd/arbitron:TestD8PinnedExecutionRoot`, `cmd/arbitron:TestRetryResumeRerunAndSpawnPins`, `cmd/arbitron:TestD8ChildInputPreparationUsesPinnedConfiguredID` and `cmd/arbitron:TestModelPinsWiringRejectsIncompatibleLiveRoute`. Run them with their original assertions (`go test ./cmd/arbitron/ -run '^(TestD8PinnedExecutionRoot|TestRetryResumeRerunAndSpawnPins|TestD8ChildInputPreparationUsesPinnedConfiguredID|TestModelPinsWiringRejectsIncompatibleLiveRoute)$' -count=1`). They must recover through Retry using the existing pinned execution paths; do not change any of those four tests or model pinning/provisioning logic.
- [ ] Run `go test ./domain/engine/ ./cmd/arbitron/`, `go test ./adapter/sqlite/`, `go test ./...` and the R3 race gate `go test -race ./domain/engine/ ./cmd/arbitron/` with existing limits. Run the repository slice gates including build, layering, format, tamper and wiring; no gate waiver or baseline change. Confirm `go list -deps ./domain/engine` contains no adapter or cmd imports, `gofmt -l` on changed Go files is empty and `git diff --check` passes. Record unrelated baseline failures under the run's NOTE rule and fix new failures in scope. Verify changed paths are limited to the plan, domain engine and composition-root package, the existing SQLite assertion still compiles, and no existing test was deleted, skipped, weakened or given a higher timeout. All four baseline regressions named above must pass even though they are on the baseline.
