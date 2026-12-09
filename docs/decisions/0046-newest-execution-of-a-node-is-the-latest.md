# 0046: The newest execution of a node is its latest

- **Source:** DR-011, question 1 (answered 1C, 2026-12-09)
- **Status:** Accepted
- **Applies to:** the remote-runners epic branch; the `automatic-restart` regression

## Decision

The epic branch's rule stands for every node: the newest execution is the latest, so a resumed group walk's new row wins. The group-recovery test (`TestGroupResolutionBridge_GatherAndConversationReachFileAndPersistenceSinks`, case `automatic-restart`) reads the resolution's execution by its attempt number and checks the same facts about it: its conversation is closed, and its outcome.

## Consequences

No engine change. The next ARB-fix run for this regression is dispatched with that one test named as the edit this decision allows. Every other test stays protected by the tamper gate.
