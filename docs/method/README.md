# The Arbitron Method

The Arbitron Method is a way to build software with a long-lived orchestrator
session working toward one stated goal. The orchestrator drives a durable
workflow server, so the work runs as resumable graphs rather than as one
growing chat. Every pass is judged by a model from a different family than the
one that did the work. Gates are scripts, and a model can void a pass but never
waive a failing gate. When the written record does not settle a question, the
gap goes to the owner as a decision request. Everything the orchestrator learns,
decides and dispatches is written in a ledger.

The orchestrator is an agent session with the goal and the method's rules in
front of it. Today it runs as a Claude Code session under `/goal`; the method
does not depend on that harness. The server, the workflows and the rules are
usable from any harness or script that can drive the server.

## Who it is for

The method is for a person or a small team building a product they intend to
keep changing. It pays off when all of these are true:

- there is a written product record: a charter, a spec, a design, or a set of
  idea docs that answer ordinary product questions;
- the code has tests and a gate that can run them;
- the work is large enough to need many passes over days or weeks, not one
  sitting;
- more than one model family or provider is available;
- the work is worth the overhead of a written goal, small plans, gates and a
  ledger.

It pays off most when the risk is self-review: an agent that edits its own
tests, declares victory early, or quietly invents a contract. For one small
change, ordinary pair work is cheaper. The method adds most of its value when
several slices, decisions and reviews have to survive across sessions.

## The three parts

- **The docs.** This folder explains the method on its own terms: the cycle,
  the roles and the rules. The rest of the method's pages will follow here.
- **The plugin.** A Claude Code plugin will install the front doors and the
  operating pieces: skills for ideation and charters, a goal statement, decision
  requests, answering for the owner, pausing, adoption, and an orchestrator
  agent with its maintenance hook. The plugin is being built.
- **The product pieces.** Default profiles let a fresh install run the bundled
  workflows without hand-writing model aliases; the reference workflows carry
  the method in executable form; and the `arb` command-line client lets any
  harness or script drive the server over its API. The default profiles are
  being built, and the reference workflows are being packaged from the set used
  on Arbitron itself. `arb` ships with the server.

## Files here

| File | What it covers |
|---|---|
| [README.md](README.md) | What the method is, who it is for, and how its parts fit. |
| [cycle.md](cycle.md) | The orchestrator's repeated cycle, its periodic watch, dispatch capacity and stop conditions. |
| [roles.md](roles.md) | The owner, the orchestrator, doers, judges and the rescue doer. |
| [rules.md](rules.md) | The rules, each with its reason, and which are enforced by scripts today. |
| [decision-requests.md](decision-requests.md) | What a decision request is, when to raise one, its page and answer line, and how it closes. |
| [ledger.md](ledger.md) | The books a project keeps, who writes each one, and the redaction check every page passes. |
| [shared-server.md](shared-server.md) | Several projects on one server: run shares, admission, the maintenance hold and promotion. |
| [extensions.md](extensions.md) | The pieces each project supplies with its own toolchain. |
| [worked-example.md](worked-example.md) | Two worked examples from Arbitron's own development. |

The pages after the rules cover decision requests and their records, the
ledger and its redaction check, operating a shared server, a project's own
extension points, and two worked examples from Arbitron's own development.

## Arbitron's own development is the worked example

Arbitron is built with this method, in the open. The orchestrator's
[status](../state/orchestrator/STATUS.md), its
[journal](../state/orchestrator/journal/), its
[decision requests](../decision-requests/) and its
[decision records](../decisions/) are all in this repository. They show the
cycle in practice: what was dispatched, what stalled, which questions reached
the owner, and how each answer changed the documents downstream. The books are
public, and everything published from them passes the same redaction check as
the rest of the repository.
