---
slice: RR-retry-store
title: Persist a manually reopened retry budget and its invocation's next attempt
depends_on: []
root_test: adapter/sqlite:TestRetryProgress_ReopenedBudgetRoot
entry_point: ReopenRetryBudget
scope_paths: [adapter/sqlite/, docs/slices/RR-retry-store.md]
produces: [ReopenRetryBudget, LoadRetryState, NextRetryAttempt]
consumes: [sqlite.Open, sqlite.RunMigrations, sqlite.StepCommitRepo, sqlite.NewStepCommitRepo, sqlite.NewInvocationRepo, sqlite.NewNodeExecutionRepo, sqlite.LoadRetryProgress, sqlite.CommitRetryFailure, sqlite.CommitStep, engine.RetryProgress, engine.ErrRetryProgressConflict, engine.ErrInvocationNotFound]
---

# RR-retry-store

DR-080, records 0183 (corrected) and 0184, as supplied in the brief. This is
slice 1 of 2 of the remote-runners retry-after-restart repair. R3 area:
database schema. All implementation and tests are in `adapter/sqlite/`.

## Grounding and handoff

The retry journal, invocation store and step committer are already on the
epic base. See the remote-runners idea §8, the shared contracts §3, §21 and
§24 (Retry progress and terminal failure replay), P1 T2, P3 T1, T5, T10 and
T13. The current migration numbers on the branch are 042 for
`node_invocations` and 046 for `node_retry_progress` and
`node_retry_failures`. The latest migration is 050. The existing concrete
producer is `StepCommitRepo` in `adapter/sqlite/step_commit_repo.go` and
`step_commit_retry.go`.

`initDomainWithModelDependencies` opens and migrates the database, installs
`NewInvocationRepo(db)`, and builds workspace mobility.
`buildWorkspaceMobility` constructs `NewStepCommitRepo(db)` as
`mobility.Commits`; the engine receives it as its retry-progress store.
This slice adds capabilities to that existing concrete repo. The store
contract tests construct those same repos against the same file-backed,
migrated SQLite database, feed them real invocations and execution records,
and close and rebuild them across a database reopen. This is the store
entry point required by corrected record 0183.

Today an exhausted visit's row holds its last failed attempt. The engine's
`executeWithRetry` loads it and immediately replays exhaustion, including
after `Engine.Retry` on the rebuilt stack. Review item 1 requires the
manual extension of that budget and all subsequent retry progress to be
durable. Review item 2 requires the next attempt to be derived from that
visit's invocation ID. Decision 0046 keeps newest-execution reads for their
existing consumers; retry numbering uses the invocation journal.

Slice 2 depends on `RR-retry-store`. It owns the engine port additions,
the manual Retry transition, recovery and job adoption, and use of the
journal's durable attempt and budget. Its root is
`cmd/arbitron:TestRetryAfterRestartRerunsFailedNodeRoot` (reuse the earlier
red test in `cmd/arbitron/retry_after_restart_root_test.go`); it also owns
the engine tests for restart during a running manual attempt, restart
during the delay between attempts, and a successful retried visit followed
by a failing same-second loop revisit. The four baseline-failing tests
`cmd/arbitron:TestD8PinnedExecutionRoot`,
`cmd/arbitron:TestRetryResumeRerunAndSpawnPins`,
`cmd/arbitron:TestD8ChildInputPreparationUsesPinnedConfiguredID` and
`cmd/arbitron:TestModelPinsWiringRejectsIncompatibleLiveRoute` are required
to pass in slice 2 with their original assertions. The store slice alone
cannot turn those tests green. Leave every existing test intact.

NOTE: The earlier retry-after-restart root test file is absent from this
checkout. Slice 2 must recover the earlier proven-red test as directed by
0183. The brief supplies records 0183 and 0184; their decision files are
absent from this checkout.

## Store contract

- Record 0184 adds exactly `budget INTEGER NULL` (total attempts allowed;
  NULL delegates to the existing manifest retry count) and
  `reopened INTEGER NOT NULL DEFAULT 0` (number of budget reopens) to
  `node_retry_progress`. Down drops both columns. All existing attempt,
  exhaustion, deadline and last-execution facts, and every failure receipt,
  survive the upgrade.
