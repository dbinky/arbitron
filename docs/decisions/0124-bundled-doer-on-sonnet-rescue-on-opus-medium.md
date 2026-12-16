# 0124: the bundled doer runs Sonnet and the rescue runs Opus at medium effort

- **Source:** DR-052, question 1 (answered 1A with a note, 2026-12-15, by the owner). The note: "yes, but opus medium, instead of opus high".
- **Status:** Accepted
- **Applies to:** METHOD-S1 (the bundled default profiles)

## Decision

A fresh install's `coder` follows `anthropic/sonnet`, and its `rescue` follows `anthropic/opus` at medium effort. Two strikes move a task to a stronger model, as the method's rule says.

## Consequences

- Wherever the bundled candidate is seeded: on a fresh install, and on an upgraded install that lacks the alias (the new `rescue`, or a legacy `coder` it no longer has, decision 0073). Existing profiles keep their settings and are never overwritten, and an admin can re-point either profile at any time. DR-052's background said "fresh installs only"; it meant that no existing profile changes, and seeding a missing alias on upgrade follows decision 0073, which DR-052 did not alter.
- The METHOD-S1 plan is revised to these two values before its slice runs again.
