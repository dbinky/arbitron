---
name: charter
description: Build a charter tree and a whole-charter goal statement for a new product or an initiative of several shippable increments
---

# Charter

Use this skill to write down a new product, or a large initiative, well enough
that an orchestrator can answer product questions on the owner's behalf for
weeks without inventing anything. It produces a charter tree (the charter, one
doc per increment, one doc per phase and a methodology doc) and ends by handing
the owner a goal whose unit is the whole charter.

## When to use

Use `charter` when any of these three conditions holds:

- there is no existing product record to answer questions from;
- the work needs more than one shippable increment (sequenced releases need a
  cut order and a Done-when list for each increment);
- the orchestrator will face taste or product-rule questions over weeks, and
  the answers would be invented without a charter.

Otherwise `ideate` fits instead: one feature in an existing product, which ends
in one idea doc and a goal whose unit is one epic. If an idea outgrows one
epic, switch to `charter`.

## Interview order

Ask one question at a time and write down the owner's answers. Do not invent a
rule, contract or acceptance condition: record what is unsettled as an open
question. Ask the owner where the project keeps its product docs, then write
the documents in this order, confirming each with the owner before the next:

1. The charter.
2. The increments, one doc each, in the order they land.
3. The phases, one doc each.
4. The methodology doc.

Product docs say nothing about pipelines, tests or tooling; that belongs in the
methodology doc.

## Charter

One page.

```markdown
# <Product or initiative> charter

## Pitch
<What it is, in a few sentences.>

## Why it exists
<The problem, and what success means.>

## Goals
- <Goal.>

## Non-goals
- <Something deliberately not pursued.>

## Anti-goals
- <An outcome that is a failure even if the product "works". Record these as
  the anti-goals the orchestrator must never trade away.>

## MVP
<The minimum product as a short narrative.>

- [ ] <Checklist item the MVP must satisfy.>

## Increments
| Increment | Outcome | Doc |
|---|---|---|
| 1 | <Outcome.> | <Link.> |

## Open product questions
| Question | who decides | needed-by | default |
|---|---|---|---|
| <Question.> | <Person or role.> | <Date or increment.> | <What to proceed on.> |
```

Every open product question names who decides, a needed-by point and a default
to proceed on. A default never stands in for the owner's answer on an
irreversible step, or one about money, production or another person.

## Increment

One doc per increment.

```markdown
# Increment <n>: <name>

## Outcome
<What is true once this increment ships.>

## Done when
- [ ] <Condition the owner can check.>

## What it adds, per phase
- Phase <n>: <What this phase adds.> <Link to the phase doc.>

## Not in this increment
- <Deferred thing>: lands in <increment, phase or "never">.

## If we must cut
1. <First thing to cut.>
2. <Next thing to cut.>
```

## Phase

One doc per phase.

```markdown
# Phase <n>: <name>

## Behaviour
<Plain rules: what the product does, and what it refuses to do.>

## System detail
<Commands, events, state and formats.>

## Done when
- [ ] <Checkable condition.>

## Cut line
<What can be dropped from this phase and what must stay.>

## Open questions
| Question | who decides | needed-by | default |
|---|---|---|---|
| <Question.> | <Person or role.> | <Date or phase.> | <What to proceed on.> |
```

## Methodology

One doc for the project, kept separate from the product record. It defers to
the shared method and adds only the project's own
[extension points](https://github.com/dbinky/arbitron/blob/main/docs/method/extensions.md).

```markdown
# <Project> methodology

This project follows the shared method. Only the extension points below are
this project's own.

- Risk-tier path map and review depth: <value or location>.
- Test gate and baseline: <command, and where the baseline is recorded>.
- Tamper rules for the project's own contracts: <value or location>.
- Root-test convention and entry points: <value or location>.
- Profiles and model families: <value or location>.
- Product record: <where the charter, increment and phase docs live>.
```

## Precedence

For product questions: `charter > increment > phase`. The charter beats the
increment docs, which beat the phase docs. The methodology doc governs process.
Decision records are history: write each outcome into the product docs as a
plain rule.

## Checking state

While the charter is being built out, check runs with `arb instance list`.

## Handoff

When the owner agrees the tree is complete, use the `goal` skill to write the
goal statement, filling in its five sections from the charter tree. The unit of
the goal is the whole charter. Then print the line below followed by the
completed statement in a fenced block, starting from this template. It is the
last thing the skill prints: add nothing after it.

Type this as your goal statement:

```markdown
## Goal

Deliver the whole charter in <charter location>. Each phase becomes an epic,
and the increments land in order. Each increment's Done-when list is checked
off with evidence.

## Rules

- Follow the method's
  [rules](https://github.com/dbinky/arbitron/blob/main/docs/method/rules.md) and
  the [cycle](https://github.com/dbinky/arbitron/blob/main/docs/method/cycle.md).
- Answer product questions from the charter tree and cite the source, with
  precedence charter > increment > phase.
- Follow the methodology doc at <location> for process.
- Merge rule: <the owner's merge rule; by default the orchestrator merges only
  after gates pass, cross-family judges approve and CI is green>.
- Prod rule: <the owner's prod rule; by default promotion follows the
  maintenance hold protocol and no session restarts the server outside it>.

## Stop conditions

- A question the written record does not settle goes to the owner as a
  decision request.
- An irreversible step, anything about money, production outside promotion, or
  another person waits for the owner's answer.
- A risk tier that cannot seat its required cross-family judges stops and asks
  the owner.

## Done when

- [ ] Every increment's Done-when list is checked off with evidence, in order.
- [ ] The MVP checklist in the charter is satisfied.
- [ ] All required gates pass for the reviewed commit, cross-family judges
      approve, and CI is green.

## Extension points

As recorded in the methodology doc at <location>, explained in
[extensions.md](https://github.com/dbinky/arbitron/blob/main/docs/method/extensions.md):
risk-tier path map, test gate and baseline, tamper rules, root-test convention
and entry points, profiles and model families, and the product record.
```
