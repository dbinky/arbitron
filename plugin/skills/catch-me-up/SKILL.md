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
6. Runs, with
   `arb instance list --include-dismissed --limit 500 --offset 0`, then
   `arb instance get <instance-id>` for each of this project's runs that is in
   flight, failed or named in the books.

Both lists have limits. `gh pr list` stops at its `--limit`: when it comes
back full, say that the list may be cut off.

`arb instance list` returns one page of at most 500 runs, and dismissed runs
are removed after the page is cut, so without `--include-dismissed` a cut-off
page can look short. Keep paging until a page holds fewer than 500 runs,
raising `--offset` by 500 each time. If you stop earlier or a page fails,
say that run coverage is incomplete. Leave a run marked dismissed out of the report
unless the books name it.

## Which runs are this project's

A server can run work for several projects (see
[shared-server.md](https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md)),
and the list is not filtered by project. Find the project's ownership
convention, such as a workflow prefix or launch token, in its methodology doc.
A launch token is a run input, so read the run with
`arb instance get <instance-id>` to check it.
Report and recommend actions only for this project's runs.
If no convention is named, say that run ownership is unconfirmed, treat only runs named in the books as this project's, and
recommend no action on any other run.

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

<Each of this project's runs, with its id, workflow, state and start time, and each open pull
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
