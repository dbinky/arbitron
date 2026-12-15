## Summary

<!-- What this PR changes and why. -->

## Test plan

<!-- Commands you ran and their results. -->

## arb CLI rollout: per-server check-refs

<!-- Fill this section only in the PRs that deploy the arb CLI release (phases 1–4, then phase 5); delete it otherwise. Steps: docs/runbooks/arb-cli-rollout.md -->

Never write a hostname, IP address, port, URL or person's name here. Use the labels server A, server B, … and keep the mapping to real servers outside the repository. Record the scan identity as a role (for example "local-mode admin"), not a user name.

| Server | Phase | Exit | Scan identity | Scope complete | removed_tool (confirmed / candidate) | obsolete_field (confirmed / candidate) | changed_response (confirmed / candidate) | Disposition |
|---|---|---|---|---|---|---|---|---|
| server A | before |  |  |  |  |  |  |  |
| server A | after |  |  |  |  |  |  |  |

Add two rows per server (and per scan identity, if you ran the check under more than one). Disposition, per finding: `repaired` (which workflow or `@lib` file, and the command used), `not an MCP reference` (why), or `escalated` (escalation id). An after row is clean only when Exit is 0, stdout was empty and Scope complete is yes.

Completion requires both a completed Before row with every finding repaired or dispositioned and a clean After row for every server and scan identity; an After-only record never closes the rollout gate.
