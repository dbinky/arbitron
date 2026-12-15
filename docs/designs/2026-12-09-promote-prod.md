# promote-prod.sh: the first version

Status: draft, narrowed after Astra rounds 1 and 2, revised after round 3 (2026-12-09). Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §9a, §9b, §11, §13. Decisions: [0001](../decisions/0001-server-maintenance-hold.md), [0029](../decisions/0029-hold-fence-by-bearer-token.md), [0030](../decisions/0030-drain-quiet-means-no-walkers-and-10s.md), [0041](../decisions/0041-promotion-uses-exact-scope-operations.md), [0042](../decisions/0042-promotion-controls-the-server-through-systemd.md), [0043](../decisions/0043-promotion-refuses-changes-it-cannot-undo.md).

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
next version.

**This version never acts on prod.** `run` against prod refuses, naming
both missing pieces, until:

- the change-set version exists and a dev rehearsal of its apply, verify
  and rollback has passed (§13); that rehearsal writes its own record, which
  a build-only dry run cannot produce;
- the owner has answered the exclusive-window decision request (see
  "Exclusive use").

What it delivers is what Phase 0 asks for: the script, its bats tests
(which drive the full prod path against a disposable server), and a dry run
against dev that stops before the swap. The remote-runner lease
check of §9b step 4 is added when remote runners ship.

## Prerequisites outside this script

Each is a script change, through an ARB run, before first prod use.

- **`arbdev.sh` keeps the evidence.**
  - It keeps the artifact's `SHA256SUMS` in `builds/<sha>/`.
  - Each canary report records how it was started: `post-deploy`, `timer`
    or `manual`.
  - Each activation gets an id, written to `builds/active.json` and to every
    canary report made against it, so a redeploy of the same bytes starts a
    new activation and old reports no longer match.
- **`arbdev.sh rehearse`.** One subcommand that:
  - holds dev's root lock and the container lock for the whole rehearsal;
  - refuses if a dev marker already exists, then creates its own (no
    overwrite) carrying the rehearsal id;
  - clears its marker only after a pass, or after a failure once the
    expected build is serving and no server flag is left. A failure that
    leaves the container stopped or the flag up keeps the marker, so the
    pull timer stays off; `arbdev.sh rehearse --recover <id>` checks those
    two conditions (restarting the expected build, removing only its own
    flag) and only then clears it;
  - calls back into `promote-prod.sh dry-run` under those locks.
- **Canaries hit the server they name.** Before each canary that can
  qualify, `run_canary` derives the API address from the dev container's
  server process, as the dry run does, instead of trusting `BASE_URL`. A
  mismatch writes nothing and produces no qualifying report.
- **The flag path in dev's config.** `arbdev.sh init` writes
  `queue.holdflagpath` into a new dev config, as an absolute path inside
  dev's home. `init` and `deploy` refuse an existing config that lacks
  exactly that line under `queue:` (or an env file overriding it), naming
  the line to add by hand; they never edit an existing config.

## Identities the script binds to

- **The artifact.** The binary in `builds/<sha>/` must hash to:
  - its line in the kept `SHA256SUMS`;
  - the owner's `--approve` value.

  The installed copy is hashed again before the final rename.
- **The canaries.** Two passing reports carrying the current activation id
  of the artifact on dev: one started `post-deploy` and a later one started
  by the `timer`. Both reports' `sha` and `build` fields must also match
  `builds/active.json` and `BUILD.json`.
- **The rehearsal.** A passing `dry-run` record for the same binary digest,
  newer than the activation. It records the migration set the build applied
  on dev.
