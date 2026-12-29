# 0201: a resumed slice merges its target when it starts

- **Source:** DR-089, answered 1A by default at 2026-12-27 12:00 UTC
- **Status:** Accepted; confirmed by the owner on 2026-12-27

## Decision

When an ARB run resumes an existing work branch, init merges the current target into it before the doer starts, so the doer works on, and the gates judge, the same tree CI will test. A merge conflict halts the run with a decision request; no model resolves it. The merge commit uses the work-tree identity (record 0194). A fresh branch, cut from the current target, is unchanged.

## Consequences

Until this is built, the orchestrator catches resumed branches up by hand before a retry, and says so in the journal; two remote-runners slices were caught up that way. The change is built as its own slice on main.
