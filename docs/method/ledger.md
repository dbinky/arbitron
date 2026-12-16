# The ledger

Everything the orchestrator learns, decides and dispatches is written down.
The written record is the memory: a later session reads it instead of trusting
what an earlier session remembers. The books are in the repository, and they
are public.

## The books

| Book | Where | What it holds |
|---|---|---|
| The status page | [STATUS.md](../state/orchestrator/STATUS.md) | One page: the epics and their phase, the bootstrap or current step, what is in flight, what is blocked, the decision requests with the records each produced, and the next three actions. Overwritten on every bookkeeping pass. |
| The in-flight list | [inflight.md](../state/orchestrator/inflight.md) | Every run still in flight: run id, workflow, what it is doing, and since when. |
| The journal | [journal/](../state/orchestrator/journal/) | One file per day, appended to: what was dispatched, what finished, what was decided, what stalled, and a summary of every interactive step answered on the owner's behalf. |
| The epics record | [epics.md](../state/epics.md) | Each epic's slices, the status of each one, and the evidence for it. |
| Decision requests | [decision-requests/](../decision-requests/) | The requests themselves and the page that lists them. |
| Decision records | [decisions/](../decisions/) | One numbered record per answered question: source, context, decision, consequences. |
| The export mirror | [arbitron-export/](../state/orchestrator/arbitron-export/) | The live workflows exported for recovery: each workflow's manifest and its files. |

The status page is overwritten, and the journal is not. Appending to the
journal is how history stays history; a correction is a new line, not an edit
to yesterday's.

## Who writes them

One writer per project's books: the orchestrator session that keeps them.
Other sessions send it lines and drafts — a gap it found, a decision request,
a run it started, an answer the owner gave it — and the writer puts them in.
The writer also publishes: a bookkeeping change goes out as its own small pull
request, touching only the book paths, and the redaction check is the only
check it needs.

One writer per project is what makes the books readable. Two writers lose
lines and contradict each other, and "the last word" stops being well defined.

## The books are public

The books are published, and everything published from them passes the
redaction check, [`scripts/ops/redaction-check.sh`](../../scripts/ops/redaction-check.sh).
It fails on secrets and credential-shaped strings, webhook URLs, IP addresses,
host and machine names, home-directory paths, email addresses, and a
configurable list of names that must never appear: other projects that share
the server, and other people. The list itself lives outside the repository,
because it is the thing the repository must not say.

It reads more than the text of a page:

- every commit on the branch, not only the final result, so content added and
  later removed is still caught;
- the names of changed files;
- each commit's message, including a co-author trailer. A merge commit whose
  trailer carried an email address failed the check and the pull request was
  closed.

The check runs before anything is public: a pre-push hook
([`scripts/ops/hooks/pre-push`](../../scripts/ops/hooks/pre-push)) scans each
outgoing commit, the orchestrator scans a pull request's title and body before
creating it, and CI is the backstop, run from the base branch so a pull request
cannot change the check that judges it.

Some values are allowed on purpose, so ordinary prose stays writable: loopback
addresses, the documentation address ranges, `example.com` and its siblings,
and key values that are clearly placeholders. There is no inline waiver. A
false positive is fixed in the check, with a test.

## What does not go in

Nothing about the host or the network, nothing about another project or
another person, and no credential of any kind, not even a fake one shaped like
a real key. The journals record operational mishaps and sessions answered on
the owner's behalf; that is the point of publishing them, and it is why the
check is mandatory rather than advice.
