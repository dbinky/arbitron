---
name: pause
description: Take the maintenance flag, pause and drain runs, make your own change, then resume only your own pauses and release
---

# Pause

Use this skill for a session's own change that needs a quiet server. The
protocol is
[shared-server.md](https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md)
("The maintenance hold"); follow that page. Act on the server only through
`arb instance list`, `arb instance get`, `arb instance pause` and
`arb instance resume`. You need a caller that can see every run (local mode, or
an admin).

An Arbitron promotion is not this skill's: ask
the session that owns promotion instead, and never restart the server yourself.
Ask it too for any change that needs a proven quiet server, such as a restart
or a binary swap, that cannot tolerate a run starting part way through, or that
needs the server's walkers, turns or child processes quiet, or its queue held.
This skill only observes listings, so it can prove none of that.

## Hold

1. Take the hold only when no flag exists at `~/.arbitron/maintenance`. If one
   exists, stop. The skill never removes a flag another session wrote.
2. Make a hold key unique to this hold: the session's name, the UTC time and a
   random suffix.
3. Create the flag so that the write fails if the file already exists. It is
   JSON with who wrote it, why, the key and the list of your pauses:

   ```json
   {"who": "<session>", "why": "<change>", "hold": "<key>", "paused": []}
   ```

The key under `"hold"` is your evidence of ownership. The `"paused"` list only
says which runs to try. Keep the file valid JSON through every update.

Keep your own copy of the pause record, the same entries as `"paused"`, in your
session. Before each flag update, each pause and Act, read the flag and check
that it still carries your key under `"hold"`. If the flag is gone or carries
another key, do not write the flag, pause or make the change: go on to Resume
and Release, and report every entry in your copy as still pending under your
key. If Act has already happened, report that too.

## Pause

A sweep reads `arb instance list --include-dismissed` with `--state` set to
`running`, then `waiting`, `paused` and `queued`, each page by page with
`--limit` (at most 500) and `--offset` until a page comes back empty. Runs move
while the pages are read, so a sweep is an observation, not a complete inventory.

A sweep with a page that cannot be read has failed. Pause nothing from it, do
not count it toward the drain, and report what you could not read. A failed
sweep ends the maintenance work: before Act, abandon the change; after Act, the
change is already made. In both cases, if Resume has not begun, go on to keyed
Resume and Release for every run on the record.

Take the running and waiting runs of one sweep parents first, following
`parentInstanceId` from `arb instance get`, and otherwise oldest first by
`createdAt`. The order is a courtesy, not a safeguard. For each run:

1. Read the run and each of its ancestors again with `arb instance get`. If a
   parent cannot be read, you could not check whether the run is a child: pause
   nothing more, stop, report that run, and go on to Resume and Release for
   what you have paused. This holds for any failed `arb instance get`, for the
   run itself or an ancestor, while ordering or just before a pause, since the
   server fails a run's own read when it cannot check its parent. If this is
   before Act, abandon the change.
2. Go on only if the run is still running or waiting and has no paused ancestor.
   A run that an ancestor's cascade holds is left to that ancestor.
3. Add it to the flag's `"paused"` list, marked unconfirmed, before the call:
   `{"id": "<id>", "confirmed": false}`.
4. Call `arb instance pause <id> --hold <key>`.
5. On success, mark the entry confirmed. If the call fails as not running,
   remove the entry: nothing was paused. On any other error, such as a server
   error or a lost response, keep it unconfirmed.

A queued run is not paused directly. With no paused ancestor it stays queued. A
queued descendant of a run you pause is held by that run's cascade and
goes back to the queue when the run resumes. A run already paused when you
first find it is not yours; leave it alone.

Do not assume the server holds its queue. It does so only when configured to
read the flag (`queue.holdflagpath`), and `arb` cannot tell whether it is. A
queued run may start during the hold.

## Drain

The drain is two consecutive sweeps at least ten seconds apart, each read in
full, that observed no run running or waiting and, between the two,
the sets of paused and queued runs unchanged, with the same state for every
run.

A sweep that observes a run running or waiting with no paused ancestor pauses
and records it as above, and the count starts again.

The cascade is best-effort. A run found running or waiting under a paused
ancestor on two consecutive sweeps is one the cascade missed. Do not pause it:
the pause would not be the ancestor's, and resuming it would start it under a
paused ancestor. The drain cannot complete, so the skill abandons the change
without acting, goes on to Resume and Release for the runs it paused, and
reports that run with its `parentInstanceId` as active under a paused ancestor.

## Act

1. Keep the sweep taken just before the change, with its time.
2. Make the change.
3. Sweep once more, pause and record any run observed running or waiting as
   above, and keep this sweep and its time.

Report every run whose observed state differs between those two sweeps as
a change observed between those two times. Say a run ran during the change or
finished during the change only in that sense: it may have changed before the
change began or after it ended. Read a run that disappeared from the active
listings with `arb instance get`; if it is not shown in a terminal state, report
it as not accounted for.

## Resume

Resume while its own flag still stands, so that no other session can begin a
hold before you are done. Read the `"paused"` list and the key from your flag,
and take the entries, confirmed and unconfirmed, most recently recorded first.
If the flag is no longer yours, take the entries from your own copy only to
report them.

Before each call, check that the flag still carries your key under `"hold"`. If
the flag is gone or carries another key, resume nothing more, report the entries
still pending under its key, and go on to Release. Otherwise call
`arb instance resume <id> --hold <key>`. The server restores the run only while
its current pause still carries your key.

- Success: report the run as resumed.
- The server answers with a conflict: the run is left untouched, and the skill
  never resumes it another way. Report that the server
  refused the keyed resume, with the error
  `arb` returned and the state a follow-up `arb instance get` confirms. The
  refusal alone does not establish that your key is gone (a run held by an
  ancestor's cascade is also refused), so name a
  cause only when that read establishes one, such as a terminal state. For an
  unconfirmed entry, say it was a pause you could not confirm. Say you found no
  pause of your own on it only when that read establishes it; otherwise report
  the refusal and the observed state, and leave ownership uncertain.
- Any other error, such as a transport or server error or a lost response:
  report the outcome unknown, since your pause may still be in place, and never
  resume the run another way.

## Release

Remove the flag only if it still carries your key. Then tell the other sessions,
naming any entries still pending under your key and every run left untouched.

## Reconcile

A resume can succeed for the named run while a descendant's restore fails. Sweep
once more and report each descendant of a run you resumed that is still paused,
with its observed state and `parentInstanceId`. The skill infers nothing about
whose pause it is, since a descendant may hold an earlier one of its own, and
never resumes them.

If this sweep fails, report your observations as incomplete and keep the resume
outcomes already recorded. Journal every run left untouched and why.
