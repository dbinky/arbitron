# 0213: CI runs `cmd/arbitron` and `adapter/renderreview` once, with a browser

- **Source:** the owner approved the design on 2026-12-31
- **Status:** Accepted

## Decision

The first Go step in CI leaves out `cmd/arbitron` and `adapter/renderreview`. `test-render` runs both whole, with a browser. `make test` is unchanged.

The change lands only after a comparison of both runs' JSON results shows that every test that passes in the first run also runs in the second, so no test is lost.

## Consequences

Accepted cost: the ordinary CI Go step no longer covers these two packages, so a failure there shows up later in the job. See Part A3 of [the design](../designs/2026-12-31-test-suite-size-and-frequency.md).
