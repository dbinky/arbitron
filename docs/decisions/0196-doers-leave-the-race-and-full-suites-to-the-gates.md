# 0196: doers leave the race and full suites to the gate nodes

- **Source:** orchestrator, 2026-12-24 (ARB workflow prompt change; no gate changes)
- **Status:** Accepted

## Decision

ARB-slice's pass prompt and ARB-fix's fix prompt now tell the doer never to run the whole `cmd/arbitron` suite or the repository's whole test suite itself, nor to write a script that shards them. ARB-slice doers also never run `go test -race`; ARB-fix doers use `-race` only on the root test. A plan step that asks for the race, part or full gate is satisfied by the gate nodes, which run after every pass. Doers still run the root test and the packages they touched.

## Consequences

A slice doer that met a plan's closing "re-run under the race gate" step wrote its own eight-shard script and ran the whole `cmd/arbitron` suite under `-race`, timing out twice at high host load. That work duplicated the gate nodes. No gate is relaxed: the gates still run every suite, and a failing gate still fails the pass.
