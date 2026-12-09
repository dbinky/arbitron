# promote-prod.sh: the first version

Status: draft, revised after Astra round 1 (2026-12-09). Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §9a, §9b, §11, §13. Decisions: [0001](../decisions/0001-server-maintenance-hold.md), [0029](../decisions/0029-hold-fence-by-bearer-token.md), [0030](../decisions/0030-drain-quiet-means-no-walkers-and-10s.md), [0041](../decisions/0041-promotion-uses-exact-scope-operations.md), [0042](../decisions/0042-promotion-controls-the-server-through-systemd.md), [0043](../decisions/0043-promotion-refuses-changes-it-cannot-undo.md).

## Why

Design §9b specifies promotion to prod as a script, `scripts/ops/promote-prod.sh`,
tested with bats, with a dry run against dev that stops before the swap
(§13, Phase 0). This note fixes what the first version does, what it leaves
for later, and how it is tested, so it can be built by hand under the
bootstrap rule and reviewed by another model family.

## What prod already has

Prod runs a build of `main` that includes the queue hold (HOLD-S1) and the
engine hold with its report (HOLD-S2). `GET /api/v1/system/hold` answers
there with walkers, turns and quiet, but `configured: false`: prod's config
does not name a flag file, so nothing on prod honours the flag yet. The write
fence (HOLD-S3) is not merged.

So the first promotion is not the "pre-hold" case §9b describes. The drain
signals are all available. Only the hold itself is missing until the new
process starts with the flag path configured. Until then, the pause sweep
is the only fence, as §9b says for a first promotion.

## Scope

The first version promotes a **build with no workflow or library change
set**. It covers §9b steps 1 to 7 and 9 to 11. A change set is refused,
naming the reason. Applying one needs the exact-scope operations (0041) and
the change-set apply, verify and rollback of §9b. A later version adds
those, with 0043's refusals, and rehearses them on dev.

Out of scope:

- building the binary (dev's CI artifact is the candidate);
- the owner's decision to promote (the owner approves one named artifact);
- the remote-runner lease check of §9b step 4, added when remote runners
  ship.

**Order.** Decision 0041 says its slice lands before `promote-prod.sh`, and
§13 places a change-set rehearsal on dev before first prod use. This version
proposes a first promotion with no change set before either. That is the
owner's call (see "Open points"). Until the owner answers, the first prod
use waits for the documented order.

**Hard dependency.** The first promotion installs a build that contains
HOLD-S3. The note's post-swap checks require that build to have passed
the S3 fence and held-start checks on dev, through the dry run. So nothing
promotes before HOLD-S3 merges.

## Commands

```
promote-prod.sh preflight --artifact <dir>
promote-prod.sh run       --artifact <dir> --approve <sha256> [--foreground]
promote-prod.sh dry-run   --artifact <dir>
promote-prod.sh recover   --promotion <dir>
promote-prod.sh watch     --promotion <dir>
```

- **`<dir>`** is dev's staged build, `~/.arbitron-dev/builds/<sha>/`.
- **`--approve`** is the SHA-256 of that build's `arbitron` binary, which
  the owner approved.
- **`run`** refuses to start outside a transient system unit
  (`systemd-run --unit=arbitron-promote …`), unless `--foreground` is given
  (tests only).
- **`recover`** is the only way back into an interrupted promotion (see
  "Interruption").

Each promotion writes `~/.arbitron/promotions/<id>/`, where `<id>` is a UTC
stamp plus a random suffix. It holds:

- `state.json`: the phase, the identities, the per-instance intents, and
  the cutoff;
- `manifest.json`;
- `log`;
- the backup;
- `result.json`.

`state.json` is written, then synced and renamed, **before** each operation
it describes. Nothing in the directory is published. Only a redacted summary
of a dry run or a promotion enters the books.

## Identities the script binds to

- **The artifact.** The `arbitron` binary's SHA-256 equals `--approve` and
  the digest in the artifact's `SHA256SUMS` and `BUILD.json`. Before the
  final rename into place, the installed copy is hashed again.
- **The canary evidence.** Two distinct passing canary reports for the same
  activation of this artifact on dev:
  - the post-deploy run;
  - a later run started by the scheduled canary timer.

  Both reports' `sha` and `build` fields must match `builds/active.json`
  for that activation and the artifact's `BUILD.json`. Elapsed time alone
  never counts as a cycle.
- **The dry run.** A passing `dry-run` of this same artifact digest on dev,
  newer than the activation. It proves that this build:
  - starts held with the flag present;
  - answers `held: true` and `configured: true`;
  - refuses a fenced write;
  - leaves a trigger queued under the hold;
  - lets that trigger run after release.
- **The hold flag.** The absolute path the serving unit resolves. That is
  `ARBITRON_QUEUE_HOLDFLAGPATH` in the unit's environment and environment
  file if set, else `queue.holdflagpath` in the config the unit's
  `ExecStart` names. A literal `~` is refused, because the adapter does not
  expand it. The flag the script writes carries the promotion id, and the
  script removes only a flag whose id is its own.

## Exclusive use (0042)

`/proc` can show present use but cannot prevent a later launch. So the check
is made at every point where a second writer would do harm, and a residual
risk is named.

- **The launch path.** `systemctl show arbitron` must give a loaded unit
  whose `ExecStart` runs the expected binary path with the expected config.
  No other system or user unit may name that binary, its config, its
  database or its workspace root, and no unit may use a wrapper that does.
  A unit the script cannot read is a failure.
- **The holders.** Every process the script can read is scanned for the
  database file, its `-wal` and `-shm`, and the workspace root. The scan
  matches by device and inode, not by path, so bind mounts count. It covers
  open file descriptors, the working directory, the root and file-backed
  mappings. At each check, while the unit is running, the only holder may
  be `MainPID`, with no children. While it is stopped, there may be none. A
  process entry the script cannot read (other than a kernel thread) fails
  the check.
- **When.** Before the hold, right before the stop, right after the stop
  (zero holders), before the backup, and before any rollback restore (zero
  holders).
- **Residual.** A process started by hand between two checks is not
  prevented. The report names it as the remaining risk 0042 accepts.

## Steps

The numbers are §9b's.

1. **Preconditions.**
   - The bindings above hold.
   - No flag exists.
   - No other `arbitron-promote` unit is active.
   - The exclusive-use check passes.
   - The hold flag path is configured and resolves (see "Open points"). If
     it does not, `run` stops before step 2 and changes nothing.
2. **Hold.** Write the flag atomically (temp, sync, rename) with `by`,
   `reason`, `started_at`, `build` and `promotion_id`, and no `token_id`.
   Under HOLD-S3, a flag with no token denies every writer, which is right
   for an empty change set, and a test pins it. On the running build the
   flag is not configured, so `GET /system/hold` keeps answering
   `held: false`. The script records that this promotion relies on the
   sweep.
3. **Pause.**
   - **Manifest.** List every non-terminal instance (paged to the end) into
     the manifest, with its state, its `paused_by_instance_id` and its
     parent. A run already `paused` by someone else is recorded as such and
     is never resumed by the script.
   - **Direct pauses.** For each `running` or `waiting` root of the spawn
     tree, write the intent, then `POST /instances/{id}/pause`. Record the
     answer.
   - **Ownership.** After each pause, re-read the instance and its
     descendants. A pause the script owns is one it made directly and that
     the server accepted, plus every descendant whose `paused_by_instance_id`
     names an owned pause. A state change with no such marker (a timer, a
     webhook) is recorded as observed, not owned.
   - **Sweep.** Every five seconds, pause anything newly `running` or
     `waiting`, the same way.
4. **Drain.** All of these must hold on two consecutive sweeps, at least ten
   seconds apart:
   - `GET /system/hold` answers as an admin with a well-formed report:
     `walkers: []`, `turns: []` and `quiet: true`. A refused request, a
     malformed body, a wrong URL or a missing route stops the promotion.
   - Every owned pause is `paused`.
   - No node execution or instance row changed since the previous sweep,
     read read-only from the database.
   - `MainPID` has no children.

   The walker report covers in-process calls (an HTTP model call runs inside
   a registered walker), so no signal is marked unavailable. A timeout
   (default 30 minutes) stops the script in phase `drain_failed`: everything
   stays paused, the flag stays in place, and a report goes to the owner.
5. **Stop, then back up.** First repeat one clean drain sweep and the
   exclusive-use check, then:
   1. `sudo systemctl stop arbitron`, and confirm zero holders;
   2. copy the database, `-wal` and `-shm` with the unit stopped;
   3. run `PRAGMA integrity_check` on the copy;
   4. record the backup's `schema_migrations` set, a digest of the mutable
      tables (instances, node executions, webhook receipts, queue) and its
      row counts.

   This is the rollback snapshot, taken at a verified stopped boundary.
   Then copy the old binary to `arbitron.prev-<id>`.
6. **Swap.** Install the new binary (copy, hash, rename), then
   `sudo systemctl start arbitron` with the flag in place, and wait for
   `/api/v1/health` (default 120 seconds).
7. **Post-swap checks.** Every one must pass, or the promotion rolls back:
   - `/proc/<MainPID>/exe` hashes to the approved digest.
   - `/health` reports the artifact's version.
   - `GET /system/hold` reports `held: true`, `configured: true`, no walkers
     and no turns.
   - The `schema_migrations` set equals the one dev recorded after
     activating this artifact.
   - No node execution and no instance change has appeared since the backup
     digest, so nothing ran, however briefly.
   - Workflows, profiles and instances list without error.
8. **Change set.** None in this version.
9. **Rollback and the cutoff.**
   - **The cutoff.** It is recorded in `state.json` when step 7 passes, and
     before any resume request. After it, nothing is restored.
   - **Rollback order.** If step 6 or 7 fails:
     1. stop the unit and confirm zero holders;
     2. restore `arbitron.prev-<id>`;
     3. compare the live database's mutable-table digest with the backup's.
   - **The database.** If the new build migrated and the digest is
     unchanged, the backup is restored. If it migrated and anything changed
     (a queued webhook receipt, a row of any kind), the live database is kept.
     The script then stops in phase `rollback_needs_owner`, with the old
     binary in place but **not started**, the flag present and everything
     paused. If no migration ran, the live database is kept and the old build
     starts.
   - **Restart.** The old build starts with the flag present, which it does
     not honour. The step-3 sweep runs against it until step 10. The
     recovery report lists everything the sweep caught.
10. **Resume and clear.**
    - **Order.** Resume each owned root, re-reading its state and its
      descendants first, because resume cascades. Then resume any owned
      descendant the cascade did not restore. Children are resumed before
      their `wait_for_child` parents. Each resume intent is written first.
    - **Before clearing.** Every manifest entry must be in its prior state
      or one reachable from it: a timer that fired while paused may leave
      a run queued, and a cascade may have made one terminal. Pre-existing
      pauses stay paused.
    - **Clear.** List any `wait_for_child` parent whose child became terminal
      during the pause. Remove the flag only if its `promotion_id` is ours,
      and confirm `held: false`.
    - **Report.** Record in `result.json`, and in the summary for the
      orchestrators, any run admitted or failed during the first
      promotion's unfenced window, for review before any retry.
11. **Watch.**
    - **Baseline.** Before each resume request, `state.json` records the
      instance's highest node-execution row id and its walker
      registrations.
    - **What it checks.** `watch` reads every execution added after the
      baseline. Two executions of one node whose intervals overlap are a
      duplicate. Same-second boundaries are reported as ambiguous, because
      timestamps have one-second precision and a loop can legitimately
      revisit a node. It also samples `GET /system/hold`: two walker
      registrations for one instance id are a duplicate.
    - **Persistence and reporting.** Progress persists in the promotion
      directory, so `watch` can be restarted. It covers every manifest
      instance, reports each hour, and ends only when every instance is
      accounted for or the owner closes it.

## Interruption

`recover` reads `state.json` and reconciles before it does anything else.
It checks:

- the unit's state and the running binary's digest;
- the database's migration set and its digest against the backup;
- the flag and its promotion id;
- each outstanding pause or resume intent against the instance's current
  state and marker.

It acts only in these phases:

- **Before the stop** (phases `hold` to `drain`): cleanup, meaning step 10
  for owned pauses.
- **After a verified swap** (step 7 recorded as passed): step 10.
- **After a verified rollback:** step 10.
- **Anything else:** stops with the flag and the pauses in place, and says
  why. That includes a stop with no verified state, a migration without a
  recorded check, a failed rollback, and `rollback_needs_owner`.

A resume that may already have started real work is never repeated blindly.
The intent and the instance's state decide.

## The dry run (dev)

`dry-run` exercises steps 1 to 5 on dev, then the held-start check, then
step 10. It never touches prod or systemd.

- **Serialization.** It runs under dev's lock for its whole duration and
  refuses if a dev maintenance marker already exists. It writes its own
  marker, which carries its id, and clears only that marker.
- **The container.** It checks the expected container, image, build and
  mounts. The exclusive-use check runs from the host's `/proc` against the
  container's processes. Docker is the manager here, so that is what the
  check proves.
- **The flag.** It writes dev's server flag under dev's home at the path
  dev's config names.
- **The held-start check.** After the backup, it restarts the container
  with the flag present and checks:
  - `held: true` and `configured: true`;
  - a write without the token is refused (HOLD-S3);
  - a trigger stays queued;
  - after release, the trigger runs.

  The prod systemd swap and rollback are covered by bats against a
  disposable server, not on dev.

## How it is tested

The script is bash, `set -euo pipefail` and shellcheck-clean. Outside
effects go through named functions, but the doubles are realistic:

- **Server behaviour.** Pause ownership, cascade markers, held admission,
  the walker report and the watch are tested against a **real, disposable
  `arbitron serve`**, started by the test on a temporary home with the
  production schema. Its runs are driven by script-node workflows. Stubbed
  HTTP answers are not used for these.
- **systemd and `/proc`.** These are stubbed: a fake `systemctl` that
  starts and stops that disposable server, and a fake `/proc` tree for the
  holder scan, including unreadable entries and bind-mounted inodes.
- **Failure injection.** Each case asserts exact instance ids, the
  preserved receipt where one applies, the flag's final state and the
  queue's final behaviour:
  - a webhook receipt after the backup, during a failed swap: the live
    database is kept;
  - a foreign holder that appears just before the rollback;
  - a failed stop;
  - a failed restore;
  - process death before and after the first resume request;
  - a stale second pause of a cascade-paused child;
  - a timer that fires during a pause;
  - two short overlapping executions that finish before `watch` starts;
  - a wrong flag path, and a `~` path;
  - a canary report for another build;
  - a single canary report;
  - a change set given.
- **Mutation checks.** Each guard is mutation-checked.
- **For real.** The dry run then runs against dev, and its redacted summary
  goes into the books.

## Open points

1. **Order** (owner). The proposal is to allow a first promotion with no
   change set before the exact-scope slice (0041) and before the dev
   change-set rehearsal of §13. The script refuses every change set until
   both exist. The alternative keeps the documented order.
2. **The flag path on prod** (owner). Prod's config needs one line,
   `queue.holdflagpath: <absolute path>`. It is a prod change. The proposal
   is that the owner approves it together with the first artifact, and that
   `run` writes it at step 5, while the unit is stopped and before the new
   binary starts, keeping the old config beside it. Preflight checks that
   the line is absent or already correct. The old build has the same key
   (S1 and S2 are in it), so a rollback starts it held. That is safe: the
   flag is present during a rollback anyway, and step 10 releases it.
3. **The flag path on dev.** One line in dev's config. It is not prod, so it
   can be a one-time edit, but `arbdev.sh init` should ensure it. That is
   an ARB-fix run.
