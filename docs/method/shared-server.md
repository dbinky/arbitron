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

- nobody triggers, retries, pauses, resumes or cancels a run — not an
  orchestrator, not a dispatcher, not a watch — except that the session that
  wrote the flag pauses runs as its hold requires and resumes exactly the
  runs it paused before it removes its flag, whether the hold is a
  promotion's or a session's own (below; decision 0149);
- paused runs are expected, and a watch only observes and journals;
- where the server is configured with `queue.holdflagpath` naming this flag,
  it starts nothing from its queue, and schedules, webhooks and direct
  triggers enqueue without starting; an explicit resume is the one exception.
  Prod does not name it yet: the first promotion adds it
  (docs/designs/2026-12-09-promote-prod.md, "The first promotion"). Until
  then the hold binds only the callers that check the flag, and a run already
  queued can still start.

The flag is a file on disk, so the hold survives the restart in the middle of
a promotion and lasts until the promotion removes it.

A promotion, under the flag, in order: pause every running instance and record
the state each had; drain until two consecutive sweeps at least ten seconds
apart are quiet — the hold report lists no active walkers and no active turns,
and no instance has changed state for ten seconds — and every owned pause is
still paused and the server process has no children; back up the database;
swap the binary; run the read-only checks that only ever run against that
server; apply the workflow and library change set; resume exactly the
instances it paused, children before their waiting parents; then remove the
flag and tell the other sessions.

A session's own hold, through the plugin's `pause` skill, ends in the same
order as a promotion: it resumes the runs it paused while its flag still
stands, then removes the flag and tells the other sessions (decision
0149). It pauses each run with its hold's key
(`arb instance pause <id> --hold <key>`) and resumes each run it paused
with the same key (`arb instance resume <id> --hold <key>`). The server
restores a run only while its pause still carries that key, checked in the
same write, so a run someone else has paused or resumed since is left as it
is and the skill reports it instead of resuming it (decision 0134; the
`--hold` flags ship with METHOD-A6).

A rollback before real work resumes restores the old binary only when the new
build ran no migration, with the flag still in place. A promotion that ran a
migration and then failed does not restore the database: it stops in
`needs_owner` with the server stopped and held and everything paused, keeps
the backup and the old binary, and leaves the decision to the owner. Database
restoration is never automatic.

**No session restarts the server outside that protocol.** A project that needs
a fix deployed asks the session that owns promotion, and does not reach for the
service manager itself.

[`scripts/ops/promote-prod.sh`](../../scripts/ops/promote-prod.sh) is
Arbitron's reference script for the protocol, and
[the promotion design](../designs/2026-12-09-promote-prod.md) is the design it
follows. The full promotion path is not implemented in the version in the tree:
`run`, `recover` and `watch` end by refusing as not implemented against the
disposable target, and any production target refuses even earlier, until the
exclusive window (the database-owner lock and the promotion-token fence) is
deployed. What is implemented is the dev dry run: it takes the hold, drains,
stops and backs up dev, then starts it held and checks the hold report, a
refused fenced write, a queued trigger and the release. The disposable tests
exercise that harness and its prerequisite helpers — the journal, the artifact
and canary bindings, the flag's path and its exclusive create and remove, the
checks that bind the running server, and the exclusive-use checks — against a
throwaway server and stubs. They do not drive the full `run`, `recover` and
`watch` path.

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
