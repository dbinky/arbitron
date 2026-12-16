# Worked examples

Arbitron is built with this method, in the open, so its own development is the
worked example. Two of its pieces show the method at different scales. Every
link below is a real file in this repository, and the facts are the ones those
files record.

## The `arb` CLI epic

The `arb` command-line client was built as one epic: a spec, five phase
designs, and a plan for every task.

- **The plans** are in [docs/plans/arb-cli/](../plans/arb-cli/): 55 files, a
  shared [README](../plans/arb-cli/README.md) and 54 task plans across five
  phases. The README is the shared contract — package map, exact names and
  signatures, execution order, gate commands — and each task file names its
  goal, its architecture, the spec and design sections it implements, what it
  depends on, its review focus, the wiring and provenance of every new
  producer, and its test-first steps. A task that uses a different spelling is
  wrong, not the README.
- **The designs** are one document per phase,
  [phase 1](../designs/2026-12-04-arb-cli-design-phase-1.md) to
  [phase 5](../designs/2026-12-04-arb-cli-design-phase-5.md). Phase 1 §0 holds
  the decisions that span all five phases, including the package map that says
  which unit may import what.
- **The gaps ledger** is
  [docs/reference/gaps-identified.md](../reference/gaps-identified.md). Its
  rule is that a gap record is at most ten lines, a closed gap moves under a
  `Closed` heading with a one-line note of how it closed, and the open list is
  what a pass reads. It also keeps a `Won't Fix` list, where each entry names
  the non-goal that covers it, and the review evidence.
- **The delivery rule** is the phase 5 design's: the phases are built in order
  on one branch and delivered through two sequential pull requests, with the
  last phase-4 commit as the split point, so no phase-5 change can land before
  every phase 1–4 commit. That split is the planned delivery rule. The epic
  merged to main as PR #123.

What the epic shows:

- **Small plans.** Each task is short enough to check on its own, and the
  shared README fixes the names before any task uses them. That is what keeps
  dozens of plans from contradicting each other, and what makes each task's
  review a reading rather than an investigation.
- **Gaps recorded and closed rather than guessed.** A gap goes into the ledger
  while it is open, and it leaves the ledger with the evidence that closed it —
  often an owner decision and the decision record that carries it. The open
  list is empty because each entry was closed, not because it was dropped.
- **Merge.** No agent approves its own work. In that epic the merge was the
  owner's; that was this epic's practice, not the method's standing rule —
  today the orchestrator merges reviewed work once gates, cross-family review
  and CI pass, and the owner answers decision requests. The plan README
  records the owner's decisions taken during the epic
  — the token policy, the three pre-split repairs, the exact-scope read scope —
  each closed with the rule a doer follows from then on, so the same question
  is never asked twice.

## The orchestrator's books

The second example is the ledger itself, kept while Arbitron was built.

- **The status page**, [STATUS.md](../state/orchestrator/STATUS.md), is one
  page overwritten on every bookkeeping pass: the epics and their phase, the
  bootstrap steps, what is in flight, what is blocked, each decision request
  with the records it produced, and the next three actions.
- **The journal** is one file per day under
  [journal/](../state/orchestrator/journal/), appended to, never rewritten.
  [2026-12-01](../state/orchestrator/journal/2026-12-01.md) records the goal
  being set, the design's review rounds, and DR-001 opened from that review.
  [2026-12-02](../state/orchestrator/journal/2026-12-02.md) records DR-001
  answered `1A, 2A, 3A, 4A`, with records 0001–0004 written, and notes that the
  design already stated each outcome, so no other document changed; the same
  day, DR-002 was answered, records 0005–0007 were written, and writing those
  outcomes into the remote-runners spec, design and plans was queued as the
  first `ARB-docfix` run.
- **DR-001 onward** with their records:
  [DR-001](../decision-requests/DR-001-arbitron-promotion-safety.html), opened
  2026-12-01 from the review of the workflows design and answered 2026-12-02,
  with a chip that links its
  [four decision records, 0001 to 0004](../decisions/0001-server-maintenance-hold.md).
  [DR-002](../decision-requests/DR-002-arbitron-remote-runner-phase4-gaps.html)
  asks about the remote-runner phase-4 gaps and links
  [its records](../decisions/0005-first-turn-recovery-redispatch.md).
- **The epics record**, [epics.md](../state/epics.md), gives each slice of an
  epic its status and, where there is one, a link to its evidence.

What the books show:

- **The cycle in practice.** The status page is the state a session reads
  first, the journal is what each pass did, and the in-flight list is what a
  watch checks against the server. A later session does not need an earlier
  session's memory.
- **Decisions flowing back into the docs.** An answer becomes a numbered
  decision record, and the documents it changes state the outcome as the rule.
  Where the record already said what the answer says, the journal says so
  instead of inventing a change; where the answer reaches a spec, it is carried
  down to that spec's designs and plans as its own work.
