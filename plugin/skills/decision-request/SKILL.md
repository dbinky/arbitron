---
name: decision-request
description: Draft, publish and close decision requests, the pages that put a question the written record does not settle to the owner
---

# Decision request

Use this skill when a gap needs the owner's decision, or when a request has its
answer and must be closed. The format, the answer line and the close are set out
in [decision-requests.md](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md).
Follow that page, and the project's own template where it differs.

## When a gap needs a request

Raise one for a question the written record does not settle:

- a product decision;
- an unresolved contract question;
- a choice the plan or design leaves open;
- widening a fixed scope;
- an irreversible step.

Do not raise one when the record settles the question: answer from it and cite
what the answer came from. If you are unsure whether something is a gap, it is
a gap. Stop only the work that needs the answer and carry on with the rest.
When the request blocks a run, name the run, and check it with
`arb instance get <instance-id>`.

## Who does what

A project has one writer for its decision requests, and
only the project's writer numbers, publishes and closes them
([one writer](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md#one-writer-numbers-and-publishes)).
Any other session drafts and sends.

## Draft

A session that is not the writer writes a draft file and sends it to the
writer. It never picks a number or edits `docs/decision-requests/`. The draft
holds:

1. The decision, the background the choice needs, and links to the evidence.
2. Each question, with why it matters.
3. Its options, each with what happens, its cost and whether it can be undone.
4. The recommendation.
5. Whether the request as a whole is reversible, and whether it is about money,
   prod outside promotion or another person.
6. The last option on every question, *Other: see note*.
7. What the request blocks, naming any blocked run.

## Publish

Writer only. See
[what a request is](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md#what-a-request-is).

1. Take the next number.
2. Fill the project's `docs/decision-requests/_template.html`
   ([Arbitron's reference copy](https://github.com/dbinky/arbitron/blob/main/docs/decision-requests/_template.html)).
3. Name the file `DR-<nnn>-<project>-<decision-name>.html`.
4. Say on the page when its default takes effect. A request can default only if
   it is reversible and is about none of money, prod outside promotion or
   another person; give the time, 24 hours after publishing. For any other
   request, say that it waits for the owner.
5. Add it to the index, `docs/decision-requests/index.html`.
6. Run the redaction check on the files you changed, with
   `scripts/ops/redaction-check.sh --require-denylist --files <file>...`, and
   publish nothing until it passes. A missing or unreadable denylist fails the
   check, so private names are never left unchecked.
7. Give the owner the link.

## Close

Writer only. An answer must originate with the owner. The answer line is:

```text
Answers to DR-002: 1A, 2B
Note 2: keep the old path for one release
```

See [the answer line](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md#the-answer-line).
Another session may relay the line; keep where and when the owner gave it, and
record that. A session's own suggestion, or a peer's guess, is never an answer
([rules.md](https://github.com/dbinky/arbitron/blob/main/docs/method/rules.md)).

The one exception is time. A request that can default and is unanswered 24
hours after publishing takes its recommended options (decision 0157). Record it
as "default after 24 hours; the owner may reverse it" and mark the page
answered (default). A later answer from the owner replaces it through a new
record. Any other request still waits for the owner.

Then, as
[closing a request](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md#closing-a-request)
describes:

1. Write one record per question in `docs/decisions/`, citing where the answer
   came from and when, or the default.
2. Mark the page answered, preselecting the answer given, with links to the
   records, and update the index.
3. State the outcome as the rule in every document the answer changes and every
   document downstream of it.
4. Run the redaction check again, and publish nothing until it passes:
   `scripts/ops/redaction-check.sh --require-denylist --files <file>...`. Then
   tell the other sessions, including any waiting on the blocked run
   (`arb instance get <instance-id>`).
