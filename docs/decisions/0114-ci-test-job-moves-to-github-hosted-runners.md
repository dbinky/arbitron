# 0114: The CI test job moves to GitHub-hosted runners after one trial

- **Source:** DR-046, question 1 (answered 1A, 2026-12-15, given in the method session as "take the default for all open DRs" and relayed to the books)
- **Status:** Accepted
- **Applies to:** .github/workflows/layout.yml's test job; the self-hosted runners

## Decision

One trial pull request runs the test job on ubuntu-latest and measures it against the 120-minute limit. If it fits, every pull request's test job runs there; the self-hosted runners keep the jobs that need them (books). If it does not fit, the trial's numbers come back as a decision request.

## Consequences

Less CI load on the host. Timing tests may flake differently on smaller machines until their test-defect fixes land. The change is an ordinary ARB run, R3 (a CI workflow file).