- **The running server.** All of these must hold, or the script stops:
  - `systemctl show arbitron` gives the unit's `MainPID`;
  - `/proc/<MainPID>/exe` hashes to the recorded prod binary, started as
    `arbitron serve [args]`;
  - the process shares this script's mount namespace and root (its root
    link reads back as exactly `/`, compared byte for byte, which a
    chroot's does not, even into a bind mount of `/`), so every path below
    names the same file for both;
  - its settings come from `arbitron config resolve`, run from the
    approved build with the process's own arguments, environment (read from
    `/proc/<MainPID>/environ`, nothing else) and working directory. The
    environment block is handed to `execve(2)` byte for byte, in its order,
    repeats included (python3's ctypes calls it): no shell rebuilds it, so
    no entry can be misread as a shell assignment, and none is ever an
    argument. The
    server's own loader decides; the script parses no YAML and no
    environment. `resolve` reports only what exists and refuses what it
    cannot report exactly (see its PR), and a refusal stops the script
    without repeating resolve's words, which may name a path the server's
    environment chose;
  - each answer is then checked against the live process, so a wrong one
    is refused, not trusted: no reported string holds a newline or a NUL;
    the config file (every link hop) predates the process's start; the
    database file it holds open (by device and inode) is `database.path`,
    the one the script will back up. Its identity and its header come
    from one non-blocking open of the path (given on stdin, never as an
    argument): it begins with the SQLite database header, so a WAL or
    journal the server also holds open, under any name, is refused, and a
    FIFO never hangs the script. No TLS; the reported port is held only by
    the process, in this script's network namespace; the API answers ok
    there; and afterwards the unit's main process is the same, with the
    same start in clock ticks, read through a descriptor to the process's
    `stat` opened before the binding began (if the process exits, that read
    fails even when its pid is reused, with the same start tick; a zombie
    is not the server).
  - **Known limit.** The start-time check catches an edited, replaced or
    repointed config file and any link on its way, but not a whole
    directory above it renamed into place after the start (the file keeps
    its old times). Checking every ancestor directory's times would refuse
    routinely, since directories such as the service user's home change in
    normal use. The structural fix is the server reporting the settings it
    loaded (the effective-config endpoint the owner chose for the CLI
    epic); when it exists, bind to it and drop the start-time walk.
- **What may be an argument** (the owner's rule, 2026-12-13). A process's
  arguments are readable by other local users, so no credential and no
  environment value is ever an argument (the server's environment reaches
  resolve through `execve`, and the database path is read on stdin). Paths
  the script checks, the config and the flag, may be arguments: they name
  files, and prod's config path is already in its unit's own command line.
- **Diagnostics name, never quote.** A refused flag path, or any refused
  setting, is named with the condition it failed; its value is never
  printed (a misplaced credential would be).
- **The flag.** Its absolute path is `queue.holdflagpath` as `resolve`
  reports it for the running process (the environment's value when it sets
  one, as the loader decides). It must equal `~/.arbitron/maintenance`
  expanded, the path the dispatcher and the orchestrators watch. A literal
  `~` is refused. The flag carries the promotion id, and the script removes
  only a flag carrying its own.
- **No prediction.** The script never predicts what a stopped unit, or a
  restarted one, would use. A unit that must be started (recovery, the swap)
  is started and then bound as above, and a mismatch is a refusal or a
  rollback.

## The first promotion

Prod's config does not name the flag yet. The first promotion is the one
that adds it, and it is the only promotion that runs without the server
hold. That case is gated positively. It is allowed only when:

- `GET /system/hold` answers `configured: false`;
- the running binary's digest equals the one the owner names with
  `--first-promotion <digest>`;
- the owner has approved the config line, and its prospective path passes
  the flag rules above (preflight checks the line that will be written, not
  the absent one).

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
`recover` take one lock file, so only one of them acts at a time. Both
check their target before reading any journal or acting: against prod, in
this version, both refuse outright (see "Scope and order"). When prod use is
enabled later, both also refuse unless they run inside the transient unit
`arbitron-promote` (`systemd-run`), so a closed terminal cannot strand a
stopped server; `--foreground` exists for tests and dev only.

1. **Preconditions.**
   - The bindings above hold.
   - No flag exists.
   - The exclusive-use check passes (see "Exclusive use").
   - No change set is given.
2. **Hold.** Create the flag exclusively (it must not exist; never replace
   one) and atomically with `by`, `reason`, `started_at`,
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
     - if any paused row, whoever paused it, was paused from `waiting` (its
       recorded `paused_from_state`) or still carries a webhook or timer
       registration, a restart would lose that registration. The script
       resumes only its own pauses and stops before the stop step. Operator
       pauses are left alone and listed;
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
   1. One more clean sweep, the paused-from check of step 3 over every
      paused row, then the exclusive-use check.
   2. `sudo systemctl stop arbitron`. The unit must be inactive, with no
      holder of the data.
   3. Confirm the database path still has the device and inode bound to
      `MainPID` before the stop. Back up with `sqlite3` opening the source
      read-only (`file:<db>?mode=ro` as a URI), then `.backup <copy>`. A
      missing source fails without creating a file. This works from the
      stopped file and replays any WAL, so a clean close and a kept WAL both
      work. Check the copy with `PRAGMA integrity_check`.
   4. Open the stopped source read-only (the file bound to `MainPID` before
      the stop) and compare it with the copy: the same `schema_migrations`
      set and the same `instances` row count. Record both.
   5. **Reconcile.** Compare the stopped image with the final sweep, for
      every instance: any that is `running`, was created after the
      manifest, or changed state or gained a node execution since the final
      sweep (a queued run that started and finished in the gap included). On the
      first promotion these are the admissions the unheld window let
      through. They are reported by id, for review before any retry.
   6. Copy the old binary to `arbitron.prev-<id>`.
   7. On the first promotion only, add the config line now, keeping the old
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
   - Any instance crash recovery marked `failed` at start is listed with
     the step-5 reconciliation.
8. **Change set.** None in this version.
9. **Rollback and the cutoff.** If step 6 or 7 fails, the script stops the
   unit and confirms no holder, then branches:
   - **No migration ran** (the live set equals the backup's): restore
     `arbitron.prev-<id>` and start it with the flag in place. Continue at
     step 10 only if that unit's executable hashes to the old digest,
     `/health` answers, and the hold report says `configured: true` and
     `held: true`. Otherwise stop in `needs_owner`.
   - **A migration ran:** stop in phase `needs_owner`, with the unit stopped,
     the flag present and everything paused. The backup and the old binary
     are kept for the owner. Nothing is restored automatically.

   The cutoff is written to `state.json` before the first resume request or
   the flag's removal, whichever comes first, on the success path and on
   the binary-rollback path alike. After it, a
   problem is fixed forward, or rolled back by binary only when no
   migration ran (§9b). A binary rollback after release is a new
   promotion of the old binary: a fresh hold, pause and drain first.
10. **Resume and clear.**
    - **Baseline.** Before the first resume or the flag's removal, whichever
      comes first, record each manifest instance's set of existing
      node-execution ids (the watch baseline), and arm the watch.
    - **Order.** Resume owned pauses deepest first. Before each, re-read the
      instance and its intervention history. Resume it only if it is still
      `paused`, its marker still names an owned pause (or it is a direct
      pause the script recorded), and no intervention by anyone else
      follows the script's pause. Anything else is listed for the owner.
      The gap between that read and the resume request is the residual the
      exclusive-window decision request covers (see "Exclusive use").
    - **Before clearing.** Check every manifest instance against its prior
      state. Paused-by-others stays paused.
    - **Clear.** Remove the flag (only our own), and confirm `held: false`.
    - **Tell the orchestrators.** Notify them, with: anything left for the
      owner, the step-5 reconciliation, and every awaited parent whose
      child became terminal during the pause.
11. **Watch.** Armed by `run` itself in step 10, before the first resume or
    the flag's removal, so a queued run that starts on release is covered
    even when nothing was resumed.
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

Exclusivity rests on mechanisms, not on scanning:

- **The database lock (0052).** Every `arbitron` command that opens the
  database takes the owner lock, and the script holds it from the stop to
  the start, so no second server or `arbitron mcp` opens prod's data in
  the window. The lock is cooperative: another program (a `sqlite3` shell,
  a backup tool) does not take it. The holder checks below are what look
  for those.
- **The promotion token (0053).** While the flag names the promotion's
  token, only that token can pause, resume or claim runs. The flag this
  version writes names no token: the 0053 build defines the field, and
  `flag_create` and step 10's requests adopt it in the same change. Until
  then `run` against prod refuses.
- **The server's own word.** The script never trusts its own reading of
  the config for the flag; after creating it, it waits for the server to
  report `held: true`. That holds only for the server it asked, when it
  asked, so the bindings still pin the server (its binary, process, config
  and database) and the flag's identity and ownership (its
  `promotion_id`) separately. A first promotion pauses and drains while
  `configured: false`, before its first held restart; for it, the hold is
  the server's word only from that restart on.

The checks below are sanity checks on top of them: they catch the common
mistakes (a second unit left installed, an orphaned agent still in the
workspace), but they see only literal paths and readable entries, and a
gap in them is a known limit, not a defect. They ask only the system
manager (a root run has no user manager); they look at service, socket,
timer and path units, skip units systemd cannot find and masked ones, and
count the unit's own aliases as the unit. Paths match whole (a sibling
binary that shares a prefix is not the binary).

The script checks the systemd launch path and the open files at each risky
point:

- **The launch path.** The unit must be the only system unit that names
  the binary, its config, its database or its workspace root.
- **The holders.** Every readable process is scanned for open files,
  working directory, root and file-backed mappings on:
  - the database, its `-wal` and `-shm`, by device and inode;
  - any path under the workspace root.

  While the unit runs, the only holder may be `MainPID`; while it is
  stopped, there may be none. An unreadable process entry fails the check.
- **When.** Before the hold, before the stop, after the stop, before the
  backup and before a binary rollback.

Two things the checks cannot prevent:

- a process started by hand between two checks;
- an intervention (a pause, resume or claim by someone else) landing
  between the script's read of an instance and its resume request.

DR-014 settled how the window is made exclusive against both: the
database lock (0052) and the promotion token (0053). Until both have
shipped and been promoted, `run` against prod refuses. The build-only
implementation, its tests and the dev dry run proceed under that rule.

## Recovery

`recover` takes the same lock as `run`, keeps any recorded cutoff, and
first observes: the unit's state, the running executable's digest, the
flag and its promotion id, the live migration set, and each instance named
by an outstanding intent. It then acts only as this table allows. Anything
not in the table stops for the owner.

| Last recorded phase | Observed | Action |
|---|---|---|
| hold, pause or drain | unit active, old digest, own flag | step 10 for acknowledged own pauses only |
| stop or backup | unit inactive; installed binary has the old digest; own flag present | start it held, bind it as above (`resolve` must name that flag), then step 10 |
| stop or backup, first promotion before the config line | unit inactive, no config line | stop for the owner (starting would run unheld) |
| swap (install recorded, start not verified) | unit inactive, or active with the old or new recorded digest; installed binary has the old or new recorded digest; own flag present with this promotion's id; the effective hold configuration names that flag | stop the unit if active, then decide as in step 9 from the migration sets |
| post-swap passed (cutoff recorded) | unit active, new digest; own flag present with this promotion's id; the running process, bound as above, names that flag's path; the hold report says `configured: true` and `held: true` | step 10 |
| resume in progress | — | per instance, below |
| `needs_owner`, failed rollback | — | stop for the owner |

An outstanding pause or resume intent whose answer was never recorded is
decided from the instance alone only when the histories can be told apart:
a resume intent for an instance now `running` or past it, with no other
intervention after the script's pause, is counted as done and never sent
again. Every other outstanding intent goes to the owner.

### The owner's report on a stop (0088, 0107)

When the script stops after pausing, it resumes nothing and keeps the hold
flag. It records `needs_owner` and writes to `notify.md` every run it paused
(confirmed, or possibly paused when the answer was never recorded) and every
paused or ended run beneath one of them. An EXIT hook, armed before the
first pause, writes this report on any failing exit, including TERM, INT and
HUP, and a lost or unwritable journal.

The report is best effort beyond that (decision 0107). SIGKILL, power loss or
an exotic failure can leave it missing or incomplete. The backstop is the
hold flag, which stays up, and the journal's pause intents: when the report
is missing or says its inventory is incomplete, the owner lists the paused
runs by hand before lifting the hold.

## The dry run (dev)

`dry-run` runs only inside `arbdev.sh rehearse`. Its own preconditions:

- the artifact and canary bindings (not a prior rehearsal);
- the expected container, image, build and mounts;
- **the endpoint.** The API address is derived from the running dev
  container's process (its listening socket, read through `/proc`), not
  from a URL setting, and must answer with the dev build's version. Any
  other listener on that address, prod included, refuses the rehearsal
  before its first state-changing request;
- the dev flag path, with no server flag present there. The rehearsal
  creates the server flag exclusively (no overwrite), as it does the
  wrapper's marker;
- **no runs to pause.** Dev must have no non-terminal instance when the
  rehearsal starts. The rehearsal pauses and resumes nothing on dev; pause
  ownership, cascades and resume are tested only on the disposable server
  (see "How it is tested"), where no other client exists.
- **the endpoint after every start.** Each time the container starts, the
  address is derived again from the `arbitron serve` process inside it (a
  child of the container's init), whose executable must hash to the
  expected binary and own the listening socket, before any request. The
  drain's child-process check uses that server PID, not the init PID.

On prod, and in `recover`, a pause the script cannot prove is its own is
left for the owner. Intervention history alone is not proof, because the
owner's own actions on their runs are not recorded there. DR-014 question 2
removes the ambiguity by fencing pause and resume to the promotion's token
while held.

It then runs steps 2 to 5 against dev, with Docker as the service manager,
observing only: if a sweep finds a non-terminal instance (one that started
between the precheck and the hold), the rehearsal reports its id and aborts
before stopping the container, sending no pause or resume, also during
cleanup. After the backup it starts the container held, and checks, in order:

1. `held: true` and `configured: true`;
2. a valid fenced write is refused with `MAINTENANCE_HOLD` (HOLD-S3); any
   other refusal fails the rehearsal;
3. a trigger made now stays queued, and its instance id is recorded.

It records the applied migration set against the binary digest, releases
the hold by removing its own flag (step 10 with nothing to resume), and then
requires the recorded instance to start before it writes a pass. Prod's systemd swap and rollback are tested in bats, not on dev.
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
  - a competing `run`, refused; `run` and `recover` against prod, refused
    both in the foreground and inside the transient unit; only against the
    disposable target does the transient-unit path run to a pass;
  - a change set given;
  - `run` against prod in this version, refused;
  - a release with nothing to resume and one queued instance that finishes
    at once: the watch still covers it;
  - a redeploy of identical bytes: the old activation's canaries no longer
    count;
  - recovery after death mid-install and after a sent but unrecorded
    resume: the requests it sends are asserted, with no repeated resume;
  - an instance admitted after the final unheld sweep: reported by id;
  - a rehearsal that finds a foreign dev marker, refused;
  - a rehearsal that finds a non-terminal dev instance, refused; one that
    starts between the precheck and the hold: the rehearsal aborts before
    the stop, with zero pause and resume requests, cleanup included;
  - a stand-in that takes dev's port while the container is stopped:
    zero writes to it;
  - a rehearsal failure after the container stop, then `pull` with a newer
    build available: the active build and container are untouched, and
    `rehearse --recover` clears the marker only once the expected build is
    serving with no flag left;
  - a canary whose `BASE_URL` points at a stand-in with a valid activation:
    zero writes, no qualifying report;
  - `recover` after a swap with the config changed and the old flag still
    present: zero service calls; after the cutoff with the journal's
    own flag still in place but the server held by a different flag path:
    zero resume calls;
  - an old binary that restarts unheld after a rollback: `needs_owner`;
  - `recover` given a plausible prod journal: zero service, flag and
    instance changes;
  - recovery whose observations do not match its row (another binary, a
    missing own flag, no config line yet): zero service actions;
  - death just after the flag's removal with nothing resumed: the cutoff is
    on disk and recovery keeps the released state;
  - a rehearsal whose address is served by a prod stand-in: refused, with
    zero writes to that listener;
  - an operator's server flag already present on dev: refused, with the
    flag's bytes and the held queue unchanged;
  - a dev instance the rehearsal did not create: refused;
  - a queued run that starts and finishes between the final sweep and the
    stop: reported by id;
  - a backup source missing after the stop: refused, and the path stays
    absent.
- **Mutation checks.** Each guard is mutation-checked.
- **For real.** The dry run runs for real on dev, through `arbdev.sh
  rehearse`.

## Open points

1. **Exclusive use during the window.** This goes to the owner as a decision
   request (see "Exclusive use"). Prod use waits for it.
2. **The config line on prod.** It is part of the first promotion and
   covered by the owner's approval of that run. It is written only while
   the unit is stopped, and the old config is kept beside it.
