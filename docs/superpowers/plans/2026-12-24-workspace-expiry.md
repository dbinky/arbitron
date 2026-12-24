# Workspace Expiry Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Arbitron removes the workspaces of ended runs after 7 days by default, after one notice and a 3-day wait, and refuses to retry a run whose workspace has expired.

**Architecture:** An hourly sweeper in `domain/engine` starts from the directories on disk, loads the run trees they belong to, and works only on trees that are over. It marks each run expired under the lock retry uses, then deletes the directory outside the lock. Directories with no run are only reported.

**Tech Stack:** Go 1.25.5, SQLite (hand-written queries), koanf, React 19, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-24-workspace-expiry-design.md`

## Global Constraints

- Strict TDD. Each unit's tests cover happy path, success, failure, error and edge cases.
- `domain/` imports no adapter package.
- Default retention is 7 days. `0` turns expiry off. The notice wait is 3 days (72h). The unmatched-directory age is 24h. The sweep runs hourly.
- Never delete a directory unless this database records its run as ended.
- Never delete while holding `walkersMu`. Never take `Engine.mu` or the conversation handler's `turnMu` while holding `walkersMu`.
- Do not run `sqlc generate`. New queries are hand-written in the repo files, as `ListChildren` and `MarkCascadePaused` are.
- Migrations 043 and 044 are free on `main` but also used by unmerged branches (`dev-remote-runners-2026-11-19-57bc840c`, `arb/epic-failing-tests`). Before the final gate, renumber if `origin/main` has taken them.
- Migrations: up and down pairs. Down does not drop added columns (`adapter/sqlite/migrations/README.md`).
- No test or manual check may use `~/.arbitron`. Use `t.TempDir()`.
- Run `gofmt` on changed Go files. Run independent checks at the same time in one call; drop none.
- Commit messages end with `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`. Do not push.

## Review Focus

- `retentiondays: 7.5` or `"soon"`: startup fails and names the key; it must not be rounded to 7. (Task 1)
- A very large value such as `99999999`: rejected at startup, not overflowed into a cutoff in the future. (Task 1)
- Read-only files in a workspace (Go module caches): the directory is still removed. (Task 5)
- More directories than SQLite allows bound parameters: the lookup works in chunks and none is misreported as unmatched. (Task 4)
- The clock is set back after the notice: nothing is deleted early. (Task 7)

## File Map

| File | Responsibility |
|---|---|
| `domain/config/config.go`, `adapter/config/loader.go` | the setting |
| `adapter/sqlite/migrations/043_notification_message.{up,down}.sql` | notification `message`, new type |
| `adapter/sqlite/migrations/044_workspace_expiry.{up,down}.sql` | `instances.workspace_expired_at`, notice table |
| `domain/instance/workspace_retention.go` (new) | types and ports for trees, marks, the notice and listed directories |
| `adapter/sqlite/workspace_retention_repo.go` (new) | their SQLite implementation |
| `adapter/filesystem/workspace.go` | list instance directories |
| `domain/engine/workspace_expiry.go` (new) | `Engine.ExpireWorkspace`, the retry guard's error |
| `domain/engine/workspace_sweeper.go` (new) | the sweep |
| `cmd/arbitron/workspace_expiry_wiring.go` (new) | construction and the hourly loop |

---

### Task 1: The `workspace.retentiondays` setting

**Files:**
- Modify: `domain/config/config.go` (`WorkspaceConfig`), `adapter/config/loader.go` (`defaults`, the default YAML text near `grouplaunchmaxbytes`, validation in the load path)
- Test: `adapter/config/loader_test.go`

**Interfaces:**
- Produces: `WorkspaceConfig.RetentionDays int`; `domainconfig.DefaultWorkspaceRetentionDays = 7`; `domainconfig.MaxWorkspaceRetentionDays = 36500`

- [ ] **Step 1: Write the failing test** `TestLoad_WorkspaceRetentionDays`, table-driven through the same loader entry point as `TestLoad_GroupLaunchMaxBytes`:

| YAML value | env `ARBITRON_WORKSPACE_RETENTIONDAYS` | Expect |
|---|---|---|
| absent | unset | 7 |
| `0` | unset | 0 |
| `30` | unset | 30 |
| `30` | `14` | 14 |
| `36500` | unset | 36500 |
| `-1`, `7.5`, `"soon"`, `36501`, `99999999` | unset | error containing `workspace.retentiondays` |
| absent | `7.5` | error containing `workspace.retentiondays` |

- [ ] **Step 2:** Run `go test ./adapter/config -run WorkspaceRetentionDays`. Expected: FAIL, no field `RetentionDays`.
- [ ] **Step 3: Implement.** Check the raw merged koanf value before unmarshalling, because the decoder truncates `7.5` to 7. Accept an integer, an integral float (YAML/JSON decoding) or a base-10 integer string (env). Error text: `workspace.retentiondays must be a whole number of days from 0 to 36500 (0 turns workspace expiry off)`. Add this to the default YAML under `workspace:`:

```yaml
  # retentiondays: 7
  #   Days a failed or cancelled run keeps its workspace after its last change.
  #   0 turns workspace expiry off. The first deletion comes at least 3 days
  #   after a notification saying what will be removed. Needs a restart.
