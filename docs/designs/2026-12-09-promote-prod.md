# promote-prod.sh: the first version

Status: draft, narrowed after Astra rounds 1 and 2 (2026-12-09). Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §9a, §9b, §11, §13. Decisions: [0001](../decisions/0001-server-maintenance-hold.md), [0029](../decisions/0029-hold-fence-by-bearer-token.md), [0030](../decisions/0030-drain-quiet-means-no-walkers-and-10s.md), [0041](../decisions/0041-promotion-uses-exact-scope-operations.md), [0042](../decisions/0042-promotion-controls-the-server-through-systemd.md), [0043](../decisions/0043-promotion-refuses-changes-it-cannot-undo.md).

## Why

Design §9b specifies promotion to prod as a script, `scripts/ops/promote-prod.sh`,
tested with bats, with a dry run against dev that stops before the swap
(§13, Phase 0). Two review rounds showed that a script which tries to undo
everything automatically has to prove more than the host can show. This
version does less, and stops for the owner wherever proof is missing.

## Principles

1. **Never restore the database automatically.** A backup is always taken,
   but a rollback only puts back the old binary, and only when the new
   build ran no migration. A migrated database that the new build cannot
   serve stops the script with the server down and held; the owner decides.
2. **Pause running runs only**, as §9b says. Waiting runs are left alone, so
   their webhook and timer registrations are never disturbed.
3. **Undo only what the script provably did.** A pause whose owner is not
   certain is listed for the owner, never resumed by the script.
4. **Refuse what dev cannot evidence.** If dev does not keep a fact the
   script needs, the script refuses until a script change makes dev keep it.

## What prod already has

Prod runs a build of `main` with the queue hold (HOLD-S1) and the engine
hold and report (HOLD-S2). `GET /api/v1/system/hold` answers with walkers,
turns and quiet, but `configured: false`: prod's config names no flag file,
and the server reads its config only at start. The write fence (HOLD-S3) is
not merged.

## Scope and order

The documented order stands (owner, 2026-12-09):

- the exact-scope hold slice (0041, 0044) lands first;
- the change-set apply, verify and rollback of §9b is rehearsed on dev before
  first prod use.

This version builds and tests the build-only path: §9b steps 1 to 7 and 9 to
11. A change set is refused, naming the reason. The change-set steps are the
next version, and first prod use waits for them. The remote-runner lease
check of §9b step 4 is added when remote runners ship.

## Prerequisites outside this script

Each is a script change, through an ARB run, before first prod use.

- **`arbdev.sh` keeps the evidence.**
  - It keeps the artifact's `SHA256SUMS` in `builds/<sha>/`.
  - Each canary report records how it was started: `post-deploy`, `timer`
    or `manual`.
- **`arbdev.sh rehearse`.** One subcommand that:
  - holds dev's root lock and the container lock for the whole rehearsal;
  - writes a dev marker carrying the rehearsal id, and clears only its own
    marker, also after a failure;
  - calls back into `promote-prod.sh dry-run` under those locks.
- **The flag path in dev's config.** `arbdev.sh init` and `deploy` ensure
  `queue.holdflagpath` is set in dev's config, as an absolute path inside
  dev's home.

## Identities the script binds to

- **The artifact.** The binary in `builds/<sha>/` must hash to:
  - its line in the kept `SHA256SUMS`;
  - the owner's `--approve` value.

  The installed copy is hashed again before the final rename.
- **The canaries.** Two passing reports for the same activation of the
  artifact on dev: one started `post-deploy` and a later one started by the
  `timer`. Both reports' `sha` and `build` fields must match
  `builds/active.json` and `BUILD.json`.
- **The rehearsal.** A passing `dry-run` record for the same binary digest,
  newer than the activation. It records the migration set the build applied
  on dev.
- **The running server.** All of these must hold, or the script stops:
  - `systemctl show arbitron` gives the unit's `MainPID`, `ExecStart` and
    environment;
  - `/proc/<MainPID>/exe` hashes to the recorded prod binary;
  - the API answers on the unit's configured address.
- **The flag.** Its absolute path is the one the unit resolves:
  `ARBITRON_QUEUE_HOLDFLAGPATH` from the unit's environment if set, else
  `queue.holdflagpath` from the config `ExecStart` names. It must equal
  `~/.arbitron/maintenance` expanded, the path the dispatcher and the
  orchestrators watch. A literal `~` is refused. The flag carries the
  promotion id, and the script removes only a flag carrying its own.

