# 0131: the runner tools get arb commands; runner keys are excluded

- **Source:** DR-056, question 1 (answered 1A, 2026-12-16, by the owner)
- **Status:** Accepted
- **Applies to:** the remote-runners epic; the arb CLI parity rule (#123)

## Decision

The arb CLI gets commands for eight runner MCP tools: runner_list, runner_get, runner_events, runner_cordon, runner_uncordon, runner_drain, runner_update and runner_source_probe. The three runner-key tools (runner_key_create, runner_key_list, runner_key_revoke) get a CLI exclusion in the parity table, for the same reason as API tokens: credential management stays out of the CLI, so a new key never lands in terminal history or logs.

## Consequences

- The commands are built as ARB slices on the remote-runners branch before ARB-epic runs, fixing TestParityTable and TestParityFixtures there.
- Runner keys stay managed through MCP, REST and the dashboard.
