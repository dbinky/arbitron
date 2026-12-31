---
name: answer-for-owner
description: Answer an interactive step of a run on the owner's behalf from the product record, when an interactive design step is waiting on the owner
---

# Answer for the owner

Use this skill when an interactive design step is waiting on the owner and the
owner has not kept it for themself. Leave any other interactive step to the
owner. Where the session's own rules say the owner drives a step (for example a
brainstorm), stop and hand the step back.

The rule this skill applies is in
[cycle.md](https://github.com/dbinky/arbitron/blob/main/docs/method/cycle.md)
("Interactive design steps are answered from the record") and
[roles.md](https://github.com/dbinky/arbitron/blob/main/docs/method/roles.md).

## Read the step

1. Run `arb instance get <instance-id>` to see the run and confirm that the step
   is waiting.
2. Run `arb interactive history <instance-id>` and read the whole conversation,
   not only the last question.

## Find the record

Search the full product record that
[roles.md](https://github.com/dbinky/arbitron/blob/main/docs/method/roles.md)
names: the charter, spec, design, idea docs, plans and answered decisions, with
their decision records.

## Answer

Send the reply with `arb interactive send <instance-id> "<message>"`, or
`arb interactive send <instance-id> --file <path>` for a long one. Every answer
cites the record it rests on: name the file and the section or record. Never
invent a rule, a contract or a product decision.

## Mark provisional

An answer that goes beyond a plain reading of the record is marked provisional.
Say so in the reply itself, for example:

> Provisional: this goes beyond a plain reading of <record>. I read it as
> <answer>. The owner may correct it.

## Escalate

What the record does not settle becomes a decision request, not an answer. Draft
it with the `decision-request` skill; see
[decision-requests.md](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md).
Do not send a guess: leave the step waiting, and carry on with work that does not
depend on it. Once the request is answered, reply to the step from that answer.

## Journal

Add one line to the journal for each answer: the run and step, what was
answered, the citation, and whether it was provisional.
