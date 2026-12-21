# The cycle

The orchestrator does not solve the goal in one long turn. It runs the same
short cycle until the work is done or the owner has to decide something. The
cycle is deliberately boring: read the durable state, look at the runs, act,
dispatch what is ready, write down what happened, then sleep.

## How it starts

The owner gives the orchestrator a goal statement. It names four things:

- the goal, in one or two sentences;
- the **done-when** conditions the owner will use to accept it;
- the standing constraints (the product record to answer from, the gates, the
  things the orchestrator must never touch);
- the stop conditions: what must go to the owner instead of being decided.

The goal is stable. The orchestrator may refine how it reaches the goal, but it
does not rewrite the goal or its done-when conditions. If the goal itself needs
to change, that is a new goal and the owner's decision.

## One cycle

1. **Read state.** Read the status page, the in-flight list, the tail of the
   journal, the open decision requests and the latest answers. The written
   state is the memory; do not rely on what the session remembers.
2. **Check runs.** Look at every run that is queued, running, paused or
   recently finished. For each one, confirm what the server reports against
   what the ledger says. Note terminals, failures, stalls, interactive steps
   waiting for an answer, quota or provider errors, and endings that were never
   recorded.
3. **Act on what finished or stalled.** This is the judgement part of the
   cycle:
   - **Merge-ready work is merged by the orchestrator.** The orchestrator
     checks the evidence for the exact reviewed commit and merges once gates
     pass, the judges approve and CI is green. It does not approve its own
     work. For ARB-epic, until the doer token loses pull-request write, the
     merge is attended (`--merges owner`, decision 0111): an orchestrator
     session outside any doer workspace re-reads the pull request's base, head
     and text immediately before merging and merges with the head pinned; the
     dispatcher's unattended merges wait for the token split.
   - **Failures get retried or rescued.** A transient failure or a first strike
     goes back to the same doer. Two strikes on the same task, in any
     combination of tamper voids and gate failures, move it to the rescue doer.
   - **Stalls are diagnosed and moved.** A stalled run is retried, rescued or
     ended with a recorded reason. An orphaned process is reported, not killed;
     a manual kill needs confirmed run ownership and an unchanged process
     identity.
   - **Gaps become decision requests.** A question the written record does not
     settle is recorded and sent to the owner. It is never filled with a guess
     and never blocks independent work.
     A reversible request that touches no money, prod outside promotion or another person,
     unanswered after 24 hours, takes its recommended options (see
     [decision requests](decision-requests.md)).
   - **Regressions get an owner.** A new failure that the baseline does not
     explain gets its own fix run, instead of becoming a standing note.
   - **Interactive design steps are answered from the record.** The orchestrator
     answers on the owner's behalf only from the product record and cites it.
     An answer that goes beyond the record is marked provisional and journaled.
4. **Dispatch within capacity.** Start only work whose dependencies are met,
   whose plan has passed its checks (an R1 or R2 bug fix needs no plan: it goes
   straight to the fix workflow), and whose inputs are fixed. Admission is
   against the shared run cap and the capacity rules below. Nothing is
   dispatched while the server is under a maintenance hold; a watch may observe
   and journal, but it does not trigger, resume, retry or cancel.
5. **Write the books.** Update the status page, the in-flight list, the epic
   record and the journal. Record what was dispatched, what finished, what was
   decided, what is waiting and the next actions. Append to the journal; do not
   rewrite history.
6. **Sleep.** Wait for the next cycle. A new run finishing, an interactive step
   starting or a decision request being answered can wake the orchestrator
   sooner, but the cycle does not busy-loop.

## The periodic watch

The main cycle is the orchestrator's normal work. A separate watch runs on a
fixed schedule, independent of it. The watch looks for the things a normal
cycle can miss:

- a run that has stalled without changing state;
- an interactive step waiting for an answer;
- quota, provider or authentication errors;
- a run that ended without its ending being written down;
- an orphan process left behind by a terminal run;
- a server hold or a capacity problem another project should know about.

The watch reports and journals. It never kills a process by itself, and while a
maintenance hold is on it only observes. An item that needs action goes into the
next cycle.

## Capacity

Runs are admitted against a shared cap on the server. Keep two different counts
apart:

- **A project's share of server runs is counted per project.** A dispatcher
  counts only its own project's runs, for example by workflow prefix, against
  its own share. Another project's runs do not consume your share; each project
  owning its own count is what keeps one project from starving the rest. Leave
  a little room for hand-triggered work.
- **Load on a shared model gateway is counted across every project using that
  gateway.** A gateway is a shared resource, not a per-project one. Counting
  only your project's runs cannot show what the gateway has left, so before
  dispatching gateway-heavy work, count the load from all projects that use it.
  If the gateway is saturated or queueing, dispatch less even when the server
  has free run slots.

Run slots and gateway capacity are separate limits. A dispatch needs room under
both.

## When it stops

The orchestrator stops when one of these is true:

- **The goal's done-when conditions hold**, and the evidence pack for them is
  complete and recorded.
- **The goal is blocked on the owner**: a decision request that needs the
  owner is open (irreversible, or about money, prod outside promotion or
  another person), or an irreversible step needs approval. The orchestrator
  records exactly what it is waiting for and stops cleanly rather than
  spinning. A reversible request that touches no money, prod outside promotion or another person does not stop the cycle: its work waits at
  most 24 hours, then the request closes on its recommendation (see
  [decision requests](decision-requests.md)), and independent work goes on
  meanwhile.
- **A stop condition in the goal is met.** The orchestrator writes what
  happened, what is still in flight and what the owner needs to decide.

A stop is written in the books like any other act. "Stopped" with no reason is
not a finished cycle.
