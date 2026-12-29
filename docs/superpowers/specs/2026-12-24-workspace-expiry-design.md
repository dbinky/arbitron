# Workspace expiry: design

**Status:** approved by the owner, 2026-12-24
**Date:** 2026-12-24
**Source:** `docs/ideas/disk-hygiene.md`, §3a items 1 and 4. First of four projects (see "What comes after").

Marks used below: **[owner]** was decided by the owner in conversation. **[call]** is the author's proposal, open to correction.

## Why

The production host went read-only after its disk filled with old run state, more than 200 GB of it. Recovery took hours, and in-flight runs were restored by hand. Completed runs already remove their workspaces. Failed and cancelled runs keep theirs forever, and nothing expires them. On 2026-12-23, 32 of the 44 workspaces on the host belonged to failed or cancelled runs.

Success: an unattended Arbitron host no longer accumulates the workspaces of dead runs, on any install, without anyone setting it up. Nobody loses a workspace without first having been told.

## Goals

- Remove the workspaces of ended runs after a time limit. On by default. **[owner]**
- Tell the operator what will go before the first deletion. **[owner]**
- Refuse to retry a run whose workspace has expired, with a clear message. **[owner]**
- Report workspace directories that belong to no run, without deleting them. **[owner]**

## Non-goals

- State outside the instance workspace: ARB clones, evidence, `/tmp`, containers, shared caches.
- A free-space check, per-workflow limits, a dashboard disk view, runner hosts.
- Deleting database rows. Runs, traces and audit records stay.
- Expiring paused runs. **[owner]**
- Deleting directories that match no run. **[owner]**

## Anti-goals

- Deleting a directory that a live run, walker, interactive turn or group gather may still use.
- Resuming a run in an empty or half-deleted workspace.
- Deleting a pile of old workspaces minutes after an upgrade, or after the setting changes.
- Deleting any directory not on record, in this server's database, as the workspace of an ended run.

## Approaches

| | Trade-off |
|---|---|
| **A. Mark the run expired, then delete. Picked [owner].** | Needs a migration and one more field. Safe against a racing retry and against a crash halfway through a delete. |
| B. Treat a missing directory as expired. | Smallest change, but a run that failed before its workspace existed looks expired, and nothing records when or why a workspace went. |
| C. One general cleanup system for workspaces and registered outside paths. | Less rework later, but delays the crash fix, and needs rules for which paths a workflow may name for deletion. A leaves room for it. |

## Behaviour

### Setting

