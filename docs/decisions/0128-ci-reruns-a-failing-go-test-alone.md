# 0128: CI re-runs a failing Go test alone before failing

- **Source:** the orchestrator, 2026-12-16, under the owner's standing authority over the PR and CI queue (0108, widened the same day).
- **Status:** Accepted
- **Applies to:** the Makefile's `test-go-fresh-ui` and `test-render` targets (CI's `make test-gate`); 0063, 0126

## Decision

CI's Go suites run through `scripts/ops/go-test-rerun.sh`, which applies 0063's rule to CI: a failing top-level test is re-run alone, up to three times, with `-count=1`, and fails the gate only if it fails every time. Anything that is not a plain test failure fails at once, in the full run or any re-run: a build error, a panic, a fatal error or a data race, a killed test binary, a test that never finished, a package that fails outside any test, a `go test` that fails without naming a test, more than ten failing tests. A re-run counts only if it reports no failure and passes the test and every subtest that failed in any run. The script's flags are an allowlist and it refuses test-selection flags in GOFLAGS. Each re-run's verdict is printed (`flaky:` or `failed every time:`), so flakes stay on record for their own fixes. `make test` stays plain `go test` for developers.

It is a hand-built bootstrap PR reviewed by another model family, as 0126 was. On the loaded shared runners, twelve different flaky tests each failed a code PR's test job, at 2–3 hours a re-run, and #201, which every ARB slice waits on, failed four runs in a row on four different flakes. The CI-S1 slice that was to carry this change could not be dispatched until #201 merged.

## Consequences

- A test that fails only rarely can pass CI; one that fails in the full run but passes alone is marked `flaky:` in the log.
- Up to ten tests can each add three solo runs to a failing job.
- CI-S1 no longer carries the re-run; it keeps the rest of its scope (classifying pushes, fork PRs, moving the remaining jobs to local runners).