- Add concrete methods to the existing `*StepCommitRepo` in
  `step_commit_retry.go`, with types already available on base so slice 2
  can declare the corresponding domain port without importing SQLite:

  ```go
  ReopenRetryBudget(ctx context.Context, invocationID uuid.UUID, additionalAttempts int) error
  LoadRetryState(ctx context.Context, invocationID uuid.UUID) (progress engine.RetryProgress, budget *int, reopened int, err error)
  NextRetryAttempt(ctx context.Context, invocationID uuid.UUID) (int, error)
  ```

- Reopen an exhausted, open invocation using the caller's supplied retry
  count (the number of additional allowed attempts, including the immediate
  new attempt). Atomically clear `exhausted`, set
  `budget = COALESCE(budget, attempt) + additionalAttempts`, increment
  `reopened` and advance `attempt` by one. In the NULL-budget case the
  exhausted attempt is the journal's previous limit. The deadline for
  that exhausted row is already NULL under the failure-journal contract;
  the reopened attempt is immediately eligible. Preserve
  `last_execution_id` and all `node_retry_failures` and execution rows.
  Keep the same invocation. Apply the existing open-invocation and
  attempt/exhaustion conflict rules, using `engine.ErrInvocationNotFound`
  for an unknown invocation and `engine.ErrRetryProgressConflict` for a
  conflicting reopen (including a second reopen of a now-live budget).
  A positive additional-attempt count is required to raise a budget; the
  exhausted-row guard leaves an already-reopened attempt unchanged.
- Load the persisted attempt, deadline, exhaustion, last execution,
  nullable budget and reopened count from the exact invocation's journal.
  For an invocation without failures, return the existing initial attempt
  1, NULL budget and zero reopens. The existing `LoadRetryProgress` method
  retains its signature and old progress semantics using the same read.
  The new full-state load must be a coherent read of the journal position
  and its budget. Existing unknown-invocation errors and last-execution
  lookup by exact ID remain.
- `NextRetryAttempt` exposes the journal's next executable attempt for an
  open invocation: 1 with no failure journal, the current persisted
  attempt for an unexhausted position, and the exhausted position's attempt
  plus one for a manual reopen. The exhausted result is a numbering fact;
  reopening the budget is what makes that attempt eligible. Derive from
  `node_retry_progress` and its `node_retry_failures` invariant (one
  failed execution per invocation and attempt), using invocation ID. The
  prior visit's attempt and timestamp cannot influence this answer.
- Subsequent failures use the existing `CommitRetryFailure` transaction
  and contract: invocation/run/node/attempt CAS, failed execution and
  failure receipt written once, attempt advanced and deadline stored when
  retryAt is non-nil, exhaustion recorded when retryAt is nil. Preserve
  budget and reopened through that upsert and all replays. An identical
  old failure replay returns the current position, while a conflicting
  receipt or stale new failure writes nothing. The caller supplies
  retryAt as today; budget selection and enforcement in the retry loop
  belong to slice 2. The store works with the numeric increment supplied
  by its caller and does not read the manifest. Any decision on changed
  manifest retry policy between attempts is for slice 2, which must raise
  an unresolved contract under the ARB gap rule before implementing it.

## Task 1: Add and reverse migration 051

- [x] Write `adapter/sqlite:TestMigration051_RetryBudgetRoundTrip` in `adapter/sqlite/migration_051_retry_budget_test.go`. RED: use `Open`, `historyDB`, `applyAs` and `upFile` patterns from `migration_epic_renumber_test.go` to build a file-backed database at exactly version 050. Create real invocation/execution fixtures and insert old-format progress and matching failure receipts using the migration 046 columns (one exhausted and one with a pending deadline). Seed with old-schema SQL so the fixture remains valid after the new loader lands. Run `RunMigrations`, verify version 051 recorded once, the two columns have the exact 0184 type/null/default properties using `pragma_table_info`, old rows have NULL budget and reopened=0, all original progress fields, execution IDs and failure receipts are equal to their pre-upgrade values. Verify a fresh `RunMigrations` database has the same schema, and a second migration pass is a no-op. Give one upgraded row a populated budget and nonzero reopened count, then read and execute the embedded 051 down SQL on the upgraded fixture (as existing down-migration tests do), requiring both columns absent, every old field and receipt preserved, and foreign-key checks clean. Exercise up again after deleting only the 051 version marker in the test fixture. Run `go test ./adapter/sqlite/ -run '^TestMigration051_RetryBudgetRoundTrip$' -count=1` and observe failure on the missing migration/columns before adding SQL.
- [x] Add `adapter/sqlite/migrations/051_retry_budget.up.sql` with `ALTER TABLE node_retry_progress ADD COLUMN budget INTEGER NULL;` and `ALTER TABLE node_retry_progress ADD COLUMN reopened INTEGER NOT NULL DEFAULT 0;`. Add `051_retry_budget.down.sql` dropping those two columns. The embedded migration loader discovers them without changing migration code or any earlier migration.
- [x] Run the new migration test and existing `TestRunMigrations` and `TestMigration046_RetryProgressSurvivesReopen` tests in `adapter/sqlite`; require GREEN.

