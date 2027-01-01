---
name: ideate
description: Brainstorm one feature in an existing product with the owner, write it up as an idea doc and hand over a one-epic goal statement
---

# Ideate

The front door for one feature in an existing product. You brainstorm with the
owner in this session. When they say "make it happen", you write the idea doc
and hand them a goal whose unit is one epic.

## When to use

- The owner has one feature or improvement in mind for a product that already
  exists, with a written record (spec or charter) to answer questions from.
- The work fits in one epic. If it does not, see
  [Switching to charter](#switching-to-charter).

## Brainstorm

- **Talk it through.** Widen the idea, then go deep on what matters. Bring your
  own angles and objections.
- **Ground it in the repository.** Read the code and the product record before
  you claim how something behaves, and cite `file:line`. Say plainly when
  something does not exist yet.
- **One question at a time.** Wait for the answer before asking the next.
- **No plan yet.** Do not write a plan, the idea doc or any code until the
  owner says "make it happen".

To brainstorm through the bundled ideate workflow instead, find it with
`arb workflow list`. That workflow is interactive too: its `jam` step is a live
session with an agent that writes the idea only when the owner asks, then waits
for the owner to end the session. It writes the same skeleton.

## Switching to charter

Check this as you go, not only at the start. Use `charter` instead when any of
these holds:

- there is no existing product record to answer questions from;
- the work needs more than one shippable increment;
- the orchestrator would face taste or product-rule questions over weeks.

When one does, say which and why, and offer to switch to `charter`. The owner
decides.

## Write the idea doc

On "make it happen", write `docs/ideas/<slug>.md`, where `<slug>` is a short
kebab-case name. Follow the shared
[idea doc skeleton](https://github.com/dbinky/arbitron/blob/main/samples/_lib/idea-doc-skeleton.md),
the same one the bundled workflow uses; `arb workflow files read @lib idea-doc-skeleton.md`
prints the server's copy. Keep its header fields, section headings and order,
and replace every placeholder and instruction line.

- Record under decisions only what the owner agreed to. Anything undecided is
  an open question.
- Besides who or what could settle it, give each open question a default to
  proceed on.

Show the owner the doc and revise it until they approve it.

## Hand over the goal

Follow the whole [`goal` skill](../goal/SKILL.md) to build the goal
statement, not only the template below:

- Work through its "Gather the objective" steps, one question at a time:
  objective, constraints, extension points, done-when conditions with the
  evidence that proves each, stop conditions, and merge and prod rules. Carry
  over what the owner already agreed in the idea doc and ask for the rest.
- Do not invent what the record does not settle; name it as an open question or
  a stop condition. A default on an open question in the idea doc is not the
  owner's agreement.
- Name the method pieces as that skill does.
- Show the owner the completed statement and revise it until they agree to it.

The goal's unit is one epic. You cannot start `/goal` yourself, since it is a
built-in command, so the owner types or pastes it, ideally in a fresh
orchestrator session so this brainstorm does not ride along.

Once the owner agrees, fill in every `<placeholder>` (drop an optional line the
owner has nothing for), then print the exact line below followed by the
completed goal in a fenced block. That is the last thing you print.

Type this as your goal statement:

```markdown
## Goal

Ship <the feature> as one epic, as described in docs/ideas/<slug>.md.

## Rules

- Follow the method's
  [rules](https://github.com/dbinky/arbitron/blob/main/docs/method/rules.md) and
  the [cycle](https://github.com/dbinky/arbitron/blob/main/docs/method/cycle.md).
- Answer product questions from <the product record> and docs/ideas/<slug>.md,
  and cite what the answer came from.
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
- The work outgrows one epic.
- <Any other condition the owner names.>

## Done when

- [ ] <Condition the owner will check, with the evidence that proves it.>
- [ ] All required gates pass for the reviewed commit, cross-family judges
      approve, and CI is green.

## Extension points

- Risk-tier path map and review depth: <location>.
- Test gate and baseline: <location>.
- Tamper rules for the project's own contracts: <location>.
- Root-test convention and entry points: <location>.
- Profiles and model families: <location>.
- Product record: <location>, plus docs/ideas/<slug>.md.
```