`workspace.retentionDays` in the server config (`workspace.retentiondays` in the loader's key style, with the usual `ARBITRON_` environment override). Default **7**. **[owner]** `0` turns off expiry: nothing is marked or deleted and no notice is given. A negative or non-integer value fails startup. It is read at startup, so a change needs a restart. **[call]**

### Which workspaces expire

Expiry works on a whole run tree: a root run and everything it spawned, at any depth, including group tasks. A tree is eligible when every run in it has ended and none has changed for the retention period. **[call]** This keeps the agreed rule that a child's workspace stays while any run above it is active **[owner]**, and extends it two ways:

- A failed parent that can still be retried does not lose its children's files first.
- A run still active or paused below an ended parent holds the tree, as the group pruner already does for group tasks.

"Changed" is the run's `updated_at`. `completed_at` can't be used: cancellation never sets it, and a run that was retried and then cancelled may carry an old one.

Any ended state counts. A completed run normally has no directory left, but one whose removal failed, or a group task retained because its gather wasn't applied, is cleaned up here too. **[call]**

A tree is also held while any of these is true:

- a walker or interactive turn is still registered for a run in it (cancellation writes the state before the walker has exited);
- a group run in it is not done.

If any of these can't be determined, because of a read error for example, the tree is skipped until the next sweep.

### Marking, then deleting

1. Take the lock that retry uses (`walkersMu`) once for the tree. In one transaction, read the tree again, check that every run in it is ended and unchanged and has no walker or interactive turn, and write `workspace_expired_at` on every run that lacks it, with or without a directory. Each write is conditional on those facts still holding; if any run fails, none is marked. It does not touch `updated_at`.
2. Release the lock, then delete the directories, ancestors first. Deletion never happens under the lock, because a large tree takes time to remove. The hold is checked before each one.
3. A run that is marked but still has a directory is finished by the next sweep. This covers a crash, a raised hold or a failed delete.

Retry reads only the mark on its own run, so the whole tree is marked together: a retry of any member either happens before the commit, and nothing is marked, or is refused. A failed run without a directory is therefore refused too once its tree expires; Rerun still works. A tree with no workspace directory at all is never looked at, so its runs stay retryable. **[call]**

While the sweep is marking or deleting, the maintenance hold report is not quiet.

### Retry and rerun

- Retrying a marked run is refused inside retry's existing locked section, before any variable edit or other write, with a new error: "workspace expired; use rerun". REST returns 409 with code `WORKSPACE_EXPIRED`. MCP and `arb` carry the same code.
- Rerun is unchanged. It makes a new run with its own workspace.
- The mark is permanent. Raising the limit or turning expiry off later does not bring a workspace back.
- The run's details in REST and MCP gain an optional `workspaceExpiredAt`.

### Directories with no run

A directory directly under `<workspace.path>/instances/` is unmatched when its name is a valid run id, no run has that id, no group run's task list reserves that id, and it is at least 24 hours old by modification time. Group tasks need the third condition because their directories are made before their run rows; the group pruner owns those.

The sweep only reports these: one log line with their count and total size, when either has changed since the last report. **[owner]** It never deletes them. Two servers that share a workspace folder but not a database, or one server started on a new or restored database, would see live workspaces as unmatched. They are also rare, since Arbitron never deletes run records: on the owner's Mac on 2026-12-24, 1 of 187 directories. If the run records can't be read, nothing is reported as unmatched.

### Notice before the first deletion

The first sweep that finds something to remove deletes and marks nothing. **[owner]** It raises one notification: how many workspaces would go, their total size, the oldest run, the setting's name, and the date deletion starts. Deletion starts **3 days** later. **[owner]**

- Sweeps that find nothing to remove do not start the clock, so an install with nothing to clean at first still gets its notice before its first deletion. **[call]**
- The notice is stored in the database with the `retentionDays` it covered. A restart neither resets the wait nor repeats the notice.
- A new notice and a new 3-day wait are required when the limit becomes shorter than the one last covered, or when expiry is turned on again after `0`. **[call]** A sweep that runs with `0` therefore clears the stored notice. A longer limit needs no new notice.
- The notice and the notification are saved together. If that fails, nothing counts as reported and the next sweep tries again.
- After the notice, later expiries happen without a notification each time. They are logged.

**The notification itself.** Notifications today have a type, an instance and a workflow name, and no text. They gain an optional message, carried through storage, REST, MCP, the dashboard's notification list and the Teams card. **[call]** Existing types leave it empty and look as they do now. This one has no instance, so clicking it in the dashboard must not try to open a run, and the Teams card must not link to one. Admins see it, and it goes to Teams where that is set up.

### Schedule

The sweep runs shortly after startup recovery has finished, then hourly. **[call]** It runs in the background, never delays startup, and joins the recovery workers' bounded shutdown wait. One sweep runs at a time. It is skipped while the maintenance hold is raised, so a promotion or backup sees a still disk. **[call]** An error on one tree or directory is logged and the rest continue. `arbitron mcp` over stdio runs no sweep, as with model discovery. **[call]**

Each deletion logs the run id, bytes and age. A sweep that removed anything logs a total.

## Constraints

- Hexagonal layering: the sweep's logic lives in `domain/engine`. Directory listing is a new method or small port beside `WorkspaceManager`, implemented in `adapter/filesystem`. `cmd/arbitron` wires it.
- The sweep is a system action. It does not go through a user's authorization, and no API triggers it.
- `sqlc generate` must not be run across the tree; it damages the hand-curated generated code. Generate, then keep only the intended query changes, or hand-write the query.
- Migrations are forward-only for added columns. The new notification type needs the notifications table's CHECK rebuilt, as in migration 039; the message column can be added in the same rebuild.
- Dashboard changes need focused Vitest coverage, and `make ui` so the embedded build matches.
- Strict TDD. Tests run in independent parallel parts where possible, with no check dropped.

## Tests that matter most

- A retry and a sweep racing on the same run: exactly one wins, and the loser changes nothing. Run with `-race`.
- A crash between marking and deleting: the next sweep finishes, and retry is refused throughout.
- A tree with one paused, waiting, queued or running member at any depth is untouched.
- A cancelled run whose walker has not exited is untouched.
- First sweep with something to remove: nothing is deleted. Restart on day 2: still nothing, no second notification. After day 3: deleted.
- An install with nothing to remove for weeks still gets its notice and 3 days before its first deletion.
- Limit shortened, or `0` and then on again: a new notice and a new wait.
- The notification shows its text in the dashboard and Teams, and clicking it opens no run.
- A directory with no run is never deleted, including on a new, empty database over a full workspace folder.
- A reserved, never-started group task directory is not reported as unmatched.
- A run that failed before its workspace existed, in a tree with no workspace directory, can still be retried after 7 days.
- A retry of another run in the tree, before and after the mark: the tree is all marked or not at all.
- `retentionDays: 0` deletes nothing.

## Documentation

- `README.md` and the install guide: the setting, the default, the 3-day notice.
- The MCP response-changes reference: the new run field, notification message and error code.
- A new decision record that replaces 0048 (off by default) with this one, recording that the owner chose to build it on this branch, not through an ARB run.
- `docs/ideas/disk-hygiene.md`: a note that §3a items 1 and 4 are designed here, and that item 4 reports instead of deleting.

## Left to the builder

Names of types and columns, how the tree query is written, batch sizes, the exact startup delay, and log wording.

## What comes after

Separate designs, in this order:

1. ARB clone sweep and the gate reaper timer (0049: evidence is kept).
2. Free-space check before a run starts.
3. Registered run artifacts, and disk visibility in the dashboard.