## Task 2: Reopen, read and advance the durable budget

- [x] Write the root test `adapter/sqlite:TestRetryProgress_ReopenedBudgetRoot` in `adapter/sqlite/step_commit_retry_reopen_test.go`. Build the real repos with `openStepDB`, `seedOpenInvocation` and `NewStepCommitRepo` on a file in `t.TempDir()`. Commit attempt 1's failed execution with nil retryAt through `CommitRetryFailure`. Call `repo.LoadRetryState(ctx, inv)` for each asserted position, including after each database reopen. Verify the original exhausted position, NULL budget, zero reopens and exact last execution. Call `repo.ReopenRetryBudget(ctx, inv, 2)` directly in the root test body. Verify budget=3, reopened=1, attempt=2, exhausted=false, nil deadline and same last execution. Assert no new failed receipt or execution was manufactured. Close the database before recording an attempt-2 outcome, reopen using `openStepDB`, reconstruct the repos and call `NewInvocationRepo(db).Begin` for the same run/node; require the same invocation ID and read back all those fields. This models the store boundary for restart while the manual attempt is running.
- [x] In the same root test, commit a real attempt-2 failure with a fixed non-nil retry deadline (UTC, second precision per existing converters). Reopen the database again before the next attempt can be committed, reconstruct the repos and read from the same invocation. Require attempt=3, exactly that deadline, exhausted=false, budget=3, reopened=1 and attempt-2 execution as the last failure. Replaying the original attempt-1 failure with its identical payload and nil retryAt must return the current attempt-3 position and leave the complete state and row counts unchanged. Use `NewNodeExecutionRepo(db).ListByInstance` and invocation-keyed reads of failure receipts as sinks; require exactly the two original failed executions and their distinct receipts. Commit attempt 3 with nil retryAt; require exhausted=true with attempt=3, nil deadline and the same budget and reopen count. Manually reopen again with additionalAttempts=2, close and reopen the database and require budget=5, reopened=2, attempt=4, exhausted=false and all three failed receipts intact.
- [x] Write `adapter/sqlite:TestRetryProgress_ReopenAtomicityAndConflicts` in the same file. Start two distinct invocations; exhaust one at attempt 2 with two journaled failures and leave the other exhausted at attempt 1. Reopen only the first for two additional attempts, requiring budget=4, reopened=1 and attempt=3, and verify the other invocation's entire progress and receipts are unchanged. On the still-exhausted second invocation, inject an aborting SQLite update trigger on `node_retry_progress` when the reopen counter increments, require the error and the entire original exhausted row and receipts unchanged, remove it, then reopen successfully. Reject unknown invocation, a committed invocation that still has an exhausted journal (commit that visit through `InvocationRepo.Commit`), zero/non-positive increment and an already-live budget without any update. On a fresh exhausted invocation, race two reopen calls; require one succeeds and one conflicts, a single increment of budget/reopened/attempt and no lost or duplicated receipt. Inject a failure in the existing failure-journal transaction after a reopen, verify the budget, attempt, deadline, execution count and receipt count remain unchanged, remove the trigger and commit successfully. Check identical replay and conflicting receipts after reopen as in `TestRetryProgress_ConflictingReplayRejected`. Include the initial known invocation with no journal (attempt 1, NULL budget, reopened=0), and an unknown ID returning `engine.ErrInvocationNotFound`. Run both new named tests before implementing the methods, observe RED (missing concrete methods), and retain the existing tests.
- [x] Add only `adapter/sqlite/queries/retry_budget.sql` for the new SQL. Provide an invocation-ID-keyed full-state read (join `node_invocations` to its progress, with nullable fields for a missing progress row), and the guarded atomic reopen update defined above. Use explicit projected columns and uniquely named result/parameter types, avoiding a dependency on new table structs in the hand-curated `generated/models.go`. Generate in an isolated temporary directory inside the workspace using the migrations and new query file with a scoped sqlc config, then keep only `adapter/sqlite/generated/retry_budget.sql.go`. Never run a blanket sqlc generate in the checkout; do not modify `sqlc.yaml`, other queries or any existing generated file. Remove temporary generation inputs and outputs. The new repo methods must drive these generated queries against the actual database and transaction.
- [x] Implement `LoadRetryState` and `ReopenRetryBudget` as specified on `StepCommitRepo`. Reuse existing converters for deadlines, nullable integers and IDs and the exact-ID `loadNodeExecution` reader. Preserve `LoadRetryProgress`'s existing return type by delegating to the shared read. Follow the existing retry journal transaction and write-lock-before-read pattern; validate open invocation and exhausted position, apply the guarded update in that transaction and check affected-row count. Use the transaction's generated queries rather than calling a DB-backed repo while holding the single connection. On any error roll back. Keep the existing failure journal's exact receipt CAS, payload hash, trace and atomic progress upsert; ensure the upsert preserves both new fields. Existing progress writes omit these columns on initial insert, using the migration defaults. No engine signature or other domain change.
- [x] Run `go test ./adapter/sqlite/ -run '^TestRetryProgress_' -count=1` and see the new and existing retry-progress tests pass, including deadline round-trip and failure/counter atomicity. Run the root on its own with `go test ./adapter/sqlite/ -run '^TestRetryProgress_ReopenedBudgetRoot$' -count=1`.

