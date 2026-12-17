---
slice: METHOD-A4-pause-hold-store
title: A run's pause can carry a hold key, stored with the pause
depends_on: [METHOD-S1-default-profiles]
root_test: adapter/sqlite:TestPauseHoldStore_Root
entry_point: PauseHeld
scope_paths: [adapter/sqlite/, cmd/arbitron/, docs/slices/METHOD-A4-pause-hold-store.md]
produces: [PauseHeld, ClearPauseHold, RestorePausedHeld, PauseHoldOf]
consumes: [InstanceRepo, RestorePaused, PauseRestore, ErrNotRunning, ErrNotPaused]
---

# METHOD-A4-pause-hold-store

The owner's answer to DR-059 (question 1, option A): the maintenance pause
skill (METHOD-P7) resumes only the runs it paused, checked by the server in
the same write. A pause can carry the hold's key, and a resume with that key
restores the run only while its current pause still carries it. This slice
is the storage half: a column, its clearing rule, and conditional writes on
`InstanceRepo`. METHOD-A5 builds the engine methods on them and METHOD-A6
the `--hold` flags; nothing calls these methods until A5, so behaviour does
not change here.

It touches one risk area, the database schema (migration 043). Its scope
is `adapter/sqlite/` and `cmd/arbitron/` (neither of which adds a risk
area beyond the schema), but it changes only the migration pair,
`instance_repo.go` (the shared restore helper),
`instance_repo_pause_hold.go` and its test, the migration test
`migration_043_pause_hold_test.go`, and METHOD-S1's legacy
fixture helper in `cmd/arbitron` (below). It depends
on METHOD-S1 because S1 adds migration 042, and migrations apply in order.

## The contract

- **Ordering.** These writes do not have to defend against other pause and
  resume requests interleaving with them: METHOD-A5 serializes every pause
  and resume operation in the engine (one lock held across each operation,
  its reads, its writes and its cascade). Each write here is still a
  single conditional `UPDATE`, so it is also correct against the engine's
  own non-intervention writes (a walker moving a run, a failure, a
  cancel).
- **Column.** Migration `043_instance_pause_hold` adds
  `instances.pause_hold TEXT` (nullable, no default). A run's key is set
  only while the run is paused.
- **Clearing rule.** The same migration adds
  `CREATE TRIGGER instances_clear_pause_hold AFTER UPDATE OF state ON
  instances WHEN NEW.state <> 'paused' AND NEW.pause_hold IS NOT NULL
  BEGIN UPDATE instances SET pause_hold = NULL WHERE id = NEW.id; END;`
  so every write that takes a run out of `paused` (any resume, a cancel, a
  failure) clears its key, whichever code path makes it. The down migration
  drops the trigger and, as `adapter/sqlite/migrations/README.md` says for
  column additions, leaves the column in place.
