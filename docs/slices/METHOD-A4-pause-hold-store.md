---
slice: METHOD-A4-pause-hold-store
title: Production boot installs durable pause-key storage and clearing
depends_on: [METHOD-S1-default-profiles]
root_test: cmd/arbitron:TestPauseHoldStore_Root
entry_point: initDomainWithModelDependencies
scope_paths: [adapter/sqlite/migrations/043_instance_pause_hold.up.sql, adapter/sqlite/migrations/043_instance_pause_hold.down.sql, adapter/sqlite/migration_043_pause_hold_test.go, cmd/arbitron/, docs/slices/METHOD-A4-pause-hold-store.md]
produces: [instances.pause_hold, instances_clear_pause_hold]
consumes: [initDomainWithModelDependencies, RunMigrations, InstanceRepo, Pause, Resume, Cancel]
---

# METHOD-A4-pause-hold-store

Decision [0134](../decisions/0134-the-pause-skill-resumes-only-its-own-pauses-by-a-hold-key.md)
requires a durable key on each run paused by a hold, checked by the write
that restores that run. A4 produces the nullable `instances.pause_hold`
column and its clearing trigger. Production already calls the embedded
migration runner in `initDomainWithModelDependencies`. The root test uses
that entry point and observes the trigger through the booted engine's
existing pause, resume and cancel operations.

The risk checker classifies the migration as `db-schema` and changes
under `domain/engine/` as `engine`. Those are separate R3 areas. A4 owns
`db-schema` and takes over none of A5's engine task. A5 takes over the
repository methods from the previous A4 plan and lands them with its
production engine caller. Ordinary Go files in `adapter/sqlite/` are R2
outside the migration and query directories, so the adapter methods can
land with the engine under A5's single R3 area. A4 depends on S1 because
migration 042 precedes 043 and S1 owns the legacy boot fixture.

## Migration and startup

Migration `043_instance_pause_hold` adds nullable `instances.pause_hold TEXT`
with no default. The `instances_clear_pause_hold` trigger runs
`AFTER UPDATE OF state ON instances` when `NEW.state <> 'paused'` and
`NEW.pause_hold IS NOT NULL`, and sets only `pause_hold = NULL` on
`NEW.id`. Ordinary state writes thereby clear the key on any exit from
`paused`, including resume, cancel and failure. The down migration drops
the trigger and retains the column, following
[the column rollback convention](../../adapter/sqlite/migrations/README.md).
The generated instance queries name their columns explicitly.

The old S1 helper `prepareRootDB` builds the legacy fixture by applying
all migrations and rolling back 042. Once 043 exists its version guard
fails. Rolling 043 back would also leave the column behind and make a
subsequent boot fail on a duplicate column. Build the legacy fixture at
041 from the up files so production boot can apply 042 and 043 once each.

## Handoff to METHOD-A5

- A5 owns and produces `PauseHeld`, `ClearPauseHold`, `RestorePausedHeld`
  and `PauseHoldOf`, plus the per-row keyed cascade write. It owns
  `PauseHoldStore`, `SetPauseHoldStore`, `PauseHold`, `ResumeHold` and
  `ErrPauseHoldReplaced`. A5 wires the store in `cmd/arbitron` and drives
  both keyed methods through the booted production stack in
  `cmd/arbitron:TestPauseHoldEngine_Root`. A5's revised scope needs the
  SQLite repository and tests as well as the engine and composition
  root. A5 consumes A4's schema and supplies the same engine names to A6
  for the REST, MCP and CLI flags.
- Each successful keyed pause writes the key in the same state update for
  the named running or waiting run and for every running, waiting or
  queued descendant the cascade actually pauses. Clear a stale cascade
  marker on the named run in its own pause write. Record the ancestor
  marker and prior state on each newly cascade-paused run. Any
  run already paused retains its existing key, marker, prior state and
  timestamp. A losing pause writes nothing. Drop the previous plan's
  bulk marker clearing. Use the engine's existing per-run authorization
  and branch traversal rules for both keyed cascades, including
  startup-time child pausing under the existing A5 serialization task.
- A keyed cascade resume checks the descendant's own key and existing
  cascade ownership before attempting a restore. Read its saved
  restore state without claiming or clearing its marker first. Check the
  key on that run in the restoring `UPDATE` and consume the matching
  cascade marker in that write. Reuse the existing restore paths,
  including the original queue timestamp, timer and webhook handling,
  and the walker handoff. Run restore side effects only after a
  successful write. Keep A5's plain repause key replacement without a
  timestamp change and its terminal callback ordering.
- The A5 root needs a close and reopen of the same database between
  keyed pause and keyed resume. Include an authorized queued descendant
  newly paused by the hold and an earlier cascade-paused queued
  descendant still marked with the parent ID. Check that the new
  descendant returns to its original queue position, while the earlier
  descendant retains its marker, restore state and timestamp and later
  returns to its original queue position on direct plain resume.
  Include a department lead authorized on the parent and unauthorized
  on a descendant. Check the descendant's row after both operations.
  Exercise resume authorization independently by using an admin to
  create a keyed cascade pause that the lead later attempts to resume
  from the parent. Check that the child's key, marker, restore state,
  state and timestamp are preserved. Control queue admission while
  asserting that a restored child is queued at its saved timestamp.
- A5 starts its repository work with a failing
  `adapter/sqlite:TestRestorePausedHeld_UpdateChecksKey`. Use a test-only
  driver wrapper to record the restoring statement and bound parameters
  actually executed against SQLite. Across the running, waiting, queued
  and failed restore cases, require the paused-state and key equality
  predicates in the executed `UPDATE`'s `WHERE`, with the requested key
  bound there. Exercise a mismatched key on a paused row and check that
  it and its restore metadata are unchanged. Temporarily remove only the
  restoring key predicate and its matching bound argument and observe
  the test fail even if a separate read still checks the key. Restore
  the predicate before completing the task.

## Task 1. Apply migration 043 on fresh and legacy production boots

- [ ] Add `cmd/arbitron:TestPauseHoldStore_LegacyBoot` in
  `cmd/arbitron/bundled_default_profiles_test.go`. Use
  `prepareRootDB(t, "", true, ...)` with the old helper. Before boot,
  require migration 041 to be the maximum applied version, no ledger
  rows for 042 or 043, and no `pause_hold` column. Then call
  `bootRootAt` and require one ledger row each for 042 and 043. Run
  `go test ./cmd/arbitron/ -run '^TestPauseHoldStore_LegacyBoot$' -count=1`
  and observe the missing 043 assertion fail on the base.
- [ ] Add the root test `cmd/arbitron:TestPauseHoldStore_Root` in
  `cmd/arbitron/pause_hold_store_test.go`. Use `keyFreeConfigRoot`,
  disable sample seeding as `bootRootAt` does, and call
  `initDomainWithModelDependencies` directly with the existing catalog
  test dependencies. Close the domain stack at cleanup. Verify 043 is
  recorded on this fresh database. With `adminCtxForLocalUser`, create
  runs through `ds.instanceRepo` owned by the local user. Give them
  future timers using `SetWaiting`, then call `ds.eng.Pause` and verify
  the new column defaults to NULL. Seed a distinct pause key on each
  paused row using bound SQL through `ds.db`, and read it back as a
  precondition. Call `ds.eng.Resume` on one and `ds.eng.Cancel` on the
  other. Read the same rows and require `waiting` and `cancelled`
  respectively, with both keys cleared. Run
  `go test ./cmd/arbitron/ -run '^TestPauseHoldStore_Root$' -count=1`
  and see it fail before the migration.
- [ ] Add `TestMigration043PauseHold` in
  `adapter/sqlite/migration_043_pause_hold_test.go`. On a migrated
  database check the nullable column without a default and the trigger.
  Give two paused rows fixture keys. Move one to `failed` and verify
  its key clears while the other row keeps its key. Execute the
  embedded 043 down file as `connection_execution_revision_test.go`
  executes a down step, then require the trigger to be gone and the
  column to remain. Run
  `go test ./adapter/sqlite/ -run '^TestMigration043PauseHold$' -count=1`
  and see it fail before adding the migration.
- [ ] Add the 043 up and down migrations as specified. Rerun
  `TestPauseHoldStore_LegacyBoot` with the old helper still in place and
  observe it fail at the helper's highest-version guard. Keep the
  migration and the helper repair in this task so the package gate
  sees them together.
- [ ] Update only the legacy branch of `prepareRootDB` to enumerate the
  up files in `adapter/sqlite/migrations/` from disk. Require 043 to be
  the highest up-file version so the next migration prompts fixture
  review. Create `schema_migrations` with the existing definition from
  `RunMigrations`, then apply the files through 041 in filename order,
  applying and recording each version in one transaction. Keep the
  seed callback after fixture preparation. Keep the non-legacy branch
  on `RunMigrations`.
- [ ] Run `go test ./cmd/arbitron/ -run '^TestPauseHoldStore_Root$' -count=1`
  by itself and see it pass. Run the migration test and
  `go test ./cmd/arbitron/ -run '^(TestPauseHoldStore_LegacyBoot|TestBundledDefaultProfiles_Root|TestGeneratedDefaultConfigBootsAndRepairsPendingSeedRoot)$' -count=1`
  and see them pass.
- [ ] Run `gofmt -l adapter/sqlite cmd/arbitron`,
  `go vet ./adapter/sqlite/ ./cmd/arbitron/` and
  `go test ./adapter/sqlite/ ./cmd/arbitron/ -count=1`.