## Task 3: Expose durable next attempt across same-second visits

- [x] Write `adapter/sqlite:TestRetryProgress_NextAttemptByInvocation` in `step_commit_retry_reopen_test.go`. Set a fixed whole-second clock on `InvocationRepo` and the commit repo, and use the same second for all executions' StartedAt/CompletedAt (including the second visit's creation). With the real store, begin visit 1 of a run's node A, journal its exhausted attempt 1, require `NextRetryAttempt` gives 2, reopen it for one attempt, require the answer still 2. Record its success at attempt 2 through `CommitStep` in advance mode with a back-edge to A, closing visit 1. Begin visit 2 of that same run/node, require its ID differs and its initial next attempt is 1; journal the exhausted failure at attempt 1. Assert that visit 1's attempt-2 success and visit 2's attempt-1 failure both exist in the same second; identify the success through visit 1's `step_commits.execution_id` and the failure through visit 2's `node_retry_failures.execution_id`. Close/reopen the file, reconstruct the repos, verify `Begin` reuses visit 2, then require `NextRetryAttempt(ctx, visit2.ID)` is 2, reopen visit 2 and verify its persisted attempt is 2 (not 3), budget=2, reopened=1. Assert visit 1's progress and its committed state are unchanged, and failure receipts stay partitioned by invocation ID. Check a pending deadline position returns its persisted attempt without increment and unknown invocation returns `engine.ErrInvocationNotFound`. Run the new test before implementing `NextRetryAttempt` and observe RED.
- [x] Implement `NextRetryAttempt` using the durable position returned by the shared invocation-keyed read, respecting the exhausted versus live semantics above. Existing `node_retry_progress.attempt` already records the position atomically with `node_retry_failures`; no trace timestamp filter, latest-execution lookup by node, or new attempt table. Make the focused test GREEN.
- [x] Run `go test ./adapter/sqlite/`, `go test ./domain/engine/ ./cmd/arbitron/` and the repository Go gate `go test ./...`. The required `go test -race ./adapter/sqlite/` gate runs on the complete slice after Task 4 (record 0200). Account for baseline failures according to the run rules; the four named model-pin regressions and the earlier retry-after-restart root belong to slice 2. Any new failure must be fixed inside scope or raised for a scope decision. Verify the three new store test groups and migration test pass, `gofmt -l` on the changed Go files is empty, `git diff --check` passes, and the changed paths are limited to the plan and the new migration pair, query, generated query output, retry repo and new store tests.

## Task 4: A shared migrated template for adapter/sqlite tests

