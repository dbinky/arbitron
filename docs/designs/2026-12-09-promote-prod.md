# promote-prod.sh: the first version

Status: draft for cross-family review (2026-12-09). Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §9b, §11, §13. Decisions: [0001](../decisions/0001-server-maintenance-hold.md), [0029](../decisions/0029-hold-fence-by-bearer-token.md), [0030](../decisions/0030-drain-quiet-means-no-walkers-and-10s.md), [0041](../decisions/0041-promotion-uses-exact-scope-operations.md), [0042](../decisions/0042-promotion-controls-the-server-through-systemd.md), [0043](../decisions/0043-promotion-refuses-changes-it-cannot-undo.md).

## Why

Design §9b specifies promotion to prod as a script, `scripts/ops/promote-prod.sh`,
tested with bats, with a dry run against dev that stops before the swap
(§13, Phase 0). This note fixes what the first version does, what it leaves
for later, and how it is tested, so it can be built by hand under the
bootstrap rule and reviewed by another model family.

## Scope

The first version promotes a **build with no workflow or library change
set**. That is what the first promotion is (§9b step 8: "The first promotion
carries no change set: it only installs the build that brings the hold and
its write fence"). It covers §9b steps 1 to 7 and 9 to 11.

A change set is refused, naming the reason, until two things exist: the
exact-scope operations of the follow-up hold slice (0041), and the change-set
apply, verify and rollback of §9b, which a later version adds and tests
against dev. Decision 0043's refusals belong to that later version.

Out of scope: building the binary (dev's CI artifact is the candidate);
deciding to promote (the owner approves a named build); the remote-runner
lease check of §9b step 4, which is added when remote runners ship.

## Commands

```
promote-prod.sh preflight --build <dir>            checks only; changes nothing
promote-prod.sh run --build <dir> --approve <sha256>
promote-prod.sh dry-run --build <dir>              against dev; stops before the swap
promote-prod.sh watch --promotion <dir>            §9b step 11, re-runnable
```

`<dir>` is a staged dev build, `~/.arbitron-dev/builds/<sha>/`: the
`arbitron` binary, `BUILD.json` and its `canary/` results. `--approve` is the
SHA-256 of that `arbitron` binary, which the owner approves. `run` refuses
unless it matches the file byte for byte. The orchestrator starts `run` as a
transient system unit (`systemd-run --unit=arbitron-promote …`), so it
survives the session that started it. The script refuses to run outside such
a unit unless `--foreground` is given (tests and the dry run).

Every run writes `~/.arbitron/promotions/<UTC stamp>/`: `manifest.json` (the
instances it saw and paused, with their prior states), `log` (every step,
timestamped), the backup, and `result.json`. Nothing in it is published.

## Steps

The numbers are §9b's.

1. **Preconditions.**
   - The build's `BUILD.json` names a commit on `main`. Its `canary/` holds
     a passing result dated at least one canary cycle (six hours) after
     dev's `deployed.log` line for that build. A result from the post-deploy
     run alone is not enough.
   - `--approve` matches the binary's SHA-256.
   - Neither `~/.arbitron/maintenance` nor a running `arbitron-promote` unit
     exists, other than this one.
   - **Exclusive use (0042).** `systemctl show arbitron` gives a loaded,
     active unit with one `MainPID`. No other systemd unit's `ExecStart`
     runs an `arbitron` binary. Under `/proc`, no process other than
     `MainPID` and its descendants has the database file, its `-wal` or
     `-shm`, or any path under the workspace root open (fds and cwd). A
     failed check stops the script before step 2, changing nothing.
   - Prod's `config.yaml` sets `queue.holdflagpath` to
     `~/.arbitron/maintenance`. If it does not, `preflight` reports it and
     `run` stops: setting it is a config change for the owner's approval,
     made once, before the first promotion (see "Open points").
2. **Hold.** Write `~/.arbitron/maintenance` as JSON: `by`, `reason`,
   `started_at`, `build`. This is atomic: write a temporary file, then
   rename it. On the first promotion the running build predates the hold
   (§9b), so the `GET /system/hold` route is absent. The script records
   `first_promotion: true` and uses the reduced drain below.
3. **Pause.** List every non-terminal instance (`GET /api/v1/instances`,
   paged to the end) into the manifest with its state. Pause each `running`
   one (`POST /instances/{id}/pause`). After each pause, re-read every
   instance and record the prior state of any whose state changed (a
   cascade). Then sweep every five seconds: pause anything newly `running`,
   recorded the same way.
4. **Drain.** All of these must hold on two consecutive sweeps:
   - `GET /system/hold` answers `held: true`, no walkers and no turns. On a
     first promotion this signal is absent: the script waits for
     `quiet_seconds`-equivalent settle instead, meaning no instance or
     node-execution row changes for 60 seconds, read from the database
     read-only;
   - every manifest instance that was `running` is `paused`;
   - no node execution is `running` (a read-only query of the database);
   - `MainPID` has no child processes.

   A timeout (default 30 minutes) stops the script with everything paused
   and the flag in place, and reports which signals failed. The owner
   decides.
5. **Backup.** An online `sqlite3 .backup` of the database into the
   promotion directory, then `PRAGMA integrity_check` (`ok`) and a row count
   of `instances` on the copy, which must equal the live count read in the
   same sweep. Copy the running binary to `arbitron.prev-<stamp>`.
6. **Swap.** Repeat the exclusive-use check, then `sudo systemctl stop
   arbitron`, install the new binary (copy to a temporary name, then
   rename), `sudo systemctl start arbitron`, and wait for
   `GET /api/v1/health` (default 120 seconds).
7. **Post-swap checks.**
   - `/health` reports the approved build's version.
   - `GET /system/hold` answers `held: true`, which proves the new build
     honours the flag.
   - No instance is `running`, and none left `paused` or `queued` since
     step 4.
   - Workflows, profiles and instances list without error.
8. **Change set.** None in this version.
9. **Rollback.** Any failure in steps 6 or 7 rolls back:
   - stop the unit and restore `arbitron.prev-<stamp>`;
   - restore the database backup only if the new build's migration version
     differs from the backup's;
   - start the unit with the flag in place;
   - on a first promotion the old build ignores the flag, so re-run the
     step-3 sweep against it until step 10;
   - continue at step 10, and report.
10. **Resume and clear.** Resume each instance the script paused, children
    before their `wait_for_child` parents. Then check that each one reached
    its prior state or a state reachable from it. List any parent whose
    child became terminal during the pause. Remove the flag last, and write
    `result.json`.
11. **Watch.** `watch` follows each resumed instance to its next node
    boundary or terminal state, and reports any duplicate chain: two
    running executions of the same node of one instance. It never stops on
    its own deadline, and each hour it lists what is still unaccounted for.

Any interruption before step 10 (a signal, a crash, a lost session) leaves
the flag in place and the instances paused. Running the script again reads
the manifest and offers only `resume`, the cleanup subcommand that does step
10 from the manifest.

## The dry run (dev)

`dry-run` runs steps 1 to 5 against dev and stops before step 6. It then
resumes, clears the hold and reports. What differs from prod:

- **Hold.** `arbdev.sh maintenance on`, which stops the pull and canary
  timers and takes dev's lock, plus the server flag in dev's home.
- **Exclusive use.** The service manager is Docker, not systemd: the dev
  container is running and is the only process with dev's database or
  workspaces open. This is checked from the host's `/proc`, as on prod. It
  proves the same thing, through the manager dev actually uses.
- **API.** `:9090`, the dev token.
- **Release.** `arbdev.sh maintenance off`, after the resume.

The dry run needs dev's config to set `queue.holdflagpath`. Setting it is a
change to dev only, made by `arbdev.sh` (see "Open points").

## How it is tested

The script is bash, `set -euo pipefail`, shellcheck-clean. Every outside
effect goes through one function, and each can be replaced in tests:

| Effect | Function | Test double |
|---|---|---|
| API calls | `api` (curl against `PROMOTE_API`) | a stub `curl` on `PATH` that answers from a scripted state file |
| systemd | `svc` (`sudo systemctl`) | a stub that records calls and edits the fake state |
| processes and open files | reads `PROMOTE_PROC` (default `/proc`) | a fake `/proc` tree of symlinks |
| database reads | `db_ro` (`sqlite3 -readonly`) | a real temporary SQLite file |
| clock and sleep | `now`, `nap` | a counter |

Each step has bats cases for its happy path, each refusal, and each
failure in the middle. At least these:

- an unapproved or mismatched build;
- a canary that is too new;
- a second `arbitron` process holding the database;
- an instance that reaches `running` during the sweep, and is paused and
  recorded;
- a cascade recorded with its prior state;
- a drain timeout that leaves everything paused and the flag present;
- a backup whose integrity check fails;
- a health timeout that rolls back;
- a post-swap `held: false` that rolls back;
- the resume order, children before parents;
- an interrupted run, re-entered with `resume`;
- a change set given, refused;
- the dry run stopping before any `systemctl`.

Each guard is mutation-checked: break it, and see a test fail. The dry run
against dev is then run for real, and its report goes into the books.

## Open points

1. **Setting `queue.holdflagpath` on prod.** The first promotion's new build
   honours the hold only if prod's config names the flag. Editing
   `config.yaml` on prod is a prod change outside a binary swap. The
   proposal is that `preflight` prints the one-line config change, the owner
   approves it together with the first build, and `run` applies it during the
   step-6 stop, with the old file kept beside it. The old build ignores the
   key, so it is safe across a rollback. This needs the owner's approval, as
   any prod change does.
2. **Setting it on dev.** The proposal is that `arbdev.sh init` and `deploy`
   ensure the key in dev's config. That is a script change for an ARB-fix
   run, or a one-time edit of dev's config, which is not prod.
3. **The settle signal on a first promotion** reads the database read-only
   for its last change time, as the S2 report's activity clock does. It
   cannot see in-process provider calls, so the first promotion's report
   says the walker signal was unavailable, as §9b requires.
