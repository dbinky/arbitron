# Several projects on one server

A server usually runs work for more than one project: several orchestrator
sessions, several workflow sets, and often one model gateway they all share.
The method's rule is that each project counts and minds its own share, and no
session acts on the server outside the ones that own it.

## Two counts, kept apart

[cycle.md](cycle.md#capacity) states the rule:

- **Run slots are counted per project.** A dispatcher counts only its own
  project's runs, for example by workflow prefix or by a launch token it passes
  into each run, and keeps to its own share. Another project's runs do not
  consume your share; each project owning its own count is what keeps one
  project from starving the rest. Leave a little room for hand-triggered work.
- **Gateway load is counted across every project using that gateway.** A shared
  model gateway is not a per-project resource. Counting only your own runs
  cannot show what it has left, so count every project's load before
  dispatching gateway-heavy work.

Run slots and gateway capacity are separate limits. A dispatch needs room under
both.

## Admission before triggering

A dispatcher reserves before it triggers, and the reservation is the record
that grants the slot. The reservation carries a token, the run is started with
that token as one of its inputs, and the reservation is released by one
automatic rule: only when its bound run is terminal, ended after the
reservation was written, and no retry is pending. Until then it holds its
place, including across a session restart.

Arbitron's reference implementation is
[`scripts/arb/lib/arb-admission.sh`](../../scripts/arb/lib/arb-admission.sh).
It keeps one record under a lock, reserves a token with `--reserve`, sweeps
with `--sweep`, restores a reservation before a retry with `--restore`, and
takes a reservation by hand only with `--release`, checked against the
generation `--sweep` reported. Its count is the larger of the record's live
reservations and the runs the server reports as active, so a stale server read
can never admit more work than the record allows. It starts nothing itself, so
it reads no maintenance flag: its callers check the hold.

## The maintenance hold

The hold is one flag file, `~/.arbitron/maintenance`, written as JSON with who
wrote it and why. While it exists:

- nobody triggers, retries, resumes or cancels a run — not an orchestrator, not
  a dispatcher, not a watch;
- paused runs are expected, and a watch only observes and journals;
- the server itself starts nothing from its queue, and schedules, webhooks and
  direct triggers enqueue without starting. An explicit resume is the one
  exception.

The flag is a file on disk, so the hold survives the restart in the middle of
a promotion and lasts until the promotion removes it.

A promotion, under the flag, in order: pause every running instance and record
the state each had; drain until two consecutive sweeps show no active walker,
no in-flight state write, no running node execution and no child process; back
up; swap the binary; run the read-only checks that only ever run against that
server; apply the workflow and library change set; resume exactly the
instances it paused, children before their waiting parents; then remove the
flag and tell the other sessions. A rollback before real work resumes restores
the binary and, if a migration ran, the database backup, with the flag still in
place.

**No session restarts the server outside that protocol.** A project that needs
a fix deployed asks the session that owns promotion, and does not reach for the
service manager itself.

[`scripts/ops/promote-prod.sh`](../../scripts/ops/promote-prod.sh) is
Arbitron's reference implementation of the protocol, with the design it follows
in [the promotion design](../designs/2026-12-09-promote-prod.md). The version in
the tree is build-only: `run` and `recover` against the production target
refuse until the exclusive window (the database-owner lock and the
promotion-token fence) is deployed, and the disposable target exists for the
tests that drive the full path against a throwaway server.

### Agreed, and not built yet

Two pieces of the hold are agreed but not yet shipped, and a promotion plan
should treat them as missing:

- **The write fence.** While held, only the token named in the flag may write
  workflows or libraries. [HOLD-S3-fence](../slices/HOLD-S3-fence.md) plans it;
  it is not implemented, and library writes do not consult the hold today.
  Until it ships, a promotion cannot prove that no other writer acted between
  its snapshot and its rollback. The rollback safety that depends on the fence
  is therefore not yet a property of the server.
- **The configured flag path.** The server enforces the hold only when its
  config names the flag path. An install that does not set it is held by
  cooperating sessions alone, and the first promotion is the one that adds the
  path. Until then the pause sweep is the only fence.

## One owner per live shared file

A live shared workflow or an `@lib` library file has one owning project, and
only that project changes it. Changes reach it through a merged pull request,
never by hand on a running server; on a shared server they reach it through
promotion. The reason is not tidiness: `@lib` files are read at run time, not
copied into an instance, so a broken edit breaks every workflow that references
it, including runs already in flight.