```

- [ ] **Step 4:** Run `go test ./adapter/config ./domain/config`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(config): workspace.retentiondays, default 7`.

### Task 2: Notifications carry a message

**Files:**
- Create: `adapter/sqlite/migrations/043_notification_message.up.sql`, `.down.sql`
- Modify: `domain/notification/notification.go`, `adapter/sqlite/notification_repo.go`, `adapter/apidto/notification.go`, `adapter/apimap/notification.go`, `adapter/notification/teams_payload.go`
- Test: the existing test file beside each; a new `adapter/sqlite/notification_message_migration_test.go`

**Interfaces:**
- Produces: `Notification.Message string`; `notification.TypeWorkspacesExpiring Type = "workspaces_expiring"`; DTO field `Message string` with `json:"message,omitempty"`; `func insertNotification(ctx context.Context, x execer, n *notification.Notification) error` in `adapter/sqlite`, usable with a `*sql.DB` or `*sql.Tx` (reuse an existing exec interface in the package if there is one). `NotificationRepo.Create` calls it.

- [ ] **Step 1: Write the failing tests.**
  - Migration: insert one row of each old type at version 42, migrate up. Every row is unchanged with `message = ''`, both indexes exist, and `workspaces_expiring` is accepted while `nonsense` is refused.
  - Repo: a notification with `Message: "12 workspaces"` and no instance round-trips through `Create` and `List`. One without a message lists `""`. A duplicate ID still returns `ErrAlreadyExists` and leaves the stored message as it was.
  - Scope: `List` with a non-nil `OwnerID` does not return the instance-less notification; with a nil `OwnerID` it does.
  - DTO: an empty message is absent from the JSON, so existing payloads do not change.
  - Teams: for `TypeWorkspacesExpiring`, the card title is `Workspace cleanup`, the body has a TextBlock with the message, there is no `Instance` fact, and there are no actions even with a base URL. The payload for `TypeFailed` is byte-identical to today's.
