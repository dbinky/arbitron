---
slice: METHOD-P7-pause-skill
title: The plugin's pause skill holds, drains, resumes only its own pauses and releases, by a hold key
root_test: tests/arb/plugin-skill-pause.bats:the pause skill file loads and names the hold the seven steps and resume before release
entry_point: plugin/skills/pause/SKILL.md
depends_on: [METHOD-P1-goal-skill, METHOD-A1-instance-get-parent, METHOD-A6-hold-and-dismissed-flags]
scope_paths: [plugin/skills/pause/, tests/arb/plugin-skill-pause.bats, docs/slices/METHOD-P7-pause-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P7-pause-skill

The idea doc (§4.3) defines the `pause` skill: the maintenance flag and pause
protocol, that is pause with a hold key, drain, act, resume each run whose
current pause still carries the key (decision 0134), report the runs it
leaves untouched, and reconcile. The protocol is `docs/method/shared-server.md`
("The maintenance hold"): the flag file `~/.arbitron/maintenance`, written as
JSON with who wrote it and why; while it exists nobody triggers, retries,
pauses, resumes or cancels a run, except that the session that wrote the flag
pauses runs as its hold requires and resumes exactly the runs it paused
before it removes its flag, whether the hold is a promotion's or a session's
own (decision 0149); a drain is quiet only after two consecutive
sweeps at least ten seconds apart; and the other sessions are told when the
flag is removed. A promotion is not this skill's (below). A session's own
hold, which is this skill's, resumes with its hold's key while its flag
still stands, then removes the flag and tells the other sessions. The skill turns that into
steps and links the page rather than restating its rules.

The skill is for a session's own maintenance: a change that needs a quiet
server and that the session makes itself. It takes the hold only when no flag
exists, and it never removes a flag another session wrote. An Arbitron
promotion is not this skill's: promotion belongs to the session that owns it,
which follows the promotion protocol in `docs/method/shared-server.md` (no
session restarts the server outside it), so the skill tells the session to
ask the session that owns promotion instead. The plugin's maintenance hook
(METHOD-P10) is a guard, not the rule: it blocks the run actions it
recognizes while a flag exists, and the skill keeps the rule whether or not a
call would be recognized.

## The hold key

Decision 0134 gives the skill server-checked ownership. At Hold the skill
makes a key unique to this hold (the session's name, the UTC time and a
random suffix) and writes it into the flag as `"hold"`. Every pause it makes
is `arb instance pause <id> --hold <key>`, which pauses only a run that is
running or waiting, stores the key with that pause, and otherwise fails as
not running and changes nothing; so a successful call is a pause the skill
made, never a claim of someone else's. Every resume is
`arb instance resume <id> --hold <key>`, which restores the run only while
its current pause still carries that key, checked in the same write. Anything
that takes the run out of that pause clears the key (another pause or
resume, a failure, a cancellation), and the resume then fails with the
not-paused conflict and changes nothing: the skill reports that run as left
untouched and never resumes it another way. The key
is the evidence of ownership; the skill's record only says which runs to
try.

Pausing cascades in the engine. A keyed pause stores the hold key with the
named run's pause and with every running, waiting or queued descendant the
cascade actually pauses. The cascade also records its marker and the restore
state on each newly paused descendant. An already paused descendant keeps its
existing key, marker and restore state, and receives no key from the new
cascade. A keyed resume restores the named run and descendants from its
cascade only while each run's own current pause still carries the key,
checked in the same database write that restores that run. The skill never
resumes an earlier pause, even if its marker names the same ancestor. A
descendant paused from the queue goes back to the queue. The keys persist in
the database across a server restart. The cascade is best-effort: if the
engine cannot read or write a descendant, the named run is still paused and
that descendant may stay active.

## What the skill can see

`arb` shows runs only as listings read page by page, and runs move between
states while the pages are read, so a sweep is an observation, not a
complete inventory. Each sweep reads `arb instance list --include-dismissed`
with `--state running`, then `waiting`, `paused` and `queued`, page by page
(`--limit`, at most 500 rows, and `--offset`) until a page comes back empty;
`--include-dismissed` keeps every page exact (decision 0134). The skill needs
a caller that can see every run (local mode, or an admin). If a page cannot
be read the sweep has failed: the skill pauses nothing from it, does not
count it toward the drain, and ends the maintenance work. If the failure comes
before Act it abandons the change; after Act the change is already made. In
both cases, as long as Resume has not begun, it goes on to keyed Resume
and Release for every run on its record, and reports what it could not
read. A sweep that fails during Reconcile, after Resume and Release, changes
nothing: the skill reports its observations as incomplete and keeps the
resume outcomes it recorded.

A run's parent comes from `arb instance get`, which shows
`parentInstanceId` when the caller can view the parent (METHOD-A1), and
fails rather than omit it when the parent check fails (decision 0140). If
that read fails, the skill cannot tell a child from a top-level run: it pauses
nothing more, stops, and reports the run whose parent it could not check,
then goes on to Resume and Release for what it has already paused.

## Pause

Pause works from one sweep. It takes the running and waiting runs parents
first, following `parentInstanceId`, and otherwise oldest first by
`createdAt`. The order is a courtesy, not a safeguard: before each pause the
skill reads the run and each of its ancestors again with `arb instance get`
and calls `arb instance pause <id> --hold <key>` only if the run is still
running or waiting and has no paused ancestor. A run an ancestor's cascade
holds is left to that ancestor. The skill adds the run's id to the flag's
`"paused"` array before it calls, marked unconfirmed, so a lost response
never leaves a pause it may have made off the record: the keyed write lands
before the response does. A success marks the entry confirmed; a call that
fails as not running removes it, since nothing was paused; any other error,
such as a server error or a lost response, keeps it unconfirmed. Resume
tries every entry with the same key: an unconfirmed entry whose keyed resume
is refused is reported as a pause the skill could not confirm and found no
pause of its own on. A queued run is not paused directly: a queued run with no
paused ancestor stays queued, and a queued descendant of a run the skill
pauses is held by that run's cascade and goes back to the queue when the run
resumes. A run already paused when the skill first finds it is not the
skill's and is left alone.

The skill does not assume the server holds its queue: the server starts
nothing from its queue under the flag only when it is configured to read
the flag (`queue.holdflagpath`), and `arb` cannot tell whether it is. So a
queued run may start during the hold, and every drain sweep, and one more
sweep right after Act, pauses and records any run it finds running or
waiting, as above.

## Drain

The drain is two consecutive sweeps at least ten seconds apart, each read
in full, that observed no run running or waiting, the same sets of paused
and queued runs, and the same state for every run. A sweep that observes a
run running or waiting pauses it as above, and the count starts again. A
run found running or waiting under a paused ancestor on two consecutive
sweeps is one the cascade missed: the skill does not pause it (its pause
would not be the ancestor's, and resuming it would start it under a paused
ancestor), so the drain cannot complete. The skill then abandons the change
without acting, goes on to Resume and Release for the runs it paused, and
reports that run with its `parentInstanceId` as active under a paused
ancestor. That
is what the skill observed, not a guarantee: it cannot see the server's
walkers, interactive turns or child processes, nor a run that changed state
between two pages. A change that needs more than that, such as a restart or
a binary swap, or a change that cannot tolerate a run starting part way
through, needs the server's queue held and its hold report read, which is a
promotion, so the skill stops and asks the session that owns promotion
instead.

## Act

Act reporting states only what the reads show. The skill keeps the sweep
taken just before Act and the one taken just after it, with the time of
each, and reports every run whose observed state differs between them, as
a change observed between those two times, ran during the change or
finished during the change only in that sense: a change may have happened
before Act began or after it ended. A run that disappeared from the active
listings is read with `arb instance get`; if it is not shown in a terminal
state it is reported as not accounted for.

## Resume and Release

The skill resumes while its own flag still stands, as a promotion does, so
no other session can begin a hold until it is done (decision 0149); the
maintenance hook lets each of these resumes through because it carries the
flag's own hold key (decision 0153, METHOD-P10).
Resume reads the `"paused"` list and the key from its own flag and calls
`arb instance resume <id> --hold <key>` for each listed run, most recently
recorded first. Before each call it checks that the flag is still its own,
by the key under `"hold"`. If the flag is gone or carries another key, the
skill resumes nothing more: it reports which entries are still pending
under its key and goes on to Release. Another hold cannot claim those runs,
because a keyed pause only pauses a run that is running or waiting, and the
key check makes each later resume restore only the skill's own pause. A run the server restores is reported as resumed. A run whose
resume fails is left untouched, and the skill never resumes it another way.
It reports that the server refused the keyed resume, with the error `arb`
returned, and the state a follow-up `arb instance get` confirms, and
nothing more: the conflict says only that the run's current pause does not
carry the key, not what cleared it. It names a cause only when that read
establishes one, such as a terminal state. Any other error, such as a
server error or a lost response, leaves the outcome unknown, since the
skill's own pause may still be in place, and the report says so. Release
then removes this session's flag, only if it still carries the skill's key,
and tells the other sessions, naming any entries still pending under its
key and every run left untouched. It acts through
`arb` only: `arb instance list`, `arb instance get`, `arb instance pause`
and `arb instance resume`.

## Reconcile

Resume can succeed for the named run while a descendant's restore fails, so
afterwards the skill sweeps once more, lists the runs still paused, and
reports each one that is a descendant of a run it resumed with its observed
state and its `parentInstanceId`. It infers nothing about whose pause it is:
a descendant may hold an earlier keyed pause of its own, which a parent's
resume leaves in place (METHOD-A5). It never resumes them; a recorded run
was already tried once at Resume. If its sweep fails, it reports its
observations as incomplete and keeps the resume outcomes already recorded.
It journals every run it left untouched and why.

## How the slice is tested

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/pause/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set:
the idea doc's §9 step 6 notes the shipped skills already default to `arb`,
and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist;
`--hold` (METHOD-A6) and `--include-dismissed` (METHOD-A6) are real flags
once those slices are merged. This slice runs only after the 0120 gate
change, METHOD-A1 and METHOD-A6 are merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-pause.bats:the pause skill file loads and names the hold the seven steps and resume before release`
  in a new file `tests/arb/plugin-skill-pause.bats`, which `load`s `plugin_skill` and `cd`s to the
  repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the pause skill file loads and names the hold the seven steps and resume before release" {` runs `[ -f plugin/skills/pause/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/pause/SKILL.md`, and then
  requires `skill_front_matter "$f" name` to print `pause` and the
  description to mention the maintenance flag; calls `assert_links "$f"
  docs/method/shared-server.md`; `assert_has` for `~/.arbitron/maintenance`,
  `arb instance list`, `arb instance pause`, `arb instance resume` and
  `arb instance get`;
  `assert_sections_in_order "$f" Hold Pause Drain Act Resume Release Reconcile`;
  `assert_has` for `"paused"`, `"hold"`, `--hold`, `--include-dismissed`,
  `parentInstanceId`, `createdAt`, `--state`, `--offset`,
  `until a page comes back empty`, `parents first`,
  `a courtesy, not a safeguard`, `no paused ancestor`, `not accounted for`,
  `goes back to the queue`, `an observation, not a complete inventory`,
  `a change observed between those two times`,
  `the session that owns promotion`, `queue.holdflagpath`,
  `ran during the change`, `finished during the change`,
  `the sets of paused and queued runs`,
  `while its own flag still stands`, `most recently recorded first`,
  `left untouched`, `never resumes it another way`,
  `refused the keyed resume`, `outcome unknown`, `infers nothing`,
  `unconfirmed`, `ends the maintenance work`, `Resume has not begun`,
  `still pending under its key`,
  `best-effort`, `the cascade missed`, `abandons the change`,
  `could not check`, `terminal`,
  `never removes a flag another session wrote` and `never resumes them`;
  `assert_lacks` for `updatedAt` and `ambiguous` (the hold key replaces both
  checks); and `assert_no_mcp_tool "$f"`. If `plugin_skill.bash` has no
  `assert_lacks`, the test fails explicitly on a match for each, as
  `if grep -qF -- updatedAt "$f"; then echo "found updatedAt"; return 1; fi`
  (a bare `! grep` does not fail a Bats test under errexit).
- [ ] Run `bats tests/arb/plugin-skill-pause.bats` and confirm the root test fails.

## Task 2: Write the skill

- [ ] Write `plugin/skills/pause/SKILL.md`: when to use it (a session's own
  change that needs a quiet server; an Arbitron promotion is asked of the
  session that owns promotion instead, as is any change that needs a proven
  quiet server); Hold (only when no flag exists, write the flag as JSON with
  who, why, a new hold key under `"hold"` and an empty `"paused"` array;
  never remove a flag another session wrote); Pause (one sweep of the four
  listings with `--include-dismissed`, `--state` by `--state` and page by
  page until a page comes back empty; the running and waiting runs parents
  first by `parentInstanceId` from `arb instance get`, then oldest first by
  `createdAt`, an order that is a courtesy, not a safeguard; re-read each
  and its ancestors with `arb instance get`, call
  `arb instance pause <id> --hold <key>` only if it is still running or
  waiting and has no paused ancestor, adding its id to the flag's
  `"paused"` array, marked unconfirmed, before the call, marking it
  confirmed on success, removing it when the call fails as not running, and
  keeping it unconfirmed on any other error; a failed sweep ends the work
  and goes on to keyed Resume and Release; stop and report a run
  whose parent it could not check, pausing nothing more; a queued run is not
  paused directly, and a queued descendant of a paused run goes back to the
  queue when it resumes); Drain (the sweeps above, an observation, not a
  complete inventory, comparing the sets of paused and queued runs and every
  run's state; pause and record any run observed running or waiting with no
  paused ancestor; a run running or waiting under a paused ancestor on two
  consecutive sweeps is one the best-effort cascade missed, so the skill
  abandons the change, resumes its own pauses and releases, and reports that
  run with its `parentInstanceId`; stop and ask the session that owns promotion if the change needs the server's
  walkers, turns or child processes quiet, or its queue held); Act (the
  change itself, then one more sweep that pauses and records any run
  observed running or waiting, and a report of each state change observed
  between the sweeps before and after Act, as a change observed between
  those two times, with any run not accounted for); Resume (while its own
  flag still stands, read the `"paused"` list and the key, then
  `arb instance resume <id> --hold <key>` for each listed run, most
  recently recorded first, checking before each call that the flag still
  carries its key; if it does not, resume nothing more, report the entries
  still pending under its key and go on to Release; a run whose resume fails is left untouched and
  the skill never resumes it another way; it reports that the server
  refused the keyed resume, with the error and the state a follow-up
  `arb instance get` confirms, names a cause only when that read
  establishes one, and on any other error reports the outcome unknown); Release
  (remove this session's flag only if it still carries the skill's key, and
  tell the other sessions, naming any entries still pending and every run
  left untouched); Reconcile (one more sweep; list each descendant of a
  resumed run that is still paused with its observed state and
  `parentInstanceId`, inferring nothing about whose pause it is, never
  resuming them; a failed sweep here is reported as incomplete observations
  and keeps the recorded resume outcomes; journal every run left untouched
  and why).
- [ ] Run `bats tests/arb/plugin-skill-pause.bats` and `go test ./samples/ -count=1`; both pass.
