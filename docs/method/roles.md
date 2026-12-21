# The roles

The method separates four jobs that a single agent tends to blur: deciding,
driving, doing and judging. A fifth role, rescue, takes over when a doer is
stuck.

## The owner

The owner is the person accountable for the product. The owner sets the goal
and answers decision requests: product decisions, unresolved contract
questions, widening a fixed scope, and any irreversible step go to the
owner's answer. A reversible request the owner leaves unanswered for 24
hours takes its recommendation, which the owner may reverse later;
irreversible requests, and requests about money, prod outside promotion or
another person, always wait for the owner. The owner does not approve merges: the orchestrator merges the
reviewed implementation once its gates pass, its cross-family judges approve
and CI is green. The owner can answer a decision request with one line, and can
delegate investigation, but not the decision itself. No agent approves its own
work.

## The orchestrator

The orchestrator is one long-lived agent session working toward the stated
goal. It reads the ledger, watches runs, dispatches ready work within capacity,
keeps the books, and reports to the owner. It does not do the work. It merges
a pull request once its gates pass, its cross-family judges approve and CI is
green.

The orchestrator also answers interactive design steps on the owner's behalf,
under a strict rule:

- answer only from the product record: the charter, spec, design, idea docs,
  plans and answered decisions;
- cite what the answer came from;
- never invent a rule, a contract or a product decision;
- when the record does not settle the question, raise a decision request and
  stop that piece of work, not the whole goal;
- mark an answer provisional when it goes beyond a plain reading of the record,
  and record it in the journal so the owner can correct it.

The orchestrator is harness-neutral. Today it runs as a Claude Code session
under `/goal`; the same role can be run by any agent session that has the goal,
the rules and a way to drive the server.

## Doers

Doers are the model agents that carry out the work: design, planning,
implementation, tests, research and docs. Each doer works in an isolated
workspace on its own branch, never in another run's workspace and never on the
live product.

A doer follows its plan and its fixed scope. It does not edit the tests or
contracts it is judged by unless the approved plan explicitly allows it, does
not merge or approve anything, and does not invent a missing contract. When the
plan or the record does not answer a question, the doer reports the gap instead
of guessing.

## Judges

Judges review a pass, a plan, a contract draft or a tamper finding. A judge is
never from the doer's model family: family is the model vendor, not the harness
or the gateway alias. At the highest risk tier, two judges from two different
families review, and neither may be the author's family.

A judge returns a verdict and, when needed, a must-fix list. It can clear only
findings that are explicitly judgeable; it can void a pass, but it can never
waive a failing script gate. An R3 pass with no eligible judge family blocks
before any review rather than being judged by a weaker panel. When exactly
one family is eligible — on a fresh R3 pass and on a rescued one alike — that
family reviews the pass, the pass then stops (`blocked_no_panel`) and the
orchestrator raises one decision request for it: add a family for this change,
accept the single judge for this change, or drop it. In ARB-fix, a review
over the run's fix budget promotes the fix to ARB-slice before that stop
instead (decision 0141). The owner never reviews
the diff.

## Rescue

Rescue is a stronger model that takes over a task after two strikes. A strike
is a pass voided by the tamper gate or failed by its gates; any two strikes on
the same task, in any combination, send it to rescue. The rescue doer gets the
task, the plan, the prior failures and the evidence, and is held to the same
gates and the same cross-family review as any other doer.

Rescue is not a reset. If the same failure recurs after the rescue doer's fix,
the task stops and the question goes to the owner as a decision request.