- [ ] **Step 2:** Run `go test ./adapter/sqlite ./adapter/apimap ./adapter/notification -run 'Notification|Teams'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The up migration follows 039's table rebuild: add `'workspaces_expiring'` to the CHECK and `message TEXT NOT NULL DEFAULT ''`. The down migration rebuilds with 039's CHECK, deletes `workspaces_expiring` rows, and keeps the `message` column.
- [ ] **Step 4:** Run `go test ./adapter/... ./domain/notification`. Expected: PASS. If a wire-contract or golden test lists notification fields, add `message` to it as optional.
- [ ] **Step 5: Commit** `feat(notifications): an optional message, and the workspaces_expiring type`.

### Task 3: The dashboard shows the message

**Files:**
- Modify: `dashboard/src/api/types.ts` (`NotificationItem.message?: string`), `dashboard/src/components/NotificationPopover.tsx`, `NotificationBell.module.css`
- Generated: `adapter/dashboard/dist`
- Test: `dashboard/src/components/NotificationPopover.test.tsx`

**Interfaces:**
- Consumes: the `message` field from Task 2. Instance-less notifications arrive with `instanceId` `00000000-0000-0000-0000-000000000000`.

- [ ] **Step 1: Write the failing tests**, for both the active and the dismissed list:
  - `message: '12 workspaces will be deleted'` with the zero instance id: the text is shown, `00000000` is not, and clicking the row does not call `onItemClick`.
  - A notification with a real instance and no message: short id shown, and a click calls `onItemClick` with that id.
  - An item with no instance still calls `onDismiss` from its dismiss button.
- [ ] **Step 2:** Run `cd dashboard && npx vitest run src/components/NotificationPopover.test.tsx`. Expected: FAIL.
- [ ] **Step 3: Implement.** Move the row that is written out twice into one local `NotificationRow` component. Long messages wrap inside the popover; rows without an instance have no pointer cursor.
- [ ] **Step 4:** Run `npx tsc --noEmit` and `npx vitest run` at the same time. Expected: both PASS. Then run `make ui`; if `npm ci` fails on lock drift, run `npm run build` and copy `dashboard/dist` over `adapter/dashboard/dist` as the `ui` target does.
- [ ] **Step 5: Commit** source and `adapter/dashboard/dist` together: `feat(dashboard): notifications show their message`.

### Task 4: Expiry records in SQLite

**Files:**
- Create: `adapter/sqlite/migrations/044_workspace_expiry.up.sql`, `.down.sql`, `domain/instance/workspace_retention.go`, `adapter/sqlite/workspace_retention_repo.go`
- Modify: `domain/instance/instance.go` (`Instance.WorkspaceExpiredAt *time.Time`), the `instanceColumnsWithLink` constant and `scanInstanceWithLink` in `adapter/sqlite`
- Test: `adapter/sqlite/workspace_retention_repo_test.go`

**Interfaces:**
- Consumes: `insertNotification` (Task 2)
- Produces, in `domain/instance`:

```go
type RunTreeMember struct {
	ID           uuid.UUID
	WorkflowName string
	State        State
	UpdatedAt    time.Time
	ExpiredAt    *time.Time
}

// RunTree lists a root run and everything it spawned, ancestors before
// descendants. Held is true when a group run started by a member is not done,
// or the tree cannot be resolved (missing parent row, link cycle).
type RunTree struct {
	Members []RunTreeMember
	Held    bool
}

type ExpiryNotice struct {
	NoticedAt     time.Time
	RetentionDays int
}

type WorkspaceExpiryMarker interface {
	// MarkWorkspaceExpired writes the mark only if the run is ended, unmarked
	// and unchanged since cutoff. It reports whether it wrote. It does not
	// touch updated_at.
	MarkWorkspaceExpired(ctx context.Context, id uuid.UUID, cutoff, at time.Time) (bool, error)
}

type WorkspaceRetentionRepository interface {
	WorkspaceExpiryMarker
	// KnownWorkspaceIDs splits ids into those with a run row and those only
	// reserved by a group task. An id in neither has no run.
	KnownWorkspaceIDs(ctx context.Context, ids []uuid.UUID) (runs, reserved map[uuid.UUID]bool, err error)
	ListRunTrees(ctx context.Context, ids []uuid.UUID) ([]RunTree, error)
	GetExpiryNotice(ctx context.Context) (*ExpiryNotice, error) // nil when none
	// SaveExpiryNotice stores the notice and the notification in one transaction.
	SaveExpiryNotice(ctx context.Context, n ExpiryNotice, alert *notification.Notification) error
	SetExpiryNoticeDays(ctx context.Context, days int) error
	ClearExpiryNotice(ctx context.Context) error
}
```

  Importing `domain/notification` from `domain/instance` makes no cycle: it depends only on `domain/identity`.
- Produces, in `adapter/sqlite`: `func NewWorkspaceRetentionRepo(db *sql.DB) *WorkspaceRetentionRepo`

- [ ] **Step 1: Write the failing tests.** Name each one `TestWorkspaceRetention…`, so Step 2 selects it.
  - `Get` returns `WorkspaceExpiredAt` nil by default and the stored time after a mark.
  - `MarkWorkspaceExpired` writes for failed, cancelled and completed runs, **including an ended group task** (migration 019's trigger guards only `state`). It returns false and writes nothing for running, waiting, paused and queued runs, for one changed after the cutoff, and for one already marked. `updated_at` is the same before and after.
  - `ListRunTrees`: given only a grandchild's id, returns root, child, sibling and grandchild with every ancestor first. Two ids in one tree return one tree, also when more than 500 ids separate them. `Held` is true for a group run in `running` or `gathering`, false for `done`, and true for a missing parent row and for a two-row link cycle, which must return, not hang.
  - `KnownWorkspaceIDs` with 2,500 ids, 3 of them real runs and 1 reserved by a `pending` group task: exactly those 4 are reported, in the right maps.
  - Notice: nil at first; round-trips; `SetExpiryNoticeDays` keeps `NoticedAt`; clear returns to nil. A second save replaces the first. If inserting the notification fails (a type the CHECK refuses, or an ID that already exists), it returns an error and the stored notice is as it was.
- [ ] **Step 2:** Run `go test ./adapter/sqlite -run 'WorkspaceRetention|WorkspaceExpired'`. Expected: FAIL.
- [ ] **Step 3: Implement.** Up migration:

```sql
ALTER TABLE instances ADD COLUMN workspace_expired_at TEXT;
CREATE TABLE workspace_expiry_notice (
    singleton      INTEGER PRIMARY KEY CHECK (singleton = 1),
    noticed_at     TEXT NOT NULL,
    retention_days INTEGER NOT NULL CHECK (retention_days > 0)
);
```

  The down migration drops only the table. Times are stored with `timeToString` (whole-second UTC text, as `updated_at` is), so the mark's condition is `updated_at <= timeToString(cutoff)`. `SaveExpiryNotice` replaces an existing notice. The database has one connection (`SetMaxOpenConns(1)`): close each result set before the next query, and use only the `tx` inside a transaction, or the call hangs.

  `ListRunTrees` climbs from the given ids to their roots, then descends, with recursive CTEs over `parent_instance_id` in chunks of 500 ids. It must not scan the whole `instances` table: rows hold large JSON values. Bound the walk with a visited set, and merge by root so that ids from different chunks never return one tree twice.
- [ ] **Step 4:** Run `go test ./adapter/sqlite ./domain/instance`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(sqlite): workspace expiry marks, run trees and the expiry notice`.

