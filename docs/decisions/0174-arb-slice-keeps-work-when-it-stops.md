# 0174: ARB-slice keeps its work when it stops

- **Source:** orchestrator, 2026-12-24, at a peer session's request after a halted slice lost about a day of work; reported to the owner the same day
- **Status:** Accepted
- **Applies to:** ARB-slice (extends 0109 and 0150, which cover ARB-review)

## Decision

Before ARB-slice ends halted (doer or rescue), stopped, or at its pass cap, it pushes the work tree's HEAD to the side branch `arb/<slug>-halt-<run8>`. It uses ARB-review's side-branch script and the same redaction check. The push is never forced and never goes to the PR branch. If the push fails, the run records that and ends the same way.

**Why:** the run's workspace and trusted clone are cleaned up after it ends, so a halted slice's commits were lost.
