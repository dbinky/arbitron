# 0181: a registration failure is never permanent

- **Source:** owner, DR-079 question 1 (A), 2026-12-24
- **Status:** Accepted
- **Refines:** 0177

## Decision

Built-in runner registration keeps retrying on its interval. A dispatch waiting on registration is ended only by its step's own timeout or by a cancel, never by a registration failure. The failure stays visible in runner reads (0176) the whole time.
