# 0097: A change with no failing test is an ARB-slice on its slice's branch

- **Source:** DR-036, question 3 (answered 3A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** HOLD-S3; decisions 0083 and 0084

## Decision

A change that cannot fail first (a rename, a test address moved) is a one-task ARB-slice whose root test is the slice's existing root test, which must still pass, scoped to the files that change, targeting the slice's own branch. Its PR merges into that branch. Decision 0083's “ARB-fix pass” reads as “a judged ARB pass”: for HOLD-S3 that is an ARB-slice targeting arb/hold-s3-fence, whose plan lands there through ARB-docfix (0095).

## Consequences

One short slice. ARB-fix keeps its reproduce-first safeguard.
