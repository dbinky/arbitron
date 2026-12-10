---
slice: RR-automatic-restart
title: The group-recovery test reads the resolution's execution by its attempt (decision 0046)
root_test: domain/engine:TestGroupResolutionBridge_GatherAndConversationReachFileAndPersistenceSinks
entry_point: NewGroupGatherReconciler
scope_paths: [domain/engine/, docs/slices/RR-automatic-restart.md]
produces: []
consumes: [NewGroupGatherReconciler, NodeExecutionRepo]
---

# RR-automatic-restart

On this branch the `automatic-restart` case of
`TestGroupResolutionBridge_GatherAndConversationReachFileAndPersistenceSinks`
(`domain/engine/group_resolution_integration_test.go`) fails at its final
`assert.Equal(t, 2, latest.Attempt)`: after `RecoverRun`, the engine runs
the group node once more, and that walk writes a new attempt-1 execution
after the resolution's attempt-2 one. Commit `02803da4` made the newest
execution of a node its latest (`started_at DESC, rowid DESC`), which
`TestSessionState_NewInvocationWinsOverOlderHigherAttempt` requires.

Decision 0046 (DR-011, answered 1C) keeps that rule for every node. The
test, not the engine, changes: in the `automatic-restart` case it finds the
resolution's execution by its attempt number and checks the same facts
about it. No non-test file changes: the scope is the package directory, which slice-check requires for the root test, but the only file this slice edits is `domain/engine/group_resolution_integration_test.go`. Every other case, and every other test,
stays as it is.

## Task 1: Read the resolution's execution by attempt

- [ ] Run the root test `domain/engine:TestGroupResolutionBridge_GatherAndConversationReachFileAndPersistenceSinks` (`go test ./domain/engine/ -run 'TestGroupResolutionBridge_GatherAndConversationReachFileAndPersistenceSinks'`) and see only the `automatic-restart` case fail, at the final attempt assertion (expected 2, actual 1).
- [ ] In the block after the gather is done, for the `automatic-restart` case only: list the parent's executions with `nodes.ListByInstance`, keep those with `NodeID == node`, and require exactly one with `Attempt == 2`. On it, assert what the test asserts today on `latest`: its resolution session is closed (`engine.IsOpenGroupResolutionSession` is false) and its attempt is 2. Do not compare timestamps or rely on list order.
- [ ] Before that closure assertion, require `engine.GroupResolutionIdentityOf` on the same execution's conversation to succeed, so a missing or malformed conversation fails the test rather than reading as closed.
- [ ] Keep the gather outcome assertion (`f.groups.snapshot(f.runID).Gather.Attempts[0].Outcome` equals `wantOutcome`, which is `instance.ResolutionOutcomeResolved` here) for every case, `automatic-restart` included, outside the case split. A closed session alone does not show that recovery recorded the outcome.
- [ ] Every other case keeps its current assertions on `latest` unchanged.
- [ ] Run `go test ./domain/engine/ -run 'TestGroupResolutionBridge_GatherAndConversationReachFileAndPersistenceSinks'` and see every case pass, then `go test ./domain/engine/ ./adapter/sqlite/` and `gofmt -l domain/engine/group_resolution_integration_test.go`.