- **Writes**, all on `*InstanceRepo` in
  `adapter/sqlite/instance_repo_pause_hold.go`, each a single `UPDATE`
  whose `WHERE` carries its condition, except `PauseHeld`, which is one
  transaction of two statements (below). The two state-changing writes,
  `PauseHeld` and `RestorePausedHeld`, set `updated_at` through
  `updatedAtOnWrite` as the other state writes do; `ClearPauseHold` never
  touches `updated_at`:
  - `PauseHeld(ctx, id uuid.UUID, key string) error`: sets
    `state = 'paused'` and `pause_hold = key`, and clears
    `paused_by_instance_id` and `paused_from_state`, where the run is
    `running` or `waiting`; no row matched returns `instance.ErrNotRunning`.
    Clearing the cascade marker in the same write matters because a run
    once paused by a cascade can fail and be retried with its old marker
    still on the row (the failure and retry writes leave those columns
    alone); a held pause must never look like a cascade's pause.
    In the same transaction, only when that conditional write matched a
    row, `PauseHeld` also clears the stale marks the run left on its
    descendants: `paused_by_instance_id = NULL, paused_from_state = NULL`
    on every run whose `paused_by_instance_id = id`, leaving their state,
    key and `updated_at` unchanged. Any such mark belongs to an earlier
    pause of this run that ended without resuming them (the run failed and
    was retried, or a cascade resume skipped them), and the new hold's
    resume must not lift those descendants; they stay paused as plain
    pauses. Both changes commit together or not at all: a pause that loses
    (no row matched) clears nothing, and a failure of either statement
    rolls both back, so there is never a valid hold whose resume could
    claim an earlier pause's marks. An empty key is refused with an error
    before any write.
  - `ClearPauseHold(ctx, id uuid.UUID) (bool, error)`: sets
    `pause_hold = NULL` where the run is `paused` and `pause_hold IS NOT
    NULL`, and changes nothing else (not `updated_at`, not the state). It
    reports whether it cleared a key (one row matched) and returns no error
    when none matched, so clearing a run with no key is a true no-op.
  - `RestorePausedHeld(ctx, id uuid.UUID, restore instance.PauseRestore,
    key string) error`: the same restoring write as `RestorePaused` for each
    `restore.State` (running, waiting, queued, failed), with
    `AND pause_hold = ?` added to the `WHERE` and `pause_hold = NULL` added
    to the `SET`; no row matched returns `instance.ErrNotPaused`, so a run
    whose pause no longer carries the key is left exactly as it is.
    `RestorePaused` and `RestorePausedHeld` build their SQL from one shared
    helper in `instance_repo.go`, so the two cannot drift; `RestorePaused`'s
    SQL and behaviour are unchanged.
  - `PauseHoldOf(ctx, id uuid.UUID) (*string, error)`: the run's current
    key, nil when it has none; a missing run returns
    `instance.ErrNotFound`.
- **The S1 legacy fixture.** METHOD-S1's root-test helper `prepareRootDB`
  (`cmd/arbitron`) builds a legacy database by running every migration and
  then rolling 042 back. A rollback cannot undo 043: its down step leaves
  the column, and deleting version 43 would make the next boot re-run
  `ADD COLUMN` and fail with a duplicate column. So the legacy branch
  instead builds the database at 041 directly: it creates
  `schema_migrations` as `RunMigrations` (`adapter/sqlite/migrate.go`)
  does, then applies, in file-name order, each
  `adapter/sqlite/migrations/NNN_*.up.sql` read from disk with
  `NNN <= 041`, each in its own transaction with its version recorded, as
  `RunMigrations` does, and never applies 042 or 043. The production boot
  (`bootRootAt`) then applies 042 and 043 once each. The legacy branch
  still requires that the highest migration file on disk is 043, so a later
  migration forces a review of the fixture. Its non-legacy branch is
  unchanged (`RunMigrations`, all migrations).
- **Untouched.** No method is added to `instance.InstanceRepository`; A5
  declares the engine's own port. The sqlc `generated/` tree and
  `queries/` are not regenerated or edited: the generated `instances`
  queries name their columns, so the new column does not change them.

## Task 1: The hold key is stored with the pause (root test)

- [ ] Add `TestMigration043PauseHold` in
  `adapter/sqlite/migration_043_pause_hold_test.go`, written first, while
  the package still compiles: on a migrated
  database, the `instances` table has a nullable `pause_hold` column and the
  `instances_clear_pause_hold` trigger exists (`sqlite_master`); after
  executing `migrations/043_instance_pause_hold.down.sql` read from
  `migrationsFS` (as `connection_execution_revision_test.go` runs a down
  step), the trigger is gone and the column remains. Run
  `go test ./adapter/sqlite/ -run Migration043PauseHold -count=1` and
  confirm it fails (no column, no trigger, no down file).
