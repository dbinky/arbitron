# 0124: the bundled doer runs Sonnet and the rescue runs Opus at medium effort

- **Source:** DR-052, question 1 (answered 1A with a note, 2026-12-15, by the owner). The note: "yes, but opus medium, instead of opus high".
- **Status:** Accepted
- **Applies to:** METHOD-S1 (the default profiles a fresh install runs on)

## Decision

A fresh install's `coder` follows `anthropic/sonnet`, and its `rescue` follows `anthropic/opus` at medium effort. Two strikes move a task to a stronger model, as the method's rule says.

## Consequences

- Fresh installs only: an existing install's profiles are never overwritten, and an admin can re-point either profile at any time.
- The METHOD-S1 plan is revised to these two values before its slice runs again.