## The first promotion

Prod's config does not name the flag yet. The first promotion is the one
that adds it, and it is the only promotion that runs without the server
hold. That case is gated positively. It is allowed only when:

- `GET /system/hold` answers `configured: false`;
- the running binary's digest equals the one the owner names with
  `--first-promotion <digest>`;
- the owner has approved the config line.

The script announces the unheld window to the orchestrators before it
starts (the flag file is still written, and the dispatcher honours it). It
then relies on the pause sweep. At step 5, while the unit is stopped, it adds
the config line, keeping the old config beside it. From then on, both the
old build (S1 and S2 are in it) and the new one start held.

Every later promotion requires `configured: true` and `held: true` once the
flag is written, and refuses otherwise.

## Steps

The numbers are §9b's. `state.json` in the promotion directory is written,
synced and renamed **before** each operation it describes. `run` and
`recover` take one lock file, so only one of them acts at a time.

1. **Preconditions.**
   - The bindings above hold.
   - No flag exists.
   - The exclusive-use check passes (see "Exclusive use").
   - No change set is given.
2. **Hold.** Write the flag atomically with `by`, `reason`, `started_at`,
   `build`, `promotion_id` and no `token_id`. Under HOLD-S3 that denies
   every writer, which is right for a build-only promotion. Then:
   - **Later promotions:** wait for `held: true`.
   - **The first promotion:** announce the unheld window.
3. **Pause.**
   - **Manifest.** List every non-terminal instance (paged to the end), with
     its state, `paused_by_instance_id` and parent.
   - **Direct pauses.** Pause each `running` instance whose parent is not
     running. Write the intent first, then record the answer.
   - **Cascades.** After each pause, re-read its subtree. Running
     descendants paused by the cascade are owned.
   - **Stop for the owner:**
     - if any instance that was `waiting` is now `paused`, the script
       resumes what it paused and stops before the swap;
     - if a pause answer is lost (a timeout, an error after send), the script
       stops for the owner.
   - **Sweep.** Every five seconds, pause anything newly `running`, the same
     way.
4. **Drain.** Two consecutive clean sweeps at least ten seconds apart. A
   clean sweep means all of these:
   - The hold report is well formed and answered as an admin. It shows
     `walkers: []`, `turns: []` and `quiet: true`, plus `held: true` on every
     promotion but the first. A refused or malformed answer, or a missing
     route, stops the script.
   - Every owned pause is still `paused`.
   - `MainPID` has no children.

   A timeout (default 30 minutes) leaves everything paused and the flag in
   place, and reports. On the first promotion the report also says that
   admission was not fenced.
5. **Stop and back up.**
   1. One more clean sweep, then the exclusive-use check.
   2. `sudo systemctl stop arbitron`. The unit must be inactive, with no
      holder of the data.
   3. Back up with `sqlite3 <db> ".backup <copy>"`. This works from the
      stopped file and replays any WAL, so a clean close and a kept WAL both
      work. Check the copy with `PRAGMA integrity_check`.
   4. Record the copy's `schema_migrations` set and the migration set of the
      live file.
   5. Copy the old binary to `arbitron.prev-<id>`.
   6. On the first promotion only, add the config line now, keeping the old
      config beside it.
6. **Swap.** Install the new binary (copy, hash, rename), start the unit
   with the flag in place, and wait for `/api/v1/health` (default 120
   seconds).
7. **Post-swap checks.** All must pass:
   - The running executable hashes to the approved digest, and `/health`
     reports the artifact's version.
   - The hold report says `held: true` and `configured: true`, with no
     walkers and no turns.
   - The live migration set equals the one the rehearsal recorded.
   - No node execution was added since the backup, and no instance moved to
     `running`. Queued triggers, webhook receipts and other held admissions
     are allowed and kept.
   - Workflows, profiles and instances list without error.