- [ ] Add the root test `adapter/sqlite:TestPauseHoldStore_Root` in
  `adapter/sqlite/instance_repo_pause_hold_test.go`, on `setupTestDB(t)` and `NewInstanceRepo`
  over it, calling the entry point `PauseHeld` and the other new methods
  directly, with a run created through the repository the way
  `instance_repo_stale_queries_test.go` creates one. One subtest each:
  - a running run is paused with `PauseHeld(ctx, id, "hold-1")`: its state
    is `paused` and `PauseHoldOf` returns `hold-1`;
  - `RestorePausedHeld(ctx, id, {State: running}, "hold-1")` restores it to
    `running`, and `PauseHoldOf` then returns nil;
  - after `PauseHeld` with `hold-1`, `RestorePausedHeld` with `hold-2`
    returns `instance.ErrNotPaused`, and the run is still `paused` with key
    `hold-1`;
  - after `PauseHeld` with `hold-1`, `ClearPauseHold` returns true and
    clears the key, and `RestorePausedHeld` with `hold-1` then returns
    `instance.ErrNotPaused` and leaves the run paused; on a paused run with
    no key, `ClearPauseHold` returns false and no error and leaves
    `updated_at` unchanged;
  - stale marks: a running run `p`, runs `c1` and `c2` paused with marker
    `p` and a run `c3` paused with marker `q`; `PauseHeld(ctx, p, "h1")`
    pauses `p`, clears both marker columns on `c1` and `c2` and leaves them
    paused with `updated_at` unchanged, and leaves `c3`'s marker;
  - losing pause: the same rows with `p` already `completed`; `PauseHeld`
    returns `instance.ErrNotRunning` and `c1` and `c2` keep their markers;
  - interrupted pause: the same rows with `p` running, and a temporary
    trigger created by the test that fires only for the marked descendants,
    not for `p` (`CREATE TEMP TRIGGER ... BEFORE UPDATE OF
    paused_by_instance_id ON instances WHEN OLD.paused_by_instance_id = 'p'
    BEGIN SELECT RAISE(ABORT, 'boom'); END;`, with `p`'s id in place of
    `'p'`), so `p`'s own pause write succeeds and the following
    mark-clearing statement fails; `PauseHeld` returns an error, and the
    transaction is rolled back: `p` is `running` again with a null key, and
    `c1` and `c2` keep their markers and from-states;
  - inherited marker: a run written as a cascade pauses it (marker and
    from-state set), then moved to `failed` and back to `running` with
    raw state updates that leave both marker columns, as the failure and
    retry writes do; `PauseHeld` with `hold-1` leaves both marker columns
    NULL, and `RestorePausedHeld` with `hold-1` restores it;
  - after `PauseHeld` with `hold-1`, a plain `RestorePaused` to `running`
    succeeds and the trigger clears the key; and after a second `PauseHeld`,
    an `UpdateState` to `cancelled` clears it too;
  - `PauseHeld` on a `queued` run returns `instance.ErrNotRunning` and
    writes nothing; an empty key is refused by `PauseHeld` and
    `RestorePausedHeld`;
  - `RestorePausedHeld` to `queued` with the right key writes the
    `queued_at` given, and to `failed` writes `failed_node_id` and
    `completed_at`, as `RestorePaused` does;
  - a waiting run paused with `PauseHeld` is restored to `waiting`.
- [ ] Run `go test ./adapter/sqlite/ -run TestPauseHoldStore_Root -count=1`
  and confirm it fails to compile.
- [ ] Add migration `043_instance_pause_hold` (up: the column and the
  trigger in "The contract"; down: `DROP TRIGGER IF EXISTS
  instances_clear_pause_hold;` only).
- [ ] Add `adapter/sqlite/instance_repo_pause_hold.go` with the four
  methods, and move `RestorePaused`'s per-state SQL into a shared helper in
  `instance_repo.go` that both restoring writes call, the held one adding
  its key condition.
- [ ] Run `go test ./adapter/sqlite/ -run TestPauseHoldStore_Root -count=1`
  and see it pass, then `go test ./adapter/sqlite/ -count=1`; all pass,
  including the existing `RestorePaused` and migration tests, and
  `go test ./adapter/sqlite/ -run 'Migration043|PauseHoldStore' -count=1`
  passes.

## Task 2: The S1 fixture and the final checks

- [ ] Update METHOD-S1's `prepareRootDB` in `cmd/arbitron` as "The S1
  legacy fixture" says, and run
  `go test ./cmd/arbitron/ -run TestBundledDefaultProfiles_Root -count=1`;
  it passes, every legacy subtest boots through 042 and 043 with no
  duplicate-column error, and afterwards `schema_migrations` holds 42 and
  43 once each.
- [ ] Run `gofmt -l adapter cmd` and
  `go vet ./adapter/sqlite/ ./cmd/arbitron/`; both are clean.
