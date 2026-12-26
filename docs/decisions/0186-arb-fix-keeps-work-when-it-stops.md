# 0186: ARB-fix keeps its work when it stops

- **Source:** owner, 2026-12-24
- **Status:** Accepted
- **Extends:** 0174

## Decision

Like ARB-slice (0174), ARB-fix pushes its work tree's HEAD to a side branch, `<branch>-halt-<run8>`, before every end that stops without a PR: a doer halt, a stop, the pass cap, no eligible second judge, a promotion to a slice, used-up review rounds and an invalid review. The push runs the same redaction check as finalize-pr, never goes to the PR branch and is never forced. If it fails, the run still ends where it would have, with `halt_push_failed` set.

## Consequences

A run that ends as completed has its workspace removed, so before this an ARB-fix halt lost any work its doer had not yet pushed. A run that fails is unchanged: it keeps its workspace for a retry.
