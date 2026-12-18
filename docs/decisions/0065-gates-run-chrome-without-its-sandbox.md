# 0065: Gates run Chrome without its sandbox and skip the sandboxed-launch tests

- **Source:** DR-020, question 1 (answered 1B, 2026-12-14)
- **Status:** Accepted
- **Applies to:** the `go-tests` and `race` gates (`@lib/arb` gates), the layout renderer's test helper; carries out 0061

## Decision

The gate container stays as it is: no network, every capability dropped, `no-new-privileges`, Docker's default seccomp profile. The gates run the browser tests with `ARBITRON_REQUIRE_BROWSER=1` and `ARBITRON_LAYOUT_BROWSERNOSANDBOX=true`, so Chrome launches without its own sandbox; the container is the boundary for branch code. An ARB run on main makes the renderer's test helper honour `ARBITRON_LAYOUT_BROWSERNOSANDBOX` (today it picks `--no-sandbox` only as root), and makes the subtests that deliberately launch a sandboxed Chrome skip, naming the reason, when that setting is on. CI, which can sandbox, keeps running them.

## Consequences

A slice that breaks a browser test fails its gates, as 0061 intended. The few sandboxed-launch subtests never run in the gates; a break there is caught by CI at the PR. The gate library change (setting the two variables) goes through its own reviewed PR with bats tests, after the test-helper run lands on main.

## Note (2026-12-18)

The container's seccomp provision is superseded by 0133: the gate container runs under the dev server's profile (`deploy/dev/seccomp-dev.json`), landed separately under 0144 (how it reaches the trusted gate is DR-068). The Chromium settings above are unchanged.
