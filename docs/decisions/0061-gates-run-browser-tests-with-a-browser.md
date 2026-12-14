# 0061: Gates run the browser tests, with a browser

- **Source:** DR-017, question 1 (answered 1A, 2026-12-13)
- **Status:** Accepted
- **Applies to:** the ARB gate image, the `go-tests` and `race` gates (`@lib/arb` gates), doer containers

## Decision

The gate image gains a headless Chromium. The `go-tests` and `race` gates run with `ARBITRON_REQUIRE_BROWSER=1`, so a browser test that skips fails the gate. Doers use the same image, so they can run the browser tests they change.

## Consequences

The image grows, and gates in `cmd/arbitron` slow down (CI's browser job takes about an hour). A baseline recorded without a browser no longer matches what the gate runs, so baselines are re-recorded with the new image before it gates any slice. The change to the image and to `@lib/arb` goes through its own reviewed PR with bats tests.