8. **Change set.** None in this version.
9. **Rollback and the cutoff.** If step 6 or 7 fails, the script stops the
   unit and confirms no holder, then branches:
   - **No migration ran** (the live set equals the backup's): restore
     `arbitron.prev-<id>`, start it with the flag in place, and continue at
     step 10.
   - **A migration ran:** stop in phase `needs_owner`, with the unit stopped,
     the flag present and everything paused. The backup and the old binary
     are kept for the owner. Nothing is restored automatically.

   The cutoff is written to `state.json` before the first resume request,
   on the success path and on the binary-rollback path alike. After it, a
   problem is fixed forward, or rolled back by binary only when no
   migration ran (§9b).
10. **Resume and clear.**
    - **Baseline.** Before any resume, record each manifest instance's set
      of existing node-execution ids (the watch baseline).
    - **Order.** Resume owned pauses deepest first. Before each, re-read the
      instance. Resume it only if it is still `paused` and its marker still
      names an owned pause, or it is a direct pause the script recorded.
      Anything else is listed for the owner.
    - **Before clearing.** Check every manifest instance against its prior
      state. Paused-by-others stays paused.
    - **Clear.** Remove the flag (only our own), and confirm `held: false`.
    - **Tell the orchestrators.** Notify them, with the list of anything
      left for the owner.
11. **Watch.** Started by `run` itself, right after the first resume.
    - **What counts as new.** For each manifest instance, an execution is
      new if its id was not in the baseline.
    - **Duplicates.** Two new executions of one node whose intervals overlap
      are a duplicate, and so are two walker registrations for one instance.
      Either is reported at once. Same-second boundaries are reported as
      ambiguous.
    - **Persistence and reports.** Progress persists, so `watch` can be
      restarted. It reports hourly until every instance has passed a node
      boundary or ended, or the owner closes it.

## Exclusive use (0042)

The script checks the systemd launch path and the open files at each risky
point:

- **The launch path.** The unit must be the only system or user unit that
  names the binary, its config, its database or its workspace root.
- **The holders.** Every readable process is scanned for open files,
  working directory, root and file-backed mappings on:
  - the database, its `-wal` and `-shm`, by device and inode;
  - any path under the workspace root.

  While the unit runs, the only holder may be `MainPID`; while it is
  stopped, there may be none. An unreadable process entry fails the check.
- **When.** Before the hold, before the stop, after the stop, before the
  backup and before a binary rollback.

A process started by hand between two checks is not prevented by this. Decision 0042 requires refusal while another launch path remains, so whether the host must actively block other launches during the window (and how) goes to the owner as a decision request. Until it is answered, the script reports this residual and the owner's approval of the run covers it.

## The dry run (dev)

`dry-run` runs only inside `arbdev.sh rehearse`. Its own preconditions:

- the artifact and canary bindings (not a prior rehearsal);
- the expected container, image, build and mounts;
- the dev flag path.

It then runs steps 2 to 5 against dev, with Docker as the service manager.
After the backup it starts the container held, and checks:

- `held: true` and `configured: true`;
- a write without the token is refused (HOLD-S3);
- a trigger stays queued, and the same instance id runs after release.

It records the applied migration set against the binary digest, then runs
step 10. Prod's systemd swap and rollback are tested in bats, not on dev.
Only a redacted summary enters the books.

## How it is tested

The script is bash, `set -euo pipefail` and shellcheck-clean.

- **A real server.** Server behaviour is tested against a real, disposable
  `arbitron serve` on a temporary home, driven by script-node workflows:
  - pause ownership and cascades;
  - held admission;
  - the walker report;
  - webhook and timer waits, left alone, then firing after release;
  - the watch.
- **Stubs.** systemd is a stub that starts and stops that server. `/proc` is
  a fake tree, with unreadable entries and bind-mounted inodes.
- **Failure cases.** Each asserts exact instance ids and the final state of
  the flag, the queue and the database:
  - a migration ran and the swap failed: the script stops, nothing is
    restored;
  - no migration ran and the swap failed: the binary is rolled back;
  - a held trigger and a webhook receipt during the swap: step 7 passes,
    and both are kept;
  - a waiting instance paused by a cascade;
  - a lost pause answer;
  - an operator pause, and an operator claim of a cascade-paused child;
  - process death before and after the first resume, then `recover`;
  - two short overlapping executions;
  - a clean close and a kept WAL;
  - a wrong flag path, and a `~` path;
  - one canary report, a manual canary, and another build's report;
  - a running digest that does not match `--first-promotion`;
  - a competing `run`;
  - a change set given.
- **Mutation checks.** Each guard is mutation-checked.
- **For real.** The dry run runs for real on dev, through `arbdev.sh
  rehearse`.

## Open points

1. **Exclusive use during the window.** This goes to the owner as a decision
   request (see above).
2. **The config line on prod.** It is part of the first promotion and
   covered by the owner's approval of that run. It is written only while
   the unit is stopped, and the old config is kept beside it.
