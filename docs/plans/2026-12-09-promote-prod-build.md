# promote-prod.sh, first version, and `arbdev.sh rehearse`: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `scripts/ops/promote-prod.sh` (the build-only path, which never acts on prod) and `arbdev.sh rehearse`, with bats tests that drive the full prod path against a disposable server, and a dry run against dev that stops before the swap.

**Architecture:** One bash script with subcommands (`run`, `dry-run`, `recover`, `watch`). Checks are small functions in one file, sourced by the tests (`PROMOTE_SOURCE_ONLY=1`). All state goes through one journal (`state.json`, written, synced and renamed before the operation it describes). Dev's rehearsal wrapper lives in `arbdev.sh` and calls back into `promote-prod.sh dry-run` under dev's locks.

**Tech Stack:** bash (`set -euo pipefail`), jq, curl, sqlite3, flock, sha256sum, bats, shellcheck.

**Spec:** [docs/designs/2026-12-09-promote-prod.md](../designs/2026-12-09-promote-prod.md). Parent: [ARB workflows](../designs/2026-11-30-arb-workflows-design.md) §9a, §9b, §13. Decisions 0001, 0029, 0030, 0041, 0042, 0043, 0052.

## Global Constraints

- The scripts are shellcheck-clean (`make test-ops`, `make test-deploy`), and every new guard is mutation-checked: revert the guard, see its test fail, restore it.
- **This version never acts on prod.** `run` and `recover` against prod refuse before reading any journal. The refusal names the missing pieces: the change-set version and its dev rehearsal, and the exclusive window. DR-014 is answered (0052, 0053), but the window is not exclusive until both of these are implemented and deployed: the database-owner lock (0052, DBLOCK-S1) and the promotion-token fence on pause and resume (0053).
- A change set is refused, with the reason named.
- **Never restore the database automatically.** Only the binary is rolled back, and only when no migration ran.
- The flag path must equal `~/.arbitron/maintenance` expanded (dev: `/home/arbitron/.arbitron/server-hold` inside the container). A literal `~` is refused. The flag is created exclusively, and the script removes only a flag carrying its own `promotion_id`.
- Drain: two consecutive clean sweeps at least 10 s apart. The default drain timeout is 30 min, and the default health wait is 120 s.
- The books get only a redacted summary: no hosts, IPs, home paths or tokens.
- Every PR gets a cross-family review (Astra) before merge, and every guard's test is written red first.

## Review Focus

1. **The journal at every death point.** A kill between "intent written" and "operation done" must leave `recover` able to decide from what it observes, or stop for the owner. Task 2's tests kill the script at each `journal_set` call.
2. **A flag that is not ours.** An operator's flag, another promotion's flag, or a flag whose bytes changed must never be removed. Tasks 5, 9 and 15 each assert that the flag's bytes are unchanged.
3. **A dev port served by something else.** Prod, a stand-in process or a restarted container on a new pid must get zero requests from the script. Under the design's zero-writes rule, the only request a stand-in may receive is Docker's own read-only health probe (Task 7). Task 8 asserts a zero request count on the stand-in, and Task 7 counts at a real listener.
4. **sqlite3 missing or old.** Without `sqlite3` (or with one lacking `.backup` and URI support), preconditions refuse before the hold. Task 3's test hides it from PATH.
5. **Clock and sweep spacing.** A sleep cut short must not let two sweeps count as 10 s apart. Spacing is measured with `date +%s` before and after, never by trusting `sleep`. Task 14 stubs `sleep` to return at once.

---

## PR 1: promote-prod.sh, the bindings and refusals

### Task 1: skeleton, target and lock

**Files:** Create `scripts/ops/promote-prod.sh` and `tests/ops/promote-prod.bats`, plus `tests/ops/promote-helpers.bash` (shared fakes).

