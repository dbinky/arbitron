# Decision requests

A decision request (DR) is a question the written record does not settle. The
orchestrator raises it instead of guessing. It goes to the owner, and it holds
back only the work that needs the answer. Independent work carries on.

## When to raise one

The rule is [roles.md](roles.md)'s: answer from the product record when the
record settles the question, and cite what the answer came from. An answer
that goes beyond a plain reading is marked provisional and journaled. When the
record does not settle the question, raise a decision request and stop that
piece of work.

A question about a contract is always the owner's: a manifest field, a REST or
MCP shape, the runner protocol, the database schema, an `@lib` script
interface, or any user-visible behaviour. So is a choice the plan or the
design simply does not make. If you are unsure whether something is a gap, it
is a gap.

## What a request is

One self-contained HTML page in `docs/decision-requests/`, named
`DR-<nnn>-<project>-<decision-name>.html`: the three-digit number, the
project, and a short kebab-case name for the decision, for example
[DR-023-arbitron-default-profiles.html](../decision-requests/DR-023-arbitron-default-profiles.html).
Never a bare `DR-<nnn>.html`: a number alone says nothing about the page. The
[README](../decision-requests/README.md) here and its
[_template.html](../decision-requests/_template.html) are Arbitron's reference
implementation; [index.html](../decision-requests/index.html) lists every
request.

Every page has:

- **A header** with the mark, the number, the title and status chips: open or
  answered (with the answer and links to its records), when it was opened,
  where the gap was found, whether it is reversible, and what it blocks.
- **A summary**: the decision, the recommendation, and what happens if no
  answer comes.
- **Background**, only as much as the choice needs, linking the evidence.
- **One card per question**: the question, why it matters, and its options as
  cards with a letter, a name, what happens, the cost and whether it can be
  undone. The recommended option is badged and preselected, and each question
  has an optional note field. The last option on every question is always
  *Other: see note*, taking the next letter after the real ones (C after A and
  B). It means none of the above: the note says what to do instead, and the
  page will not copy the answer until that note is filled in.
- **The answer panel**: a live answer line, an optional note on the whole
  request, and a copy button.

An answered page preselects the answer given, not the recommendation.

## The answer line

The owner answers with one line, which the page builds as options are picked:

```text
Answers to DR-002: 1A, 2B, 3A
Note 2: keep the old path for one release
Note: ask again after Phase 4
```

The first line is the contract: `Answers to DR-NNN:`, the number only and
never the file name, then one `<question><letter>` pair per question,
comma-separated, in question order. Note lines follow only when a note was
typed.

An Other answer is its letter plus its note, and the note is required:

```text
Answers to DR-040: 1C, 2A
Note 1: neither; keep the current behaviour and log it
```

## When no answer comes

A reversible request that has no answer 24 hours after it is published takes
its recommended options. The writer records them like any other answer, says
"default after 24 hours; the owner may reverse it", and marks the page answered
(default). An irreversible request, or one that touches money, prod outside
promotion or another person, waits for the owner however long that takes. A
later answer from the owner replaces the default through a new record. Every
page's summary says when its default takes effect, or that it has none.

## Closing a request

An answer closes a request in three parts, and all three are required:

1. Each answer becomes a numbered decision record in
   [docs/decisions/](../decisions/), one per question: the source request and
   question, the context, the decision, and its consequences. The record for
   an Other answer states the owner's note as the decision.
2. The page is marked answered, with the answer and links to those records.
   [DR-001](../decision-requests/DR-001-arbitron-promotion-safety.html) is an
   example: answered `1A, 2A, 3A, 4A`, linking
   [records 0001 to 0004](../decisions/0001-server-maintenance-hold.md).
3. Every document the answer changes states the outcome as the rule, and so
   does every document downstream of it: a spec change reaches its designs,
   plans and open slice plans. Product docs state the rule plainly and do not
   cite the record number. If the record already says what the answer says,
   that is written down too, rather than left as an implied change.

## One writer numbers and publishes

One session per project numbers and publishes requests: the one that keeps
that project's books. A session that finds a gap drafts the request and sends
it to that writer; it does not pick the number or publish the page. The same
holds for the answer coming back: the writer records it, and other sessions
send lines and drafts rather than editing the books themselves. One writer is
what keeps the numbers unique and the index honest.
