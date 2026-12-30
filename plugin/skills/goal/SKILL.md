---
name: goal
description: Write goal statements for any objective, naming the goal, rules, stop conditions, done-when conditions and project extension points
---

# Goal

Use this skill when an objective needs to become a goal statement the owner can
hand to an orchestrator: after an idea or charter is written, or whenever the
owner applies the method to an objective directly. The goal statement is the
stable contract the orchestrator works toward. It names what to achieve, the
standing rules, what must go back to the owner, how the owner will accept the
work, and where the project's own method pieces live.

## When to use

- The owner has an objective and wants it written as a goal statement.
- `ideate` or `charter` has finished its record and needs to hand off a goal.
- An existing goal needs to be written down before an orchestrator session
  starts; a change to the goal itself is the owner's decision, not an edit.

## Gather the objective

Ask one question at a time and write down the owner's answers. Do not invent a
rule, contract or acceptance condition the written record does not settle; when
an answer is missing, name it as an open question or a stop condition rather
than choosing for the owner.

1. **Objective.** What should be true when this work is done? Get it in one or
   two sentences and keep it stable once agreed.
2. **Constraints.** What record answers product questions, which gates judge
   the work, and what must never be touched? Point at the project's product
   record and methodology doc.
3. **Extension points.** Where does the project's methodology doc record the
   risk-tier path map and review depth, the test gate and baseline, the tamper
   rules for its own contracts, the root-test convention and entry points, and
   the profiles and model families? Record each location; if a location is
   missing, record it as an open question or a stop condition rather than
   choosing for the owner.
4. **Done when.** What conditions will the owner use to accept the work, and
   what evidence proves each one? Make them checkable rather than aspirational.
5. **Stop conditions.** What must come back to the owner instead of being
   decided by a doer or the orchestrator?
6. **Merge and prod rules.** Record the owner's rule for merging reviewed work:
   the orchestrator merges only once gates pass, cross-family judges approve
   and CI is green, and no agent approves its own work (see
   [roles.md](https://github.com/dbinky/arbitron/blob/main/docs/method/roles.md)).
   Record the rule for production: promotion runs under the maintenance hold
   through the project's promotion protocol, and no session restarts the server
   outside that protocol (see
   [shared-server.md](https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md)).
   An owner-specific
   merge or prod rule goes in the Rules section verbatim.

## Statement template

Use this template as the goal statement. Keep the five sections in this order
and use the owner's words for any project-specific rule. The method's rules
come from
[rules.md](https://github.com/dbinky/arbitron/blob/main/docs/method/rules.md) and
the cycle from
[cycle.md](https://github.com/dbinky/arbitron/blob/main/docs/method/cycle.md);
link them instead of restating them at length.

```markdown
## Goal

<One or two sentences saying what should be true when the work is done.>

## Rules

- Follow the method's
  [rules](https://github.com/dbinky/arbitron/blob/main/docs/method/rules.md) and
  the [cycle](https://github.com/dbinky/arbitron/blob/main/docs/method/cycle.md).
- Answer product questions from <the product record>, and cite what the answer
  came from.
- Keep the project's extension points from <methodology doc>.
- Merge rule: <the owner's merge rule; by default the orchestrator merges only
  after gates pass, cross-family judges approve and CI is green>.
- Prod rule: <the owner's prod rule; by default promotion follows the
  maintenance hold protocol and no session restarts the server outside it>.
- <Any other standing constraint the owner names.>

## Stop conditions

- A question the written record does not settle goes to the owner as a
  decision request; never invent a contract, manifest field, API shape, runner
  protocol, database schema, script interface or user-visible behaviour.
- An irreversible step, anything about money, production outside promotion, or
  another person waits for the owner's answer.
- A risk tier that cannot seat its required cross-family judges stops and asks
  the owner rather than accepting a weaker panel.
- <Any other condition the owner names.>

## Done when

- [ ] <Condition the owner will check, with the evidence that proves it.>
- [ ] <Second condition.>
- [ ] All required gates pass for the reviewed commit, cross-family judges
      approve, and CI is green.

## Extension points

What each piece is, and why the project supplies it, is explained once in
[extensions.md](https://github.com/dbinky/arbitron/blob/main/docs/method/extensions.md).
Fill in the project's own value or location for each piece, never another
project's.

- Risk-tier path map and review depth: <path or section in the project's
  methodology doc>.
- Test gate and baseline: <command or path, and where the baseline is
  recorded>.
- Tamper rules for the project's own contracts: <path or section in the
  project's methodology doc>.
- Root-test convention and entry points: <path or section in the project's
  methodology doc>.
- Profiles and model families: <path or section in the project's methodology
  doc>.
- Product record: <the charter, spec, designs, idea docs and answered
  decisions the orchestrator answers from>.
```

## Naming the method pieces

Name the pieces the orchestrator will use instead of inventing them, and use
these names in the goal statement's Rules and Stop conditions rather than
paraphrasing them:

- **Run slots and capacity** follow the rules in
  [cycle.md](https://github.com/dbinky/arbitron/blob/main/docs/method/cycle.md#capacity)
  and
  [shared-server.md](https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md):
  run slots are counted per project, while shared gateway load is counted
  across projects.
- **Decision requests** follow
  [decision-requests.md](https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md):
  one self-contained HTML page per request in `docs/decision-requests/` with one
  card per question, one writer numbers and publishes it, and the owner answers
  with the answer line.
- **The pause protocol and maintenance hold** follow
  [shared-server.md](https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md#the-maintenance-hold)
  and the `pause` skill: a session takes the hold only when no flag exists,
  pauses with its hold key, drains, resumes only its own pauses, then removes
  the flag and tells the other sessions.

## Checking state

The orchestrator checks runs with `arb instance list` and
`arb instance get <instance-id>`. Use `arb` for every server action; it is the
default client for agents and scripts.

## Handoff

When the statement is agreed, print this exact line followed by the completed
statement from the template:

Type this as your goal statement:
