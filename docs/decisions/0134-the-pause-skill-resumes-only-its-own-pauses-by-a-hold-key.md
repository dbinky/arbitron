# 0134: the pause skill resumes only its own pauses, by a hold key; arb instance list gains --include-dismissed

- **Source:** DR-059, questions 1 and 2 (answered 1A, 2A, 2026-12-17, by the owner)
- **Status:** Accepted
- **Applies to:** the pause skill (METHOD-P7), the engine's pause and resume, the MCP instance_list tool and the arb CLI

## Decision

1. A pause can carry a hold key (`arb instance pause --hold <key>`), stored with the pause. `arb instance resume --hold <key>` restores the run only while its current pause still carries that key, checked in the same database write. A different pause replaces the key, so the skill's resume then does nothing and reports the run. The skill resumes automatically, and only its own pauses. The engine slice lands first.
2. The MCP `instance_list` tool gains an optional `includeDismissed` boolean (REST already takes it), and `arb instance list` gains `--include-dismissed`. With it, no row is dropped after paging.

## Consequences

- Built by the method session's ARB runs: the engine slice, then the skill and the list flag.
- `arb instance get` shows the run's parent under every option (METHOD-A1).