### Task 5: List workspace directories

**Files:**
- Modify: `domain/instance/workspace_retention.go` (created in Task 4), `domain/engine/ports.go`, `adapter/filesystem/workspace.go`
- Test: `adapter/filesystem/workspace_test.go`

**Interfaces:**
- Produces:

```go
// domain/instance
type WorkspaceDir struct {
	ID      uuid.UUID
	ModTime time.Time
}

// domain/engine
type WorkspaceDir = instance.WorkspaceDir

// WorkspaceInventory lists the directories directly under the instances root
// whose name is a run id. ignored holds every other entry name. A missing
// root is empty, not an error.
type WorkspaceInventory interface {
	ListInstanceDirs(ctx context.Context) (dirs []WorkspaceDir, ignored []string, err error)
}
```

  The struct lives in `domain/instance` because `adapter/filesystem` cannot import `domain/engine`: that package's internal tests import `adapter/filesystem`, so it would be an import cycle. `SnapshotInfo` uses the same alias pattern.

  Keep the port separate from `WorkspaceManager`, so existing fakes do not change.

- [ ] **Step 1: Write the failing tests.** Two run directories are listed with their mod times. A plain file with a run-id name, a symlink with a run-id name pointing at a real directory, a directory named `notes`, and an uppercase or brace-wrapped UUID all go in `ignored` (only the canonical `uuid.String()` form counts). A missing root returns empty. An unreadable root returns an error. Add `TestRemoveInstanceDir_ReadOnlyTree`: a `0500` directory holding a `0400` file is removed.
- [ ] **Step 2:** Run `go test ./adapter/filesystem -run 'ListInstanceDirs|RemoveInstanceDir_ReadOnly'`. Expected: the listing tests FAIL; the read-only test may already pass, since `removeTree` handles it.
- [ ] **Step 3: Implement** `func (w *WorkspaceManagerAdapter) ListInstanceDirs(ctx context.Context) ([]instance.WorkspaceDir, []string, error)`. Put the `engine.WorkspaceInventory` compile-time assertion in the test file, where the package keeps its others.
- [ ] **Step 4:** Run `go test ./adapter/filesystem`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(filesystem): list instance workspace directories`.

### Task 6: Mark under the retry lock, and refuse retry

**Files:**
- Create: `domain/engine/workspace_expiry.go`, `domain/engine/workspace_expiry_test.go`
- Modify: `domain/engine/engine.go` (`retryTransitionLocked`), `domain/instance/instance.go` (sentinel), `adapter/apimap/classify.go`, `adapter/http/instance_handler.go` (`engineErrorSentinels`), `adapter/apidto/instance.go`, `adapter/apimap/instance.go`, `dashboard/src/api/types.ts`
- Test: also the existing retry tests in `adapter/http` and `adapter/mcp`

**Interfaces:**
- Consumes: `instance.WorkspaceExpiryMarker`, `Instance.WorkspaceExpiredAt` (Task 4)
- Produces:
  - `instance.ErrWorkspaceExpired = errors.New("workspace expired; use rerun")`
  - `func (e *Engine) SetWorkspaceExpiry(m instance.WorkspaceExpiryMarker)` (panics on nil and stores under `walkersMu`, like `SetSpawnWaits`)
  - `func (e *Engine) ExpireWorkspace(ctx context.Context, id uuid.UUID, cutoff, at time.Time) (bool, error)`
  - 409 `WORKSPACE_EXPIRED`; `workspaceExpiredAt` (omitempty) on the instance detail DTO

- [ ] **Step 1: Write the failing tests.**
  - `ExpireWorkspace` returns false without calling the marker while any walker is registered for the id. That includes a cancelled run whose walker has not exited, and a predecessor present only in `registrations`. With no marker set it returns an error.
  - `Retry` on a marked run returns `ErrWorkspaceExpired`. Variables, current node, dismissals, state and retry generation are unchanged, and no event is published.
  - `Rerun` on a marked run succeeds with a new id.
  - `TestRetryAndExpireRace`, 200 iterations on a real SQLite repo: `Retry` and `ExpireWorkspace` start together. Every time, exactly one succeeds: either the run was retried and is unmarked, or it is marked and retry returned `ErrWorkspaceExpired`.
  - HTTP and MCP retry return code `WORKSPACE_EXPIRED` with the sentinel's text; HTTP status 409. The detail DTO omits `workspaceExpiredAt` when nil.
- [ ] **Step 2:** Run `go test ./domain/engine ./adapter/apimap ./adapter/http ./adapter/mcp -run 'Expire|Expired'`. Expected: FAIL.
- [ ] **Step 3: Implement.** `ExpireWorkspace` holds `walkersMu` across the registry check and the conditional write, and does nothing else under it. The retry guard goes right after the `StateFailed` check in `retryTransitionLocked`, on the re-read row, before any write.
- [ ] **Step 4:** Run these together: `go test -race ./domain/engine -run 'Expire|Retry'` and `go test ./adapter/apimap ./adapter/http ./adapter/mcp ./adapter/arbcli ./adapter/restclient`, and `cd dashboard && npx tsc --noEmit`. Expected: PASS. If a wire-contract test lists instance fields, add `workspaceExpiredAt` as optional.
- [ ] **Step 5: Commit** `feat(engine): expire a workspace under the retry lock; refuse to retry an expired run`.

### Task 7: The sweeper

**Files:**
- Create: `domain/engine/workspace_sweeper.go`, `domain/engine/workspace_sweeper_test.go`

**Interfaces:**
- Consumes: Tasks 4, 5 and 6
- Produces:

```go
const (
	WorkspaceExpiryNoticeWait = 72 * time.Hour
	UnmatchedWorkspaceGrace   = 24 * time.Hour
)

