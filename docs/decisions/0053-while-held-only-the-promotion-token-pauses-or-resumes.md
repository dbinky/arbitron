# 0053: While held, only the promotion's token may pause, resume or claim runs

- **Source:** DR-014, question 2 (answered 2A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** the server hold (HOLD-S1/S3), `promote-prod.sh`

## Decision

While the hold flag names a promotion token, only that token may pause, resume or claim runs. Admins can still cancel.

## Consequences

A pause the promotion made is provably its own, so step 10 resumes exactly what it paused and nothing an operator paused. It is a server change, built through an ARB run, and a prerequisite, with 0052, of the first prod use of `promote-prod.sh`.