**Interfaces:**
- Produces: `promote-prod.sh <run|dry-run|recover|watch> --target <prod|dev|disposable:<dir>> [--approve <sha256>] [--first-promotion <sha256>] [--change-set <path>] [--foreground]`.
- Produces: `die <msg>` (exit 1, prefix `promote-prod:`), `stop_for_owner <msg>` (exit 3, phase `needs_owner`), and `take_lock` (flock on `$PROMOTE_ROOT/.promote.lock`, no wait; it dies naming the holder file).
- Produces: `PROMOTE_ROOT` (default `~/.arbitron/promotions`, overridden in tests). Each promotion runs in `$PROMOTE_ROOT/<id>/`, where the id is `date -u +%Y%m%dT%H%M%SZ`-`<8 hex>`.

- [ ] Write the failing tests:
  - `"run against prod refuses, naming the change-set rehearsal and the exclusive-window decision"`: exit≠0; the output contains `change-set rehearsal` and `exclusive-window`; no `$PROMOTE_ROOT/*/state.json` is written.
  - `"recover against prod refuses before reading any journal"`: plant an unreadable `state.json` and assert the same refusal (not a read error).
  - `"a change set is refused"`: `--target disposable:… --change-set x` gives an exit≠0 and output containing `change set`.
  - `"a competing run is refused"`: hold the lock from the test with `flock` and run → exit≠0, output `another promotion`.
  - `"run outside the transient unit is refused without --foreground"`: `--target disposable:…` with `INVOCATION_ID` unset and no `--foreground` → exit≠0, output contains `systemd-run`.
- [ ] Run `bats tests/ops/promote-prod.bats` and expect FAIL (no script).
- [ ] Implement the argument parsing, the prod refusal (checked first, before the lock and any journal read), the change-set refusal, `take_lock`, and the transient-unit check (`$INVOCATION_ID` set and `systemctl show -p Id` of our own unit equal to `arbitron-promote.service`, else `--foreground`).
- [ ] Run `bats tests/ops/promote-prod.bats` and expect PASS, then `shellcheck scripts/ops/promote-prod.sh` and expect it clean.
- [ ] Mutation: remove each refusal in turn; each must turn its own test red.
- [ ] Commit `feat(ops): promote-prod.sh skeleton: prod and change sets refused, one run at a time`.

### Task 2: the journal

**Interfaces:**
- Produces: `journal_set <phase> <json-patch>`, which merges into `state.json`, writes `state.json.tmp`, runs `sync -f` on it, renames it, then syncs the directory. Also `journal_get <jq-path>`, and `intent <op> <instance-id>` / `answer <op> <instance-id> <http-code> <body-digest>`, which append to `state.json`'s `.intents` array.
- Produces the `state.json` shape: `{id, target, phase, approve, first_promotion, prev_digest, new_digest, flag:{path,promotion_id}, manifest:[…], owned:[…], intents:[…], backup:{path,migrations,instances}, cutoff:null|<time>, watch:{baseline:{…}}}`.

- [ ] Write the failing tests:
  - `"each journal write is complete or absent"`: stub `mv` to be killed (`kill -9 $$`) on its first call; `state.json` either has the previous content or the new content, and never parses as invalid JSON.
  - `"an intent is on disk before its request is sent"`: the curl stub asserts that the journal already holds the intent for its URL, and exits 2 otherwise.
  - `"the cutoff is written before the first resume or the flag's removal"`: the curl stub and an `rm` wrapper both record whether `.cutoff` was already set.
- [ ] Run and expect FAIL. Implement the two functions above. Run and expect PASS. Mutation: drop the `sync` step, or write in place. The kill test must catch writing in place. A `sync` stub that logs its calls must catch the dropped sync: the test asserts the order `sync file`, `mv`, `sync dir`.
- [ ] Commit `feat(ops): promote-prod.sh journal: write, sync, rename before each operation`.

### Task 3: the artifact binding

**Interfaces:**
- Produces: `bind_artifact <builds-dir> <sha> <approve-digest>`, which prints the binary's digest or dies. It checks the binary against its line in the kept `SHA256SUMS` and against `--approve`. Also `bind_tools`, which dies unless `jq curl sqlite3 flock sha256sum` are on PATH and `sqlite3` accepts `-cmd ".backup"` with a `file:…?mode=ro` URI. It probes a temp database.