type WorkspaceSweeperDeps struct {
	RetentionDays int
	Records       instance.WorkspaceRetentionRepository
	Workspaces    WorkspaceManager
	Inventory     WorkspaceInventory
	Expire        func(ctx context.Context, id uuid.UUID, cutoff, at time.Time) (bool, error)
	LiveRuns      func() map[uuid.UUID]bool // walkers and interactive turns
	Hold          queue.Hold                // nil: never held
	Notify        func(*notification.Notification) // after commit; nil: none
	Now           func() time.Time
	Logger        *slog.Logger
}

func NewWorkspaceSweeper(d WorkspaceSweeperDeps) *WorkspaceSweeper // panics on a missing required dep
func (s *WorkspaceSweeper) Sweep(ctx context.Context) error        // joined per-item errors
```

- [ ] **Step 1: Write the failing tests**, with fakes and a fixed clock unless noted. Name each one `TestWorkspaceSweeper…`.
  - **Eligibility:** a failed root changed 7 days ago or earlier is a candidate; 1 second newer is not. A tree is untouched while any member at any depth is running, waiting, paused or queued, was changed recently, or is in `LiveRuns`, and while the tree is `Held`. A leftover completed member with a directory is removed. A run with no directory is never passed to `Expire`.
  - **Notice:** the first sweep with candidates calls neither `Expire` nor `RemoveInstanceDir`, and saves one notice and one notification, which has a new non-zero ID and `CreatedAt`. Sweeps over several weeks with nothing to remove save no notice; the first candidate after them gets a notice and the full 72h. At 71h59m nothing is deleted and nothing is repeated, including from a newly built sweeper on the same records. At 72h it deletes. With the clock set back to before `NoticedAt`, nothing is deleted. A failed `SaveExpiryNotice` deletes nothing, does not call `Notify`, and the next sweep tries again.
  - **Setting changes:** covered 7, now 5: new notice and new wait. Covered 7, now 30: no new notice, covered becomes 30 and `NoticedAt` is kept; then 10 needs a new notice, including when no sweep at 30 found anything to remove. `0`: the notice is cleared and nothing else is called.
  - **Order and races:** `Expire` is called ancestors first, and always before that run's `RemoveInstanceDir`. If `Expire` returns false for a run, or an error, no later member of that tree is marked and other trees continue. A member with no directory that is retried after the trees were first loaded keeps its whole tree: nothing in it is marked or removed.
  - **Crash recovery:** a member already marked with a directory left is removed without calling `Expire` again, but not while it is in `LiveRuns`.
  - **Errors:** a failed removal is returned, the rest continue, and the next sweep retries it. A failed inventory, id or tree lookup deletes nothing.
  - **Hold:** held at the start: nothing is called. Raised partway: no further run is marked or removed.
  - **Unmatched:** an id with no run and older than 24h is logged with count and size, never removed, and logged again only when the count or size changes. Younger or reserved ids are not reported. With an empty database over 5 directories, nothing is removed and no notice is saved.
  - **Cancellation:** a cancelled context stops before the next run.
- [ ] **Step 2:** Run `go test ./domain/engine -run WorkspaceSweeper`. Expected: FAIL.
- [ ] **Step 3: Implement `Sweep`** in this order, which the tests do not fully fix:
  1. Days is `0`: clear the notice and return.
  2. Hold raised: return.
  3. List directories. Log each ignored name once per process.
  4. Split ids with `KnownWorkspaceIDs`. Report the unmatched.
  5. Load trees for ids with a run. `cutoff = now - days × 24h`. Collect eligible trees, and marked members that still have a directory.
  6. Load the notice. If there is one and days is above its covered days, call `SetExpiryNoticeDays`, even when nothing was collected: raising the limit usually leaves nothing to collect, and a later cut must still need a new notice. Then, if nothing was collected, return.
  7. If there is no notice, or days is below the covered days: measure sizes, save the notice and notification, call `Notify`, return.
  8. Return if `now < NoticedAt + 72h`.
  9. Remove the marked leftovers, checking the context, the hold and a fresh `LiveRuns` before each. Then for each eligible tree: load it again with `ListRunTrees` and skip it unless it is still eligible, because earlier deletions may have taken minutes and a member with no directory is never marked, so a retry of it is not refused. For each member with a directory, ancestors first: check the context, the hold and a fresh `LiveRuns`, call `Expire`, then `RemoveInstanceDir`. Log run id, bytes and age for each, and a total if any were removed.

  A directory whose size can't be read counts in the total number and is logged; it does not block the notice.

  The notification has `ID: uuid.New()` (a repeated ID is refused as `ErrAlreadyExists`, which would block every later notice), `CreatedAt: now` (Teams shows it), `Type: TypeWorkspacesExpiring`, `WorkflowName: "Workspace cleanup"`, no instance, and this message (use the singular for 1; sizes in GB, or MB below 1 GB):

```
12 workspaces of ended runs (3.4 GB) will be deleted from 2026-12-27 14:00 UTC. Oldest: ARB-fix, run 9688c246, last changed 2026-11-02. A workspace is deleted 7 days after its run last changed. Set workspace.retentiondays to change this; 0 turns it off.
```

- [ ] **Step 4:** Run `go test -race ./domain/engine -run WorkspaceSweeper`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(engine): sweep expired workspaces after a notice`.

