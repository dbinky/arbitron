# 0130: the remote-runners epic runs on main's dispatcher, attended

- **Source:** DR-054, question 1 (answered 1A, 2026-12-16, by the owner)
- **Status:** Accepted
- **Applies to:** ARB-epic on the remote-runners branch; 0051, 0022–0028, 0111

## Decision

ARB-epic runs the remote-runners epic on the dispatcher already on main (epic-dispatch.sh and epic-cycle.sh). It does not wait for the commit-per-target dispatcher (0051). The orchestrator attends the run. Stalled launches, retries and replans are moved by orchestrator requests and new plan generations, and each one is journalled.

## Consequences

- The epic starts once its other prerequisites are done: main merged into the branch, its Linux baseline re-recorded, its fixtures and gate wording fixed, and the branch regressions fixed.
- 0051 stays accepted but unbuilt. It is built later, as ARB slices from a design note, only if attended recovery proves costly; the journal is the evidence.
- PR #85 still does not merge as it stands.
