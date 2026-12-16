# 0034: Evidence gates defend against a fallible doer

- **Source:** the owner, in session (2026-12-06)
- **Status:** Accepted
- **Applies to:** every scripted evidence gate (red, kept, wiring) for Go and Vitest roots

## Decision

The gates catch honest mistakes and shortcuts structurally. Examples are a fixture or hook failure taken as a reproduction, a focused test, an element returned but never rendered, the wrong module, a flaky rerun, and expected data or glob membership changing beside the fix. They do not try to stop test code written to forge evidence. Test code runs in the same process as anything that records it, so it can forge what it likes. Refusing by script the names reserved for the gates is the gates' share of that defence. Deliberate forgery is caught by the tamper gate and the cross-family judge. The same rule holds for Go and Vitest.

## Consequences

Reviews of evidence gates judge them against this model. A finding that needs test code built to forge evidence is recorded as a residual for the judge, not a gate change.