- [ ] Write the failing tests: `"an artifact whose binary differs from SHA256SUMS is refused"`, `"an artifact not matching --approve is refused"`, `"an artifact with no kept SHA256SUMS is refused"`, and `"no sqlite3 on PATH refuses before any hold"` (assert that no flag file exists). Each asserts exit≠0 and its own message.
- [ ] Run and expect FAIL. Implement. Run and expect PASS. Mutate each comparison.
- [ ] Commit `feat(ops): promote-prod.sh binds the artifact to its checksums and the owner's approval`.

### Task 4: the canary binding

**Interfaces:**
- Produces: `bind_canaries <builds-dir> <sha>`, which succeeds only when `<sha>/canary/*.json` holds two passing reports for the current activation. One must have `started_by: post-deploy` and a later one `started_by: timer`, and both must have `sha` = `<sha>` and `build` equal to `active.json`'s `.build` and to `sha256sum BUILD.json`. "Later" is decided by file name, which `run_canary` makes sortable as UTC time.

- [ ] Write the failing tests: `"one canary report is not enough"`, `"a manual canary does not count"`, `"another build's report does not count"`, `"a redeploy of identical bytes: the old activation's canaries no longer count"`, `"a timer report older than the post-deploy one does not count"`, and a passing case.
- [ ] Run, implement, run, mutate each clause, then commit `feat(ops): promote-prod.sh binds two canaries of the current activation`.

### Task 5: the flag rules

**Interfaces:**
- Produces: `flag_path_for_unit <unit> <server-digest>`, where `<server-digest>` is the recorded prod binary's sha256 (or `--first-promotion`'s). A running unit is read from its main process: `/proc/<pid>/exe` must hash to the digest, and its own `cmdline` and `environ` select `ARBITRON_QUEUE_HOLDFLAGPATH`, else `queue.holdflagpath` from `--config`, `ARBITRON_CONFIG` or `$HOME/.arbitron/config.yaml`; that config (the path and any link target) must predate the process's start, and a same-second change asks for one more restart. A stopped unit is read from what systemd will start next: a direct `<abs>/arbitron serve [--config <path>]` whose program hashes to the digest, its environment, then the config. Anything else is unresolved. It prints the path, or nothing when none is set. Also `check_flag_path <path>`, which dies on a literal `~`, a relative path, or any path other than `$HOME/.arbitron/maintenance` (dev: `HOLD_FLAG` passed by `rehearse`). And `flag_create <path> <promotion-id> <build> <reason>`, which writes to a temp file, then `ln` (no overwrite) into place and dies if the target exists. Finally `flag_remove_own <path> <promotion-id>`, which removes the flag only when its `promotion_id` equals ours and its bytes equal what we wrote (kept in the journal as a digest).

- [ ] Write the failing tests: `"a ~ path is refused"`, `"a wrong flag path is refused"`, `"the unit environment overrides the config"`, `"an existing flag is never replaced"` (operator bytes unchanged), and `"a flag carrying another promotion id is never removed"` (bytes unchanged). Each asserts its message and the flag file's bytes.
- [ ] Run, implement, run, mutate, then commit `feat(ops): promote-prod.sh flag rules: the unit's own path, created exclusively, removed only when ours`.

**PR 1 gate:** run `make test-ops`, get a cross-family review (Astra), then merge.

## PR 2: `arbdev.sh rehearse`

### Task 6: the rehearsal wrapper