### Task 8: Wire it into the server

**Files:**
- Create: `cmd/arbitron/workspace_expiry_wiring.go`, `cmd/arbitron/workspace_expiry_wiring_test.go`
- Modify: `cmd/arbitron/main.go` (`domainStack` fields; construct after the hold reporter, reusing `eng.Walkers` and `activeTurns.ActiveTurns`; opt out beside line 2001's `disableAutomaticDiscovery()`), `cmd/arbitron/model_dependencies.go` (`startRuntime`)

**Interfaces:**
- Consumes: `NewWorkspaceSweeper`, `Engine.SetWorkspaceExpiry`, `Engine.ExpireWorkspace`, `NewWorkspaceRetentionRepo`
- Produces: `var workspaceSweepInterval = time.Hour`; `func sweepWorkspaces(ctx context.Context, s interface{ Sweep(context.Context) error }, interval time.Duration, log *slog.Logger)` (one pass at once, then on the ticker); `func (ds *domainStack) disableWorkspaceExpiry()`; a `domainStack` field of that one-method interface type holding the sweeper, so a test can replace it before `Start`

- [ ] **Step 1: Write the failing tests**, on a real stack with temporary database and workspace folders. Name each one `TestWorkspaceExpiry…`:
  - A failed run with files, last changed 8 days ago: the first pass leaves the files and creates one `workspaces_expiring` notification. After setting the stored `noticed_at` back 4 days and restarting the stack, the directory is gone, `workspaceExpiredAt` is set, and `Retry` returns `ErrWorkspaceExpired`.
  - The same with `retentiondays: 0`: the directory stays.
  - After `disableWorkspaceExpiry()`: no pass runs. A stack started with `startMCPStack` runs none either.
  - `Start` returns while a sweep is blocked. `Close` during a sweep joins it before the database closes.
  - `sweepWorkspaces` logs an error from one pass and runs the next.
- [ ] **Step 2:** Run `go test ./cmd/arbitron -run WorkspaceExpiry`. Expected: FAIL.
- [ ] **Step 3: Implement.** Start the loop with `ds.recoveryWG.Go` beside the other sweeps, after recovery. `LiveRuns` is the union of `eng.Walkers()` and `activeTurns.ActiveTurns()`; `Now` is `time.Now`. `Notify` calls `externalNotifier.Notify` directly on the sweep goroutine and logs an error; Teams delivery is already asynchronous. Do not use `ds.background`: `Close` waits for it before it joins `recoveryWG`, so a sweep still running could add to it during or after that wait. Call `SetWorkspaceExpiry` before serving.
- [ ] **Step 4:** Run `go test -race ./cmd/arbitron -run 'WorkspaceExpiry|MaintenanceHold|OwnerLock'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(server): run the workspace sweep hourly`.

### Task 9: Documentation and the full gate

**Files:**
- Create: `docs/decisions/0186-workspace-expiry-is-on-by-default.md` (0185 is taken on `origin/main`; use the next free number if 0186 is too)
- Modify: `docs/decisions/0048-failed-workspaces-expire-by-server-setting.md` (status: superseded, with a link), `README.md`, `docs/install/README.md`, `docs/install/upgrading.md`, `docs/reference/mcp-response-changes.md` (outside the generated block), `docs/ideas/disk-hygiene.md`

- [ ] **Step 1: Write the docs.** The install guide covers the setting, the 7-day default, the notice and 3-day wait, `WORKSPACE_EXPIRED`, and that unmatched directories are only logged. `upgrading.md` says that upgrading an existing host starts the notice. The MCP reference covers `workspaceExpiredAt`, the notification `message` and `WORKSPACE_EXPIRED`. The decision record says: on by default, replaces 0048, unmatched directories are never deleted, and the owner chose to build it on this branch, not through an ARB run. The idea doc notes that §3a items 1 and 4 are done here and that item 4 reports only.
- [ ] **Step 2: Run the full gate** as concurrent groups in one call, each writing its own log and exit status: `make test`; `cd dashboard && npx tsc --noEmit && npx vitest run`; `go vet ./...` with `gofmt -l` on changed files. Then run the rest of `make test-gate` that this machine supports. Expected: all PASS. Compare any failure with the same test on `main` before calling it pre-existing, and report anything that could not run.
- [ ] **Step 3: Check the branch.** `git diff origin/main...HEAD --stat` shows only files this plan names, plus this plan, its spec and generated dashboard assets.
- [ ] **Step 4: Commit** `docs: workspace expiry (replaces decision 0048)`.
