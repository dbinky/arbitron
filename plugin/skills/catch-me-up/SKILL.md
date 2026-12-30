---
name: catch-me-up
description: Report where a project stands from its ledger, open pull requests and runs, then recommend the next actions
---

# Catch me up

Use this skill to read a project's written record and report where it stands
and what to do next. It reports and recommends only: it starts, retries and cancels nothing,
and it writes nothing to the ledger.

## When to use

- Returning to a project after time away.
- Before an orchestrator check-in.

## Find the ledger

Read the project's methodology doc first and use the ledger paths it names. A
project may keep its books somewhere else (see
[extensions.md](https://github.com/dbinky/arbitron/blob/main/docs/method/extensions.md)).
Only when the methodology doc names no location, fall back to the layout in
[ledger.md](https://github.com/dbinky/arbitron/blob/main/docs/method/ledger.md):

- Status page: `docs/state/orchestrator/STATUS.md`
- In-flight list: `docs/state/orchestrator/inflight.md`
- Journal: `docs/state/orchestrator/journal/`, one file per day
- Epics record: `docs/state/epics.md`
- Decision requests: `docs/decision-requests/`
- Decision records: `docs/decisions/`

If a book is missing, say so in the report instead of guessing what it held.

## What to read, in order

1. STATUS, the status page.
2. The in-flight list.
3. The newest journal entries.
4. Open decision requests, in the format described in
   [decision-requests.md](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md).
5. Open pull requests, with
   `gh pr list --limit 200 --json number,title,url,statusCheckRollup`.
6. Runs, with `arb instance list`, then `arb instance get <instance-id>` for
   each run that is in flight, failed or named in the books.

Both lists have limits: `gh pr list` stops at its `--limit`, and
`arb instance list` returns a single page of at most 500 runs. When a list
comes back full, say that the list may be cut off.

Any memory you keep about the project is a hint to check, not a source: the
written record wins. Where the books disagree with the pull requests or the
runs, report both and say which is newer.

## The report

Write these five sections, in this order. Keep every section; write "Nothing"
under one that is empty. If a source could not be read, say so in the section
it would have filled.

```markdown
## Where it stands

<The goal, the current epic or step, and what changed since the last
journal entry the reader is likely to have seen.>

## Waiting on the owner

<Each open decision request with its link, the question, the recommendation
and when its default takes effect, if it has one.>

## In flight

<Each run, with its id, workflow, state and start time, and each open pull
request, with its link and check status.>

## Blocked

<What cannot move, why, and what would unblock it.>

## Next actions

<The recommended actions, most important first, and who would take each.>
```

## Limits

This skill starts, retries and cancels nothing: it recommends those actions
under Next actions and leaves them to the owner or the orchestrator. It also
writes nothing to the ledger; the orchestrator is the one writer of the books.