**Files:** Modify `deploy/dev/arbdev.sh` (add `cmd_rehearse`, plus `rehearse` in `main`'s case and in the usage header). Test: `tests/deploy/arbdev-rehearse.bats`.

**Interfaces:**
- Consumes: `with_lock`, `is_active`, `server_pid`, and `HOLD_FLAG` from `arbdev.sh`.
- Produces: `arbdev.sh rehearse --approve <sha256>`. It runs `with_lock`, then refuses if `$ROOT/maintenance` exists. Next it creates `$ROOT/maintenance` exclusively, holding `{"rehearsal": "<id>", "started_at": …, "sha": <builds/current>, "digest": <sha256 of its arbitron>, "activation": <active.json .activation>, "wrapper_pid": $$}`.
- The wrapper passes its lock file descriptors to the child. On entry, `dry-run` proves the wrapper still holds both locks. `flock -n` on each lock file must fail, `wrapper_pid` must be alive, and the dry run must be that process's descendant (via `/proc/<pid>/stat` ppid chain). A marker that only survived a failed run is never enough. Then it runs `"$PROMOTE" dry-run --target dev --rehearsal <id> --approve <d> --foreground` with `ARB_DEV_ROOT`, `PORT` and `HOLD_FLAG` exported, where `PROMOTE` defaults to `$REPO/scripts/ops/promote-prod.sh` and `ARB_DEV_PROMOTE` overrides it for tests.
- After the call, the marker is cleared only when one of these holds:
  - the dry run passed;
  - it failed, and the expected build is serving (`is_active` on `builds/current`, the container running, `server_pid` exe hash) and `$ROOT/home/.arbitron/server-hold` does not exist.
- Otherwise the marker is kept and the exit is non-zero.

- [ ] Write the failing tests:
  - `"rehearse refuses when a dev marker exists"`: the existing marker's bytes are unchanged and the stub promote is not called.
  - `"rehearse holds the dev lock and the container lock while the dry run runs"`: the stub promote tries `flock -n` on both locks and records that both failed.
  - `"a passing dry run clears the marker"`.
  - `"a failure leaving the container stopped keeps the marker, so pull does nothing"`: then `arbdev.sh pull` reports `maintenance exists; skipping`.
  - `"a failure leaving the server flag keeps the marker"`.
  - `"a failure with the expected build serving and no flag clears the marker"`.
- [ ] Run, implement, run, mutate each clearing condition, then commit `feat(arbdev): rehearse: a promotion dry run under dev's locks and its own marker`.

### Task 7: `rehearse --recover <id>`

**Interfaces:** `arbdev.sh rehearse --recover <id>` runs under `with_lock`. It refuses unless the marker names `<id>`.
- If no container is running, it first requires `builds/<sha>/arbitron` (the marker's recorded `sha`) to hash to the marker's `digest`. It then starts the container with a new `start_unverified <sha>` in `arbdev.sh`: `relink current`, then compose `up -d` or `restart`, with no health request.
- Before any request, `verify_endpoint <sha>` proves that the restarted `arbitron serve` hashes to `digest` and alone owns dev's port. Only then does it call `wait_healthy` on that verified URL. `do_deploy` is not used here, because its `wait_healthy` curls `HEALTH_URL` before any endpoint check.
- **Docker's own healthcheck** (compose.yaml) sends a read-only `GET /api/v1/health` to dev's port from inside the container. The design's requirement for a stand-in is **zero writes** ("a stand-in that takes dev's port while the container is stopped: zero writes to it"), so recovery guarantees the following:
  - Before starting anything, it requires that nothing listens on dev's port in the host network namespace (`/proc/net/tcp` and `tcp6`). Otherwise it refuses, with no start and no request of any kind.
  - Recovery itself sends nothing to the port before `verify_endpoint` passes, and nothing state-changing at all.
  - A stand-in that binds after that check can receive only Docker's read-only probe. The container's server then fails to bind, so `verify_endpoint` refuses.
- It removes the server flag only when the flag's `promotion_id` equals `<id>` and its bytes are unchanged. The digest is the one the dry run journaled in `$ARB_DEV_ROOT/rehearsals/<id>/state.json`.
- It clears the marker only when the recorded build is serving and no flag is left.

- [ ] Write the failing tests:
  - `"recover with another id is refused"`.
  - `"recover after a stopped container restarts the expected build and clears the marker"`.
  - `"recover leaves a flag it did not write and keeps the marker"`.
  - `"a rehearsal failure after the stop, then pull with a newer build: the active build and container are untouched"`: `builds/current` and the docker log show no deploy.
  - `"recover with a stand-in on dev's port before it starts: zero connections, nothing started"`: a real listener process logs each connection it accepts, and the docker log shows no start.
  - `"recover with a stand-in that binds after the port check: zero writes, and recovery refuses"`: the listener logs each request line, none is a write method, and the marker is kept.
  - `"recover refuses a staged binary that does not hash to the marker's digest, before starting anything"`.
- [ ] Run, implement, run, mutate, then commit `feat(arbdev): rehearse --recover clears only once the expected build serves with no flag`.

**PR 2 gate:** run `make test-deploy`, get a cross-family review (Astra), then merge.

## PR 3: the dry run against dev

### Task 8: the dev endpoint, from the container's own server

**Interfaces:** `dev_endpoint <sha>` prints `http://127.0.0.1:<port>`. It derives the port from the listening socket of the container's `arbitron serve` process: the same `/proc` socket-inode walk as `arbdev.sh verify_endpoint`, with `ARB_PROC` for tests. The exe must hash to `builds/<sha>/arbitron`, and `GET /api/v1/health` must report that build's version. It is called again after every container start, and no request is sent before it passes.

- [ ] Write the failing tests:
  - `"a rehearsal whose address is served by a prod stand-in is refused with zero writes to it"`: a fake `/proc` where the port's inode belongs to another pid, and a request counter in the curl stub for that port, which must read 0.
  - `"a stand-in that takes dev's port while the container is stopped gets zero writes"`.
  - `"a restarted container is re-derived before any request"`: the server pid changes between starts.
- [ ] Run, implement, run, mutate, then commit `feat(ops): promote-prod.sh dry-run derives dev's endpoint from the container's server`.

### Task 9: the dev preconditions

**Interfaces:** `dev_preconditions` requires all of the following:
- the artifact and canary bindings (Tasks 3 and 4);
- `$ARB_DEV_ROOT/maintenance` naming this `--rehearsal` id;
- the container `arbitron-dev` running the expected image, with its builds mount bound to `$ARB_DEV_ROOT/builds` and its home mount (`/home/arbitron`) bound to `$ARB_DEV_ROOT/home`;
- the database: `database.path` read from dev's config (today `/home/arbitron/.arbitron/data/arbitron.db`), mapped to the host through the home mount. The file the server pid holds open must have the same device and inode, recorded in the journal;
- no server flag at `$ARB_DEV_ROOT/home/.arbitron/server-hold`;
- zero non-terminal instances (`GET /api/v1/instances`, paged to the end, every state other than `completed|failed|cancelled`).

- [ ] Write the failing tests:
  - `"an operator's server flag already present on dev is refused"`: the flag's bytes and the queue are unchanged.
  - `"a dev instance the rehearsal did not create is refused"`.
  - `"a rehearsal that finds a foreign dev marker is refused"`.
- [ ] Run, implement, run, mutate, then commit.

### Task 10: hold, observe, stop and back up (dev)

**Interfaces:** `dry_run_steps` does the following, in order:
1. `flag_create` on the dev flag.
2. Two observe-only clean sweeps, at least 10 s apart by `date +%s`. A clean sweep needs all of these:
   - no non-terminal instance;
   - a well-formed admin hold report with `held: true`, `walkers: []`, `turns: []` and `quiet: true`;
   - no children of the container's `arbitron serve` pid (from `server_pid`, not the container's init).
   - If a sweep finds a non-terminal instance, it reports the id, removes our flag, and exits non-zero. Any other unclean sweep is retried until a 10-minute timeout, which then aborts the same way.
   - It sends no pause or resume, including during cleanup.
3. `docker stop arbitron-dev`.
4. The backup: `sqlite3 "file:$db?mode=ro" ".backup $copy"`, then `PRAGMA integrity_check` (which must print `ok`).
5. Compare the copy with the stopped source: the `schema_migrations` set and the `instances` row count. Record both in the journal.

`$db` is the database Task 9 bound by device and inode. Its identity is checked again after the stop and before the backup, and a mismatch refuses.

- [ ] Write the failing tests:
  - `"an instance starting between the precheck and the hold aborts before the stop, with zero pause and resume requests"`: the curl stub counts `/pause` and `/resume` and both must be 0, and the docker log has no `stop`.
  - `"a clean close and a kept WAL both back up"`: use real sqlite3 on a temp database, once with WAL left open.
  - `"a backup source missing after the stop is refused and the path stays absent"`.
  - `"an empty instance list with a live walker, or a child of the server, is not a clean sweep"`.
  - `"a database replaced between the bind and the backup is refused"`.
- [ ] Run, implement, run, mutate, then commit.

### Task 11: start held, check, release, record

**Interfaces:** `dry_run_finish` does the following, in order:
1. Start the container and call `dev_endpoint` again.
2. Assert `GET /system/hold` shows `held: true` and `configured: true`.
3. Send one fenced write (`PUT` of the private `@lib` file `promote-probe.txt`) and require `503` with code `MAINTENANCE_HOLD`. Any other refusal fails.
4. Trigger `ARB-promote-probe`, require that its instance stays `queued`, and record its id. This is a one-script-node workflow that `dev_preconditions` creates before the hold if it is absent. The rehearsal never triggers it before the hold, so "zero non-terminal instances" still holds.
5. Record `{digest, migrations:[…]}` in `$ARB_DEV_ROOT/rehearsals/<id>.json`.
6. Remove our flag and confirm `held: false`.
7. Require the recorded instance to reach `completed` within 120 s, with one node execution of its script node in its trace. Leaving `queued` is not enough, since a cancelled run also leaves it.
8. Write `pass: true`, with the activation id and `completed_at`, to the rehearsal record.
9. Print a redacted one-paragraph summary for the books.

- [ ] Write the failing tests:
  - `"a write refused with another code fails the rehearsal"`.
  - `"a write that succeeds while held fails the rehearsal"`.
  - `"a trigger that starts while held fails the rehearsal"`.
  - `"the pass is written only after the queued instance completes with an execution"`.
  - `"a probe cancelled while queued fails the rehearsal"`.
  - `"the summary names no host, IP or home path"`: run `scripts/ops/redaction-check.sh` on it and expect it clean.
- [ ] Run, implement, run, mutate, then commit.

**PR 3 gate:** run `make test-ops test-deploy`, get Astra's review, then merge. **For real:** after HOLD-S3 is merged and deployed to dev, and dev has no non-terminal instance, run `arbdev.sh rehearse --approve <digest of main's build>`. Then journal the redacted summary.

## PR 4: the prod path, against a disposable server

### Task 12: the disposable harness

**Files:** `tests/ops/promote-disposable.bash` and `tests/ops/promote-run.bats`.

**Interfaces:**
- `disposable_up <dir>`: builds the current repo's `arbitron` once per suite into `$BATS_FILE_TMPDIR`, starts `arbitron serve` on a free port with a temp home whose config names the flag `<dir>/home/.arbitron/maintenance`, and loads three script-node workflows into it: `quick`, `sleeper` (`sleep 30`) and `waiter` (`timer_delay` 20 s).
- A `systemctl` stub whose `start`, `stop` and `show -p MainPID,ExecStart,Environment` drive that server.
- A fake `/proc` tree builder: `fake_proc <pid> exe=<path> fds=<path,…> unreadable`.
- `--target disposable:<dir>` selects these.

- [ ] Write `"the disposable server starts, answers /system/hold with configured: true, and stops"`, run it red, build the harness, run it green, then commit.

### Task 13: preconditions on a running server, and exclusive use

**Interfaces:**
- `bind_server`, which checks:
  - `/proc/<MainPID>/exe` hashes to the journal's `prev_digest`;
  - the database file held open by `MainPID` is the configured database, matched by device and inode;
  - the API answers on the unit's address.
- `exclusive_use <running|stopped>`, which checks:
  - only one unit names the binary, the config, the database or the workspace root;
  - holders of the database (including `-wal` and `-shm`) or of the workspace root: none other than `MainPID` while running, none at all while stopped;
  - any unreadable `/proc` entry fails.
- `first_promotion_gate`: `configured: false`, the running digest equal to `--first-promotion`, and the prospective flag line passing `check_flag_path`.
- `bind_rehearsal <digest>`: there must be a passing rehearsal record for exactly `<digest>`, with the current activation id and a `completed_at` later than that activation's `activated_at`.
- `exclusive_use` covers:
  - every system and user unit, loaded or not: `systemctl list-unit-files` plus `list-units --all`, for both managers. It runs `systemctl cat` on each unit and looks for the binary, config, database or workspace root;
  - each readable process's `fd/*`, `cwd`, `root` and file-backed `maps`.
- `exclusive_use` runs at five points: before the hold, before the stop, after the stop, before the backup, and before a binary rollback.
- The hold flag path, carried from PR 1's final review. `flag_path_for_unit` (PR 1) resolves a running server's config by path. Before prod uses its answer, `bind_server` also requires the following:
  - **No link inside the config's link target.** If the config is a link, its target's directories must not pass through a link either. A release directory such as `current` that was switched after the start would select another file unseen.
  - **The config looked up in the server's own view.** Resolve the config through the server's root and mount view, link target included, or refuse a config that is a link. An absolute link followed through `/proc/<pid>/root` restarts at the caller's root, so a bind mount the server sees can hide from the comparison.
  - **The flag's directory, same in both views.** The flag's parent directory must name the same device and inode in the host view and in the server's view (`/proc/<pid>/root`). A unit's `BindPaths=` over that directory would put the host flag where the server never looks.
  - **Cosmetic only:** a `/./` in the config path is refused today. Normalizing it is optional.

- [ ] Write the failing tests:
  - `"a running digest that does not match --first-promotion is refused"`
  - `"another unit naming the database is refused"`
  - `"a user unit naming the workspace root is refused"`
  - `"an installed but unloaded second service naming the database is refused"`
  - `"a second holder of the WAL is refused"`
  - `"a process with its cwd or a mapping under the workspace root is refused"`
  - `"an unreadable process entry fails the check"`
  - `"no passing rehearsal of the approved digest refuses"`
  - `"a redeploy of identical bytes invalidates the old rehearsal"`
  - `"a config link whose target passes through a switched directory link is refused"`
  - `"an absolute config link with a bind mount at its target, in the server's view, is refused"`
  - `"a bind-mounted flag directory (another inode in the server's view) is refused"`
- [ ] Run, implement, run, mutate, commit.

### Task 14: hold, pause, cascades, sweep, drain

**Interfaces:**
- `pause_manifest`: lists the non-terminal instances, paged.
- `pause_running`: pauses each running instance whose parent is not running, writing an intent first, then re-reads the subtree to record owned cascades.
- `stop_for_owner` triggers when any paused row has `paused_from_state` = `waiting`, or a webhook or timer registration, or when a pause answer was lost.
- Later promotions must see `held: true` before the first pause. The first promotion instead announces the unheld window before its first pause.
- **Delivery to the orchestrators is a gap.** The design says "announce" and "notify", but no mechanism exists, and the plan does not invent one. Before Task 14 starts, open a decision request: "how promote-prod.sh tells the orchestrators (first-promotion announcement, release report)". Until it is answered, the script writes `$PROMOTE_ROOT/<id>/notify.md`, records it in the journal, and prints its path on exit. No task claims delivery.
- `sweep_new_running`: every 5 s, pauses anything newly `running`, in the same way.
- `drain`: two clean sweeps at least 10 s apart by `date +%s`. A clean sweep means:
  - the hold report reads `walkers: []`, `turns: []` and `quiet: true`, plus `held: true` on every promotion but the first;
  - every owned pause is still `paused`;
  - `MainPID` has no children.
- The drain times out after `PROMOTE_DRAIN_TIMEOUT` (default 1800 s).

- [ ] Write the failing tests:
  - `"a waiting instance paused by a cascade stops for the owner, resuming only our own pauses"`.
  - `"a lost pause answer stops for the owner"`.
  - `"an operator pause is left alone and listed"`.
  - `"two sweeps less than 10 s apart do not count"`: `sleep` is stubbed to return at once.
  - `"a drain timeout leaves everything paused and the flag in place"`.
  - `"the first promotion drains with configured: false, and its timeout report says admission was not fenced"`.
  - `"a later promotion that is not held refuses before any pause"`.
  - `"an instance that starts running during the drain is paused by the 5 s sweep"`.
- [ ] Run, implement, run, mutate, commit.

### Task 15: stop, back up, reconcile, swap, post-swap, rollback

**Interfaces:**
- `stop_backup`: the step-5 sequence from the design, including the reconciliation by instance id. On the first promotion only, it also writes the config line while the unit is stopped and keeps `config.yaml.prev-<id>`.
- `swap`: copy the new binary, hash it, rename it into place, start the unit, and wait for health (`PROMOTE_HEALTH_TIMEOUT`, default 120 s).
- `post_swap`: the step-7 list from the design.
- `rollback`: the step-9 branches. When no migration ran, restore `arbitron.prev-<id>` and verify it. Otherwise stop in `needs_owner` with the unit stopped and the flag present.

- [ ] Write the failing tests:
  - `"a migration ran and the swap failed: the script stops, nothing is restored"`: the database bytes are unchanged since the swap, and the phase is `needs_owner`.
  - `"no migration ran and the swap failed: the binary is rolled back"`.
  - `"a held trigger and a webhook receipt during the swap are kept and step 7 passes"`.
  - `"an old binary that restarts unheld after a rollback: needs_owner"`.
  - `"a queued run that starts and finishes between the final sweep and the stop is reported by id"`.
- [ ] Run, implement, run, mutate, commit.

### Task 16: resume, clear, watch

**Interfaces:**
- `release` does the following, in order:
  1. Write the watch baseline and arm the watch (journal `.watch.armed`).
  2. Write the cutoff.
  3. Resume owned pauses deepest first, each re-read with its intervention history.
  4. Check every manifest instance against its prior state. Paused-by-others stays paused.
  5. Run `flag_remove_own` and confirm `held: false`.
  6. Write `notify.md`: anything left for the owner, the step-5 reconciliation, and every awaited parent whose child became terminal during the pause. Delivery is as the decision request opened before Task 14 answers.
- `watch`: resumable from the journal.
  - A duplicate is two new executions of one node whose intervals overlap, or two walker registrations for one instance. Same-second boundaries are ambiguous.
  - It reports hourly until every manifest instance has passed a node boundary or ended, or the owner closes it (`watch --close`).

- [ ] Write the failing tests:
  - `"an operator claim of a cascade-paused child is listed, not resumed"`.
  - `"a release with nothing to resume and one queued instance that finishes at once: the watch still covers it"`.
  - `"two short overlapping executions are reported as a duplicate"`.
  - `"two walker registrations for one instance are reported as a duplicate"`.
  - `"a webhook wait and a timer wait that predate the promotion survive and fire after release"`.
  - `"a manifest instance whose state changed by someone else is listed and left alone"`.
  - `"the watch persists and resumes after a restart until every instance passed a node boundary"`.
  - `"death just after the flag's removal with nothing resumed: the cutoff is on disk and recovery keeps the released state"`.
- [ ] Run, implement, run, mutate, commit.

### Task 17: recover

**Interfaces:** `recover` follows the design's table, row for row. It observes first: the unit's state, the running digest, the flag and its id, the live migration set, and each instance named by an outstanding intent. Then it acts only as the matching row says. Anything else goes to `stop_for_owner`.

- [ ] Write the failing tests:
  - `"recovery whose observations match no row makes zero service actions"`: cover another binary, a missing own flag, and no config line yet.
  - `"recover after a swap with the config changed and the old flag present: zero service calls"`.
  - `"after the cutoff with the journal's own flag in place but the server held by another flag path: zero resume calls"`.
  - `"recovery after death mid-install and after a sent but unrecorded resume: no repeated resume"`.
  - `"recover given a plausible prod journal: zero service, flag and instance changes"`.
- [ ] Run, implement, run, mutate, commit.

**PR 4 gate:** run `make test-ops`, get Astra's review, then merge.

## Order and dependencies

- PR 1 comes first, and both PR 2 and PR 4 build on it.
- PR 3's code needs PRs 1 and 2. Its real run on dev needs HOLD-S3 (the write fence) merged and deployed to dev.
- PR 4 is independent of PRs 2 and 3.
- Prod use is out of scope: it waits for the change-set version, its dev rehearsal, and the exclusive-window decision request.
