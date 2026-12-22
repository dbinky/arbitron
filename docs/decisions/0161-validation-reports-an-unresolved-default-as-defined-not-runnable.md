# 0161: validation reports an unresolved default as defined, not runnable

- **Source:** DR-075, question 1 (answered 1B, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** the METHOD-S2 slice; profile validation

## Decision

A bundled default profile whose model cannot be resolved is reported by validation as defined but not runnable: no model of its family could be resolved, so sign in to that vendor or add a connection for it. The message names the family and never a cause the code cannot prove. It no longer reads `UNKNOWN_PROFILE`. A profile whose named connection is missing is still reported with that connection's name. A finer, per-cause message may follow later.
