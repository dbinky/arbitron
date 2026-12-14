---
slice: DBLOCK-S1-owner
title: One process owns the database; a second is refused before it opens it
root_test: cmd/arbitron:TestDatabaseOwnerLock_Root
entry_point: initDomain
scope_paths: [adapter/sqlite/owner_lock.go, adapter/sqlite/owner_lock_test.go, cmd/arbitron/, README.md, docs/slices/DBLOCK-S1-owner.md]
produces: [OwnerLock, AcquireOwner, OwnerLockPath, ResolveDatabasePath, ErrDatabaseInUse]
consumes: [initDomain, initDomainWithModelDependencies, ModelDependencies, startMCPStack, Open, RunMigrations, buildValidateDeps]
depends_on: []
---

# DBLOCK-S1-owner

Decision 0052 (DR-014, question 1): every `arbitron` command that opens the
database holds an exclusive lock on it for its whole life, and refuses to
start, before it opens the database, if another process holds it. A second
server, a stdio `arbitron mcp` or `arbitron connection validate` against a
database a server is using is refused. `promote-prod.sh` takes the same lock
from shell (`flock`) from the stop to the start.

The owner chose (2026-12-09) to keep the existing multi-process crash and
recovery tests and their assertions: their second process becomes an
explicitly unowned test peer, as the contract says.

## Covered, and not covered

Covered: the two places the binary opens the database,
`initDomainWithModelDependencies` (behind `initDomain`, `runServe` and
`startMCPStack`) and `buildValidateDeps` (`arbitron connection validate`).

Not covered, and not to be changed: `adapter/sqlite.Open` and every other
file in `adapter/sqlite`; the hold, the queue and the engine; anything in
`domain/`. No new config key: the lock is always on.

## Contract (owned by this plan)

Which database. The lock names the database file on disk, not the spelling
of its path:

- `ResolveDatabasePath(dbPath string) (string, error)` gives the one spelling used for the lock and `Open`. `initModelState` keeps the configured path exactly as today, so an existing `<configured path>.model-state.key` is found where it was. `":memory:"` and `""` are returned verbatim before any filesystem work. Otherwise it splits the original string at its last `/` without cleaning it; a relative spelling (the shipped default is `./arbitron.db`) is prefixed with the working directory and `/` by string concatenation.
- That unclean parent is resolved by the filesystem (`filepath.EvalSymlinks` on the raw parent string, which resolves each symlink before applying a following `..`); `filepath.Clean`, `Abs` or `Join` are never applied before that. The result is the resolved parent, `/`, and the base name.
- So `/srv/current/../app.db`, with `/srv/current` a symlink to `/data/releases/v1`, resolves to `/data/releases/app.db`, as the kernel would open it, and two names for one directory give one lock.
- A final component that is a symlink is followed (decision 0056): the result is `filepath.EvalSymlinks` of the resolved path, so the lock and `Open` use the file it points to. A dangling final symlink keeps working as today (`Open` creates its target): its target is read with `os.Readlink` (relative to the link's directory), and resolved by these same rules, at most 40 links deep; the result names the file `Open` will create, and the lock names it too. A loop or more than 40 links is an error.
- Refused (decision 0056), with an error that is not `ErrDatabaseInUse`, that says why, and before creating anything: a path starting with `file:` or containing `?` (SQLite connection-string forms), and an existing database file with more than one hard link.

Lock file. `OwnerLockPath(dbPath string) (string, error)` returns
`<resolved directory>/<base name>.owner.lock`, with the same refusals. A shell
caller (`promote-prod.sh`) uses the literal `<database path>.owner.lock` of an
absolute database path without symlinks. The lock file is never deleted.

Acquire. `AcquireOwner(dbPath string) (*OwnerLock, error)`:

- `":memory:"` and `""` return a no-op lock: every acquire succeeds and `Release` does nothing.
- Otherwise it opens the lock file with `O_RDWR|O_CREATE|O_CLOEXEC|O_NOFOLLOW` and mode `0600`, checks with `Fstat` that it is a regular file with exactly one link (else it closes it and refuses, writing nothing), and takes `flock(LOCK_EX|LOCK_NB)`.
- `flock(2)` is the lock `flock(1)` takes, so `flock -n <db>.owner.lock` in a script and this call exclude each other across processes; the shell side is tested with `promote-prod.sh`, not in Go. Close-on-exec means child processes never inherit it, so the lock ends with its owner.
- Taken: an error with `errors.Is(err, ErrDatabaseInUse)`, naming the database path, the lock path and the pid read from the lock file (best-effort); the descriptor is closed.
- Any other failure (a missing directory, a permission error, a refused path form) returns that error, not `ErrDatabaseInUse`.
- On success, only after the checks and the lock, it truncates the file and writes the holder's pid and a newline (diagnostic only).

Release. `(*OwnerLock).Release() error` unlocks and closes the descriptor and
never removes the file. It is idempotent and safe on a nil receiver.

Sentinel. `var ErrDatabaseInUse = errors.New("database is in use by another arbitron process")`.

Wiring:

- `initDomainWithModelDependencies` resolves `cfg.Database.Path` once with `ResolveDatabasePath`, then calls `AcquireOwner` and `adaptsqlite.Open` with that same resolved path (the acquire immediately before the open) and `initModelState` with `cfg.Database.Path` unchanged, so a refused start opens nothing, runs no migration and recovers nothing. `buildValidateDeps` does the same.
- The lock is the field `domainStack.ownerLock`, released in `Close` after the database closes. The release on a failed start is registered before `Open` is called, so it also covers `Open` failing.
- `buildValidateDeps` acquires before its `Open`; its returned cleanup releases after closing the database, and every failure path in it releases. The lock is held until the caller runs the cleanup.
- The refusal reaches the user as the returned error.

The unowned test peer. `ModelDependencies` gains an unexported field
`unownedTestPeer bool`. When set, `initDomainWithModelDependencies` takes no
owner lock and `domainStack.ownerLock` stays nil. No non-test file sets it; a
test (`TestOwnerLock_UnownedPeerOnlyInTests`) scans the package's non-test
`.go` files and fails if any of them mentions `unownedTestPeer` outside its
declaration and the one check that reads it.

Existing tests:

- Simulated crashes that close only `ds1.db` and boot a second stack on the same database (`spawn_wait_e2e_test.go`, `group_e2e_test.go`, `group_behaviors_e2e_test.go`) also call `ds1.ownerLock.Release()` right after `ds1.db.Close()`, and change nothing else. A dead process holds no lock.
- Tests whose second process or stack runs on the same database while another is alive (the layout and sample-seed peer, crash, race, rename and swap tests, and their helper processes) build that second stack with `unownedTestPeer: true` through `initDomainWithModelDependencies`, or through a helper that passes it. Every assertion, barrier and timing stays as it is.
- Where the real binary is one of the parties, the binary owns the lock and every in-process party is unowned. In `TestLayoutMCPStdio_SharedPeerCrash` and `TestLayoutMCPStdio_RenamePeerCrash` the in-process fixture and the crash writer pass `unownedTestPeer: true` at those call sites (the shared `e.boot` default stays owned), and the launched `arbitron mcp` owns the lock.
- `TestLayoutStdioProtocol_ServeStdioAndPeerMCPBootWithoutLock` runs the real binary, which always takes the lock. While `serve` is alive it asserts that the `arbitron mcp` peer exits refused, naming the lock. After `serve` exits it runs its existing peer read and write checks against that database.
- No assertion is weakened or deleted. If one cannot be kept this way, stop and report it rather than changing what it checks.

## Task 1: The owner lock

- [x] Add `TestAcquireOwner` in `adapter/sqlite/owner_lock_test.go`, on database paths in `t.TempDir()`: a first acquire succeeds; the lock file is exactly the literal `<dbPath>.owner.lock`, mode `0600`, holding the current pid; a second acquire fails with `ErrDatabaseInUse`, its message holding the lock path and the pid.
- [x] In the same test: after `Release` the file still exists and a new acquire succeeds on the same file (`os.SameFile` before and after); `Release` twice and on a nil `*OwnerLock` return nil; `":memory:"` and `""` acquire twice without error.
- [x] In the same test: two databases in one directory are held at once; a path through a symlinked directory contends with the real one; `./x.db` after `t.Chdir` contends with its absolute spelling; eight goroutines acquiring at once give one success and seven `ErrDatabaseInUse`.
- [x] Add `TestResolveDatabasePath`: `./x.db` after `t.Chdir` gives the absolute path; with `<tmp>/link` a symlink to `<tmp>/real/v1`, `<tmp>/link/../app.db` gives `<tmp>/real/app.db` (not `<tmp>/app.db`), and acquiring that spelling contends with `<tmp>/real/app.db`; a missing parent is an error; `":memory:"` and `""` come back verbatim.
- [x] In the same test: a database path that is a symlink to `<tmp>/real.db` gives `<tmp>/real.db`, and acquiring it contends with `<tmp>/real.db`; a dangling `<tmp>/alias.db` pointing at `<tmp>/new.db` gives `<tmp>/new.db`, and a link loop is an error.
- [x] In the same test, refused with an error that is not `ErrDatabaseInUse` and no lock file created: a `file:` path, a path with `?`, a database file with a second hard link, and a missing directory. A lock file that is a symlink to a file is refused and that file's bytes are unchanged. See it fail to compile.
- [x] Add `TestAcquireOwner_CrossProcess`: re-exec the test binary (`-test.run=TestOwnerLockHelperProcess`, env vars for the path, a ready file and a mode). Mode hold: the helper acquires, writes the ready file and blocks until stdin closes; the parent is refused with the helper's pid; after the helper exits the parent acquires.
- [x] In the same test, mode orphan: the helper acquires, starts `sleep 30` as its own child, writes the child's pid to the ready file and exits without `Release`; while that child is alive the parent acquires; a cleanup kills the child.
- [x] In the same test, mode raw: the helper takes `syscall.Flock(LOCK_EX|LOCK_NB)` itself on the literal lock path (as `flock(1)` would) and blocks until stdin closes; the parent is refused with `ErrDatabaseInUse`; after the helper exits the parent acquires. See it fail.
- [x] Implement `ResolveDatabasePath`, `OwnerLockPath`, `AcquireOwner`, `OwnerLock.Release` and `ErrDatabaseInUse` in `adapter/sqlite/owner_lock.go` as the contract says; make every test in `adapter/sqlite` pass.
- [x] Run `go test -race ./adapter/sqlite/` and `gofmt -l adapter/sqlite`.

## Task 2: Wiring, the test peer and the existing tests

- [x] Add the root test `cmd/arbitron:TestDatabaseOwnerLock_Root` in `cmd/arbitron/database_owner_lock_test.go`, with temporary configs as `maintenance_hold_test.go` does. Case one: the test holds `AcquireOwner(dbPath)` for a database that does not exist yet; `initDomain` and `startMCPStack` each fail with `ErrDatabaseInUse` and the database file still does not exist.
- [x] In the root test, case two: stack A from `initDomain` plus `Start`, `ds.Close` registered; a second `initDomain` on the same config fails with `ErrDatabaseInUse`; stack A still runs a one-node script workflow (supporting file `ok.sh` printing `{}`), triggered through `ds.eng.Trigger`, to `completed` within 10 seconds.
- [x] In the root test, case three: after stack A's `Close`, `initDomain` on the same config succeeds. Case four: a workspace path that is a regular file fails startup after the database opened, and then `AcquireOwner(dbPath)` succeeds. Case five: a database file of invalid bytes makes the open fail, the error is the open's, and then `AcquireOwner(dbPath)` succeeds.
- [x] In the root test, case six: a config whose database is `./arbitron.db`, with the working directory set by `t.Chdir`, starts; while it runs, `AcquireOwner` on the absolute spelling is refused. Case seven: a database path `<tmp>/link/../app.db` with `<tmp>/link` a symlink to `<tmp>/real/v1` starts, the database file is created at `<tmp>/real/app.db`, and `AcquireOwner("<tmp>/real/app.db")` is refused while it runs. See the root test fail.
- [x] In the root test, case eight: with the database path `<tmp>/alias.db`, a symlink to `<tmp>/real.db`, startup succeeds, the model-state key is `<tmp>/alias.db.model-state.key` (the configured path, as today) and no `<tmp>/real.db.model-state.key` appears; a second start after `Close` reuses that key.
- [x] Add `TestOwnerLock_UnownedPeerOnlyInTests` as the contract says. Extend the existing in-memory startup test in `model_state_secret_wiring_test.go` to run with `t.Chdir` into a temporary directory and assert that no database file and no owner lock appear there. See them fail.
- [x] Wire `AcquireOwner` into `initDomainWithModelDependencies` as the contract says, with the field `ownerLock` and the `unownedTestPeer` option.
- [x] Repair the existing tests exactly as the contract's "Existing tests" says: the three simulated crashes release the lock; the peer stacks pass `unownedTestPeer: true`; the binary stdio test asserts refusal while `serve` lives and runs its peer checks after.
- [x] Run `go test ./cmd/arbitron/` (every test passes) and `gofmt -l cmd/arbitron adapter`.

## Task 3: `connection validate` and the README

- [x] Add `TestBuildValidateDeps_OwnsTheDatabase` in `cmd/arbitron/connection_owner_lock_test.go`, with `HOME` set to a temporary directory holding `.arbitron/config.yaml` for a temporary database. First, on a fresh path the test holds: `buildValidateDeps` fails with `ErrDatabaseInUse` and creates no database file; release it.
- [x] In the same test: `buildValidateDeps` succeeds; before its cleanup runs, `AcquireOwner(dbPath)` is refused; after the cleanup it succeeds. Then a failure after the acquire (a malformed master key in the environment, with a connection present so the key is needed) returns an error, and `AcquireOwner` succeeds afterwards. See it fail.
- [x] Wire `ResolveDatabasePath` and `AcquireOwner` into `buildValidateDeps` before its `Open` (which uses the resolved path), released by its cleanup and on every failure path; make it pass.
- [x] Add a short paragraph to `README.md` where running the server is described: one arbitron process owns the database at a time through `<database>.owner.lock`; a second `serve`, `mcp` or `connection validate` against the same database is refused with the holder's pid.
- [x] Run `go test ./cmd/arbitron/ ./adapter/sqlite/` and `gofmt -l cmd/arbitron adapter`.

## Task 4: The race gate's load window (decision 0060)

Under the race gate's load (the whole `cmd/arbitron` suite, about 45 tests at once) a subtest that takes about 1.2 s alone took 21 to 29 s, and the 5-second window in `TestGroupE2E_PostLaunchWriteFailureBlocksErrorBehaviorUntilRecovered` failed once. Its sibling `TestGroupFilesE2E_OutputStorageFailureBlocksErrorBehaviorUntilRecovered` checks the same property with a 20-second window. The owner approved raising this one window (DR-016, 1A).

- [x] ARB-ALLOW raise-timeout cmd/arbitron:TestGroupE2E_PostLaunchWriteFailureBlocksErrorBehaviorUntilRecovered
- [x] In `cmd/arbitron/group_launch_failure_e2e_test.go`, change only the `require.Eventually` window that waits for the parent to reach `waiting` after `Trigger` from `5*time.Second` to `20*time.Second`. Keep its condition, its poll interval and its immediate failure when the parent is already terminal, and change no other assertion, barrier or timing.
- [x] Run `go test -race -count=3 -run 'TestGroupE2E_PostLaunchWriteFailureBlocksErrorBehaviorUntilRecovered' ./cmd/arbitron/` (every run passes) and `gofmt -l cmd/arbitron`.

## Task 5: The stdio layout-groups test's in-process peer (decision 0055)

CI failed `TestLayoutGroups_RealRootSavedRevisionReachesReviewedSink` in its three `stdio` subtests: the test's in-process stack held the owner lock, so the `arbitron mcp` subprocess it starts on the same database was refused. Decision 0055: where the real binary is a party, the binary owns the lock, and the in-process side is the test-only unowned peer. The test needs a browser, so it skips in the gate container (DR-017); CI runs it.

- [x] In `cmd/arbitron/layout_groups_e2e_test.go`, for the `stdio` transport only, boot the in-process stack with `env.bootUnownedPeer(t)` instead of `env.boot(t)`; the `service` and `http` transports keep `env.boot(t)`. Change no assertion, barrier or timing.
- [x] Run `go vet ./cmd/arbitron/`, `gofmt -l cmd/arbitron`, and `go test ./cmd/arbitron/ -run 'TestLayoutGroups_RealRootSavedRevisionReachesReviewedSink|TestDatabaseOwnerLock'` (the layout test skips without a browser; the owner-lock guard test passes).
