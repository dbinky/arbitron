# 0081: The redaction check allows reserved domains and assignments to a `local` field

- **Source:** DR-027, question 1 (answered 1A, 2026-12-14: the owner took the recommended answer on every open request)
- **Status:** Superseded by [0084](0084-reserved-domain-allowance-withdrawn.md) (DR-030, 2026-12-15)
- **Applies to:** scripts/ops/redaction-check.sh; HOLD-S3 (the promotion write fence)

## Decision

A small redaction-check PR, with bats tests and a cross-family review, narrows the check in two exact shapes. It allows the domains reserved for documentation (`.example`, `.test`, `.invalid`) in addresses and host names, and it stops reading a selector ending in `local` as a host when code assigns to it. HOLD-S3's finalize then runs again on its existing commits.

## Consequences

The check gets slightly more permissive in those two shapes only; a real host under a reserved domain cannot exist. HOLD-S3 needs no new run, and its judged commits are the ones that merge. The write fence, the real dev dry run and the first promotion are unblocked once it finalizes.