Record 0200 (DR-088, reproduced in the owner's brief) adds this task because
migration 051 pushed the package's tests beyond the race gate's time limit:
the target branch's `setupTestDB` in `integration_test.go` runs the full
migration chain for every test database. The slice branch
`arb/rr-retry-store-1` already carries the implementation in commit
`6672bba2`: `adapter/sqlite/migrated_template_test.go` provides the shared
serialized template and private-copy helper, and `setupTestDB` already calls
`openMigratedMemoryDB(t)`. This task verifies that implementation and adds
the missing coverage through `setupTestDB`. Keep the existing
`adapter/sqlite:TestMigratedTemplateMatchesFreshMigration` and every one of
its assertions unchanged. Only `adapter/sqlite/migrated_template_test.go`
and, if a defect in the existing switch needs correction,
`adapter/sqlite/integration_test.go` are in scope for this task. All changes
are test-only. All gates, including the full race gate, remain required with
their existing limits.
Tests that explicitly exercise migrations against an empty, historic or
file-backed database continue to use their own real migration setup.

- [ ] Write the task's root test `adapter/sqlite:TestMigratedTemplate_CopyIsFullyMigratedAndPrivate` first in `adapter/sqlite/migrated_template_test.go`, before changing either existing helper. Open an independent empty database with `Open(":memory:")`, run the real `RunMigrations` on it and register its cleanup. Obtain two databases by calling `setupTestDB(t).DB` directly in the root test body, the entry path used by the package's other shared-helper callers. For each copy, compare the complete applied migration version set with the independent reference using `appliedVersions`, require version 051 present and `MAX(version)` equal to the fresh database's latest version (051), and compare all tables and indexes using `SELECT type, name, tbl_name, sql FROM sqlite_schema WHERE type IN ('table', 'index') ORDER BY type, name`. Include automatic indexes and preserve nullable SQL definitions in the comparison. Verify the `node_retry_progress` columns from migration 051 are present. Snapshot the seeded users of both copies and compare their usernames and roles with the reference. Delete the seeded users in the first copy, require a successful write affecting rows and read back the deletion. Require the second copy still has its original data. Obtain a third copy through `setupTestDB(t).DB` after the write and require it has the original data and matches the independent reference in the same complete version and schema comparisons. The test must fail on any stale or partial migration, missing schema object, shared writable database or contaminated template. The required root is RED on the target branch because neither the template nor this root test exists there. A focused command reporting no tests to run is not evidence of a failing assertion. On the slice branch, demonstrate the new test's RED with a deliberate local break before any corrective implementation: temporarily make successive `setupTestDB` calls share one writable database, run `go test ./adapter/sqlite/ -run '^TestMigratedTemplate_CopyIsFullyMigratedAndPrivate$' -count=1`, and observe the independence assertion fail. Restore the temporary change immediately, retain the new test, and record the observed failure. Do not commit the intentional break.
- [ ] Verify the template introduced by `6672bba2` meets record 0200: `migratedTemplate` uses `sync.OnceValues` to open an empty database through `Open`, applies all real migrations including 051 once per test binary, serializes the result via `rawSQLiteConn`, closes the source database and retains the immutable image and initialization error. Verify `openMigratedMemoryDB` opens a private database for each caller, deserializes the image into that database's own writable storage, registers independent cleanup, releases the raw connection before SQL through `*sql.DB`, restores normal SQLite settings and fails the requesting test on initialization or copy errors. Verify `setupTestDB` delegates to that helper with its existing signature and `testDB{DB: db}` return shape. Copies must require no migration rerun. Correct only defects exposed by these checks, keeping the existing `TestMigratedTemplateMatchesFreshMigration` and its assertions unchanged.
- [ ] With the deliberate break restored and the verified implementation in use, run `go test ./adapter/sqlite/ -run '^TestMigratedTemplateMatchesFreshMigration$|^TestMigratedTemplate_CopyIsFullyMigratedAndPrivate$|^TestRunMigrations' -count=1` and require GREEN for both template tests and the existing migration tests. Exercise the new root on its own with `go test ./adapter/sqlite/ -run '^TestMigratedTemplate_CopyIsFullyMigratedAndPrivate$' -count=1`. Preserve every existing test assertion, fixture and migration-specific setup.
- [ ] Run `go test ./adapter/sqlite/ -count=1` and require every new and existing package test to pass. Run the full slice gates, including the full race gate (`go test -race ./adapter/sqlite/`) at its existing limits, with no test selection, timeout changes or gate changes. Verify `gofmt -l` on the changed Go files and `git diff --check` are clean. Extend Task 3's final changed-path check by exactly `adapter/sqlite/migrated_template_test.go` and `adapter/sqlite/integration_test.go` for this task. Verify the existing `TestMigratedTemplateMatchesFreshMigration` and all other pre-existing test assertions are unchanged.
