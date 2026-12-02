# 0005: After a restart, an interactive first turn is stopped and re-run

- **Source:** DR-002, question 1 (answered 1A, 2026-12-02)
- **Status:** Accepted
- **Applies to:** remote runners, Phase 4 Task 10

## Context

A restarted server recovers interactive sessions. Later turns already adopt a live turn or stop it and resend the same message. The first turn had no rule, and the planned code would either deadlock or send the turn twice, because recovered ownership never reached the step the engine re-enters.

## Decision

On recovery, the server proves the old first turn has stopped, releases its ownership, and re-runs the step with the same rendered prompt and nonce. The first turn is never handed over live. Resolution first turns follow the same rule. A first-turn intent left open by a failed run is closed with a recorded outcome, so a retry is not blocked.

## Consequences

- The first answer streams again after a "turn restarted" notice; a remote first turn that was still running is wasted.
- Ownership never crosses goroutines, and Task 10 no longer depends on the unbuilt adopt path for first turns. A live handover can be added later as an optimisation.
