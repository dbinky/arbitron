---
slice: RR-group-resolution-budget
title: Give autonomous group resolution its own registration and turn budgets
depends_on: [RR-startup-no-network]
root_test: domain/engine:TestGroupResolutionRegistrationBudgetRoot
entry_point: StartResolution
scope_paths: [domain/engine/, domain/runner/dispatcher.go, docs/slices/RR-group-resolution-budget.md]
produces: [ResolutionTurnBudget, ResolutionTurnBudgetFromContext]
consumes: [NewGroupResolutionBridge, StartResolution, holdTurnLease, ContextWithStepIdentity, NewPlacementSink, runner.NewRoutingStreamSelector, runner.NewStepDispatcher, runner.RegistrationReader, runner.StepJob, runner.waitForRegistration, runner.callerValues, runner.WithOperationCaller, runner.NewEventRecorder, runner.NewExecutionStatusProjector, sqlite.NewRunnerRegistryRepo, sqlite.NewRunnerLedgerRepo, sqlite.NewPoolEventRepo]
---

# RR-group-resolution-budget

Target the epic branch `dev-remote-runners-2026-11-19-57bc840c` after
`RR-startup-no-network` (merged as #412). This is the dependent engine
slice required by decision 0187, named `RR-startup-resolution-deadline`
in the startup plan. R3 area engine. The narrow additional scope of
`domain/runner/dispatcher.go` is needed to consume the engine's turn
budget at the existing registration gate. It is R2 under
`scripts/arb/lib/risk.sh`, so there is still only one R3 area.
The existing composition root supplies the inputs and needs no edit.

## Grounding and contract

- Decisions 0185 and 0187 (on main, reflected in the merged startup
  plan's Task 3) refine 0177 and 0181. The Clarification in record 0185
  on main (2026-12-31) counts preparation before the registration wait
  against the first budget. With configured timeout T and autonomous
  turn start t0, the first budget covers preparation and registration
  together, ending no later than t0 + T. Following registration success
  within that budget the turn gets a full T for execution, so the
  end-to-end bound is 2T from t0. Registration failures are retried and
  do not themselves fail the turn or spend a retry. Ordinary capacity
  and slot waits retain their existing contracts.
- The remote-runners idea §§7–9, 15, execution/recovery sections of the
  spec, Phase 1 design §§3.5–3.6, Phase 4 design §§3.3–3.4 and shared
  contracts §§3, 19, 26 establish the dispatch identity, queued intent,
  stream and resolution resource/lease boundaries. Use the landed code
  for the current wiring. In `cmd/arbitron/main.go`,
  `initDomainWithModelDependencies` constructs
  `engine.NewGroupResolutionBridge` with `runnerPool.streams` and
  `time.Duration(cfg.LLM.TimeoutSeconds)*time.Second`.
  `newRunnerStack` in `cmd/arbitron/runner_wiring.go` uses the same LLM
  timeout for `runner.NewRoutingStreamSelector` and the dispatcher
  default. The current root does not supply SessionPins to that
  dispatcher, so the constructed selector takes the built-in
  stream-routing branch of `streamSelectorFor`. The session-aware
  selector also uses the same dispatcher and registration gate when
  supplied with pins and a valid resource descriptor. Preserve both
  paths, including resolution identity and resource validation in
  `group_resolution_resource.go` and `selectors_session.go`.
- `GroupResolutionBridge.StartResolution` applies
  `context.WithTimeout(ctx, b.turnTimeout)` before checking for an
  existing session, holding the turn lease, resolving the pinned
  agent profile, loading the prompt and calling
  `StreamChat`. It uses that same context while reading chunks and
  persisting the successful session, then cancels it on exit. This
  bound protects even against a provider that returns a nil or
  never-closed stream. The dispatcher already has a separate
  registration-only child context, but the enclosing bridge deadline
  caps both phases. A late registration leaves little turn time.
  The startup slice explicitly deferred this enclosing deadline.
- `runner.StepDispatcher.Dispatch` records the intent before
  `runOnce` enters `waitForRegistration`. That gate owns the first
  success signal, the existing registration capacity-wait status,
  independent timer, deadline-versus-readiness race, and abandonment
  of the queued intent. The existing `operationContext` and
  `callerValues` separate operation-owned timeouts from independent
  caller cancellation and carry the dispatch values across the
  transition. `adapter/runner/probe/confirm.go:DispatchConfirmer.Confirm`
  uses `WithOperationCaller` and `StepJob.RegistrationTimeout` /
  `OperationTimeout` with this mechanism. Its dispatcher-owned
  operation context is released when synchronous Dispatch returns.
  A resolution stream needs its fresh deadline to outlive that
  return and cover the engine's stream reader and session write,
  so the bridge must own its turn deadline and cancellation.
- Keep the bridge's positive configured `turnTimeout` as the source
  of both durations. Capture the first absolute deadline at turn
  entry, before any preparation. The remaining registration wait is
  bounded by that same deadline, including time spent acquiring the
  lease, resolving the profile, loading the prompt and recording the
  dispatch intent. If first registration is already complete,
  preserve the original autonomous deadline, including preparation,
  normal capacity and slot waiting and the stream-drain bound.
  Only an actual wait on first registration earns a fresh full
  autonomous turn budget at successful registration, before ordinary
  placement. The parent caller's earlier deadline or cancellation,
  and any lost resolution turn lease, can still terminate either
  phase. Refresh failure after first success cannot start another
  registration wait or reset a deadline. In particular, once
  registration has succeeded, a slot/capacity wait consumes the
  same autonomous turn budget it would consume on a ready server.
- Registration expiry returns the existing `context.DeadlineExceeded`
  through the bridge's stream-call error, with no assignment, no
  transient attempts and the intent abandoned. No open session or
  group-conflict event is produced. `FileGatherer.startSession`
  already ends the resolution attempt with
  `instance.ResolutionOutcomeError` and aborts the gather on that
  error; explicit caller cancellation follows its existing cancelled
  path. `interactive_turns.go:ClassifyTurnFailure` already recognizes
  deadline/cancellation as interruption for human turns. The
  autonomous first turn uses the gather result path and has no
  accepted-message receipt. Preserve the existing error chain, failed
  placement trace when applicable, and session success record/event.
  No new protocol, manifest field, persistent state, status code or
  retry policy is required. Human continuation, session moves and
  recovery remain on their existing paths.

## Task 1: Split the autonomous turn budget at actual registration success

- [x] RED: write `domain/engine:TestGroupResolutionRegistrationBudgetRoot` in a new `domain/engine/group_resolution_registration_test.go` (external `engine_test` package to avoid an engine-to-runner production dependency). Reuse the parent/group/conflict fixtures from `group_resolution_test.go` and the real repository construction in `group_resolution_integration_test.go`. Use `testing/synctest.Test` (as in `group_resolution_timeout_test.go`) for the real context timers and `time.Now` as the fake clock. Construct the actual `runner.NewStepDispatcher` with the migrated in-memory SQLite registry, ledger, event repo, real event recorder, status projector and notifier as in `newRunnerStack`; create the parent and invocation through their real repositories, and use the existing bridge, resolver, prompt and event capture fixtures as appropriate. Supply a real eligible built-in runner/source (known native agent binding, supported backend/model and available source, healthy runner with free slot), with the passive test RegistrationReader's FirstSuccess channel open even if rows are present from an earlier boot. Use the real `runner.NewRoutingStreamSelector` (and default backend wrapper as at the root) feeding the dispatcher, the same positive configured duration T for selector/dispatcher and bridge, and a controlled StepRunner that returns real stream chunks and records invocation, operation, staging directory, context deadline and execution start. Fake only external leaves, including source registration completion and the native runner; keep real placement, ledger, stream pump and bridge. Call `bridge.StartResolution(ctx, run, parent, req)` directly in the named test body. Synchronize on the durable queued registration wait (read ledger after `synctest.Wait`, or observe the actual ExecWaitingCapacity event); assert no assignment or native launch and no session row. In the success case close FirstSuccess at 0.8T after wait entry with immediate preparation using fake-time timers/channels, require real assignment/runner entry at registration success and a deadline T later, and hold the successful Done chunk until 0.9T after that entry. Retain this case and repeat it with preparation taking 0.8T from turn start (record t0 immediately before StartResolution) and registration succeeding at t0 + 0.95T, still within the first budget. Require the same full T after registration and successful completion at t0 + 1.85T with immediate placement, within the 2T end-to-end bound. The stream must stay live across the original enclosing deadline, persist exactly one succeeded resolution session row with the expected ref and response/session ID, placement fact and group-conflict event, and complete the same ledger job with one assignment attempt and no leaked slot. Assert the runner context is cancelled on bridge return. Use bounded fake-time watchdogs, joins and channel cleanup, including when assertions fail. No sleeps, wall-clock polling, direct dispatcher call in place of StartResolution, or fake selector that implements the budget split. Run `go test ./domain/engine -run '^TestGroupResolutionRegistrationBudgetRoot$' -count=1` now and observe RED at the premature deadline of the enclosing bridge scope.
- [x] Add `domain/engine:TestGroupResolutionRegistrationTimeout` to the same file, directly calling StartResolution with the same production-shaped fixture. Keep FirstSuccess open, report failing registration and issue repeated real notifier wakes. Record t0 immediately before StartResolution, give the pre-dispatch profile/prompt preparation a small controlled fake-time delay (less than T), and record the actual entry into the registration wait. Require the turn/job still waiting just before t0 + T. At t0 + T, including the preparation time, require the existing registration-timeout outcome: wrapped `context.DeadlineExceeded` through the stream-call error, nil ref, exactly one failed/abandoned queued intent with wait cleared, no assignment attempts, zero runner invocations and no success session, notification or group-conflict event. After this failure close FirstSuccess and prove no late execution. Check the caller remains live. This also catches resetting the wait on retry wakes or starting a full new registration timer after preparation. Run the test alone before implementation; the old enclosing deadline can already satisfy this bound, which must survive the handoff change.
- [x] Add `domain/engine:TestGroupResolutionRegistrationPreparationBudget` as a separate regression using the same fixture and timeout assertions. Record t0 immediately before StartResolution, occupy 0.8T in controlled profile/prompt preparation, and synchronize on the actual queued registration wait at t0 + 0.8T. With the caller still live, arrange first registration success at t0 + 1.1T (0.3T into the wait, longer than its remaining 0.2T but well within T from wait entry). At t0 + 0.99T require the same job still waiting with no assignment or runner invocation. Assert the wrapped registration-timeout `context.DeadlineExceeded` and nil ref at exactly t0 + T on the fake clock, with the same abandonment, no-attempt, no-session and no-event assertions. Deliver the scheduled first success and require no late placement or execution. Run this regression before changing production code alongside the failing root success cases. The old enclosing deadline can already satisfy the regression; a handoff that restarts the registration budget at wait entry must fail it. Retain all three tests.
- [x] Implement the narrowly scoped two-phase context handoff. In the engine, introduce a per-StartResolution `ResolutionTurnBudget` carried by context and exposed to the dispatcher through `ResolutionTurnBudgetFromContext`. It carries the configured T, the absolute first deadline t0 + T captured at turn entry, the lease-aware independent caller lifetime, and the active turn context owned by StartResolution. Use that first deadline throughout preparation and dispatch intent recording, and keep the direct-provider path bounded by it through the session write. Separate the bounded lease acquisition context from the lease renewal/lifetime context in `holdTurnLease` as needed (keep existing callers' semantics), keeping preparation and registration under the same first deadline even after lease acquisition, so retiring the initial deadline at registration success cannot terminate the still-held lease or the new turn. In the dispatcher, recognize the engine-owned budget only for that autonomous stream. Reuse `operationContext`, the `callerValues` mechanism from `registration.go` and the single existing `waitForRegistration` new-assignment gate. On actual pending first registration, use the existing registration gate with a cancellable child of the active first-phase context, which already carries the absolute deadline, all dispatch values and independent caller/lease cancellation. Use only the time remaining until t0 + T for the wait; do not start a new T at gate entry. Preserve the existing expiry-over-readiness rule against that absolute deadline, including a success signal observed at or after t0 + T. On first successful registration within that budget, discard the registration child and retire the initial deadline, start a fresh `context.WithTimeout` of the configured T from the independent caller/lease context with those same values, replace the dispatcher operation context and hand that context back to the engine-owned scope. No reset on initially-ready dispatch, adoption/replay, subsequent wake or reroute after first success. Preserve the existing expiry checks and abandonment path. Retain the original step identity, resource descriptor, invocation, placement sink, tool scope, and caller values. Ordinary stream selectors need no new job field: both enter the shared gate with the context stamped by StartResolution. The bridge must pick up the active context after StreamChat and use it for all chunk checks/selects, completion and session persistence; it owns cancellation of the active deadline on every exit, including errors. The dispatcher must use the same active context for placement, Run, pump and completion and must not release the engine-owned context on returning a channel. Keep the existing dispatcher-owned synchronous confirmation OperationTimeout/release semantics and ordinary routed adapters' timeouts. No `context.Background` or unqualified `WithoutCancel` may detach work from its caller or lease. No engine import of runner or adapters, no second registration reader or timer beside the existing dispatcher gate, and no calculation of a configured duration from an already elapsed deadline.
- [x] In the same test file add fake-time compatibility subcases to the root for registration success followed by a stalled stream that exceeds its full T, parent cancellation/deadline during registration and during the new turn, lease loss during the wait or turn (use the existing lease fixtures), and an already-registered runner. Assert correct error chains, cleanup/slot release and absence of a success session on failures. For ordinary capacity/slot waiting, use real registration-ready registry/ledger constraints (cordoned runner or a held slot) and verify those waits still consume the pre-existing autonomous bound; after delayed registration hold the constraint through the new bound and show no extra timeout phase. Verify first-success stays one-way even during a reported subsequent refresh failure. Include the session-aware selector with pins and a valid `engine.ResolutionResource` tagged on the root context, private WorkDir matching the request, so the actual descriptor route also reaches the shared gate; keep existing resource identity and affinity assertions. These cases must exercise the real gate and stream path. Preserve `TestGroupResolutionBridge_StartResolution_BoundsStalledAutonomousTurn`, `TestGroupResolutionBridge_StartResolution_ContextEndsBeforeStreamCompletion`, existing lease and group identity tests, and the startup dispatcher and confirmer tests.
- [x] GREEN: gofmt changed Go files, run the named root, expiry and preparation-budget regression tests independently with `-count=1`, then `go test ./domain/engine ./domain/runner ./adapter/runner/probe -count=1` and `go test ./cmd/arbitron -run '^(TestRunnerRegistrationTimeoutWiring|TestRunnerStartupNoNetworkRoot)$' -count=1`. Run the engine/runner packages under the race detector and the repository Go and architecture gates for this scope. Verify every case through the original entry point, without test deletions, skips, timeout increases, or out-of-scope edits. End this single task green.
