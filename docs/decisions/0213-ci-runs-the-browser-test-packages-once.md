# 0213: CI runs `cmd/arbitron` and `adapter/renderreview` once, with a browser

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted

## Decision

The first Go step in CI leaves out `cmd/arbitron` and `adapter/renderreview`. `test-render` runs both whole, with a browser. A separate `-run '^TestBrowserGate_'` line keeps five tests in the ordinary CI Go step. `make test` is unchanged. The five kept tests run through a plain `go test`, so they do not get 0128's re-run.

In the green CI log for commit `cc3a663d`, every test in the two packages that passes without a browser also passes with one, except those five `TestBrowserGate_*` tests, which skip themselves when a browser is required.

## Consequences

Accepted cost: apart from those five tests, the ordinary CI Go step no longer covers these two packages, so a failure there shows up later in the job. See Part A3 of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
