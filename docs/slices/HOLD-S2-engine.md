---
slice: HOLD-S2-engine
title: While held, the engine refuses retries and interactive sends, and reports its walkers
root_test: cmd/arbitron:TestMaintenanceHold_EngineRefusesAndReports_Root
entry_point: initDomain
depends_on: [HOLD-S1-queue]
scope_paths: [domain/engine/, domain/queue/admission_barrier.go, domain/queue/admission_barrier_test.go, adapter/sqlite/instance_activity.go, adapter/sqlite/instance_activity_test.go, adapter/sqlite/instance_repo.go, adapter/sqlite/instance_repo_stamp_test.go, adapter/http/, cmd/arbitron/, docs/slices/HOLD-S2-engine.md]
produces: [ErrMaintenanceHold, SetMaintenanceHold, WalkerInfo, Walkers, ActiveTurns, AdmissionBarrier, ActivityClock, LatestInstanceUpdate, HoldReport, HoldReporter, NewHoldReporter, GetHold]
consumes: [initDomain, Engine, Retry, HandleMessage, Manager, Hold, FlagFileHold, NewFlagFileHold, InstanceRepo, SystemHandler, RouterDeps, requireAdmin, FromContext, ErrUnauthenticated, ErrForbidden]
---

# HOLD-S2-engine

Decisions 0001, 0022, 0030 and 0031. HOLD-S1-queue stopped fresh admission
while the maintenance flag file exists. This slice stops the two remaining
ways to start work by hand (retry and an interactive send), and adds the
report that promotion's drain and the ARB-epic stalled-launch procedure read:
which instances have a walker and on which node, which have an interactive
turn in progress, and when an instance last changed.

## Covered, and not covered

Covered: `Engine.Retry` and the conversation handler's `HandleMessage`
refuse while held; the walker and turn report; the activity clock; the
admin-only `GET /api/v1/system/hold`.

Not covered, and not to be changed: work inside a walker already running
(its nodes, including an interactive node's or a group resolution's first
turn, run to completion; the drain waits for them); explicit resume of a
paused instance (allowed by design); the write fence (HOLD-S3); MCP tools (no
file under `adapter/mcp/` changes; an MCP caller gets the engine's error as
it does today).

## Contract (owned by this plan)

- **Error.** `engine.ErrMaintenanceHold`, a sentinel error.
- **Engine hold.** `func (e *Engine) SetMaintenanceHold(h queue.Hold)`, a
  setter like `SetScheduler`. No hold means today's behaviour.
- **Retry.** Its existing checks keep their order and errors:
  authorization (hidden, missing, forbidden), not failed, immutable group
  task. After them, one `walkersMu` critical section holds, in order: a live
  read of the hold (held: return an error wrapping `ErrMaintenanceHold`,
  nothing written), then every write Retry makes (variable edits, cursor,
  dismissal clear, the running transition) and the walker registration. A
  lock-held helper replaces the call into `enterRunning`, so nothing locks
  `walkersMu` twice. A hold raised at any point before that read refuses the
  retry with nothing written; one raised after it does not stop it, and the
  walker is already visible to the report.
- **Conversation.** The concrete handler from `NewConversationHandler` gets
  the hold through a constructor option or a setter on the concrete type;
  the `ConversationHandler` interface does not change. `HandleMessage` keeps
  `loadAndValidate` and its errors first (hidden, missing, forbidden, a
  viewing peer, wrong state). Then, under the turn lock that registers the
  turn in progress, it reads the hold: held, it returns an error wrapping
  `ErrMaintenanceHold` with nothing persisted and no provider call; clear, it
  registers the turn. The hold read and the turn registration happen under
  one mutex, which `ActiveTurns` also takes, released before any provider
  work (the in-progress set becomes a mutex-guarded map if it is a
  `sync.Map` today). The existing revalidation and the guard shared with
  `EndSession` and `AbandonSession` keep their behaviour.
- **Active turns.** `func (h *conversationHandler) ActiveTurns() []uuid.UUID`:
  instances with a registered turn, from registration until the turn returns.
- **Queue barrier.** `func (m *Manager) AdmissionBarrier()` in
  `domain/queue/admission_barrier.go`: acquires and releases the lock under
  which the queue's final hold read and `StartInstance` run, so any admission
  that passed its final clear read has registered its walker when the
  barrier returns. If `StartInstance` does not register the walker before
  returning, the barrier also waits for that registration.
- **Walker report.** `type WalkerInfo struct { InstanceID uuid.UUID; NodeID string; NodeType string; Since time.Time }`
  and `func (e *Engine) Walkers() []WalkerInfo`: under `walkersMu`, every
  live registration, sorted by `Since` then `InstanceID`. Live registrations
  are tracked by identity (each `*walkerReg`), so two under one instance id
  are both listed until each exits. `NodeID`/`NodeType` are the node the
  walker is executing (empty between nodes). A registration ends only when
  its walker has finished everything, including panic recovery and the
  terminal write (deregistration is the last deferred step), or when it
  parks. A cancelled or paused walker inside a node stays listed until the
  node returns.
- **Activity clock.** `type ActivityClock interface { LatestInstanceUpdate(ctx context.Context) (time.Time, error) }`
  in `domain/engine`, implemented on `*InstanceRepo` in
  `adapter/sqlite/instance_activity.go` with hand-written SQL (`SELECT
  MAX(updated_at) FROM instances`) through the repo's `db` and its existing
  nullable timestamp conversion. No migration; nothing under `queries/` or
  `generated/` changes; do not run `sqlc`. An empty table gives the zero
  time.
- **Honest timestamps.** `InstanceRepo.SetWaiting`, `SetWebhookFields` and
  `SetWebhookReceived` compute `updated_at` in Go before the write gets the
  database connection, so a write delayed behind the single connection can
  land with an old time. They stamp `updated_at` when the statement executes
  instead (by SQLite, in the format `timeToString` produces, or computed
  after the connection is held), so the clock never shows a write older than
  it is.
- **Report.** `type HoldReport struct { Held, Configured bool; Walkers []WalkerInfo; Turns []uuid.UUID; LastInstanceUpdate time.Time; QuietSeconds int64; Quiet bool }`;
  `NewHoldReporter(hold queue.Hold, barrier func(), walkers func() []WalkerInfo, turns func() []uuid.UUID, clock ActivityClock, now func() time.Time) *HoldReporter`;
  `Report(ctx) (HoldReport, error)`. Authorization comes first, in the
  service (AGENTS.md: authorization is a service-layer boundary): no
  identity in `ctx` returns `identity.ErrUnauthenticated`, a non-admin
  returns `identity.ErrForbidden`, and in both cases nothing else is called
  (not the hold, barrier, clock or samplers). Then, in order: read the hold; if held, call the
  barrier; capture `now`; sample walkers, then turns; then read the clock.
  Quiet is computed against the captured `now`, so a report that stalls
  between its samples can only under-state quiet. A nil hold gives
  `Held=false, Configured=false`. Stored timestamps have one-second
  precision, so the quiet interval starts at `LastInstanceUpdate + 1s`; with
  no instances at all it starts at the first report that saw the table
  empty, kept under a mutex and reset by any non-empty read. `QuietSeconds`
  is whole seconds since that start, never negative. `Quiet` needs no
  walkers, no turns and `QuietSeconds >= 10` (decision 0030). A clock error
  is returned, never a partial report. The report is a point-in-time
  observation of the one serving runtime; a drain needs `held: true` with
  the flag kept in place.
- **How decision 0022 uses it** (documentation for the stalled-launch
  procedure; nothing here enforces it). Read the spawning run's own
  workflow snapshot from `instance_get`. If it has no `timer_delay`,
  `webhook_wait` or interactive node, no timer, webhook receipt or session
  completion can requeue it after a terminal read, and the steps below
  apply as written. If it has one (`ARB-epic` has its dispatch timer), an
  earlier wake can still requeue it, so the steps run only across a held
  stop and start: raise the flag; stop the server and confirm the serving
  process has exited; with nothing serving, confirm in a read-only check of
  the database that the exact run is terminal (otherwise keep the
  reservations), so recovery has no timer or wake to re-arm for it; start
  the one replacement with the flag kept raised; then take every check
  below on it. The report must list no turn
  for the run either. First capture the hold's token and generation from
  `arb-admission.sh --sweep`. Then: the flag stays raised from the first
  check to the release; no Resume or Retry of the spawning run (including a
  cascade resume) is outstanding or issued; a successful **held** report (so
  the queue barrier ran) lists no registration for its id; then a fresh
  `instance_get` shows that exact run terminal; then one admin
  `instance_list` with `parent` set to it and `limit` 500 (a full page is
  inconclusive), fetching each candidate's detail and comparing its
  `arb_launch` input (from `instance_get`'s original variables) exactly,
  finds no child. Release with the captured `--token` and `--gen`; a stale
  generation restarts the checks. For a slice and review pair, release the
  review reservation first. Journal the release. Any error, unreadable
  candidate, match or ambiguity keeps the reservation.
- **HTTP.** `GET /api/v1/system/hold` beside the other `/system/*` routes,
  handled by `SystemHandler.GetHold`, admin only (`requireAdmin`). 200 JSON:
  `{"held", "configured", "walkers": [{"instance_id", "node_id", "node_type", "since"}], "turns": [ids], "last_instance_update": RFC 3339 or null, "quiet_seconds", "quiet"}`;
  `walkers` and `turns` are `[]`, never null. A report error is 500. The
  reporter reaches the handler through `RouterDeps`, filled in
  `domainStack.httpDeps`.
- **Refusals on the wire.** `POST /api/v1/instances/{id}/retry` answers 503
  with code `MAINTENANCE_HOLD`. A refused `interactive.send` gets the
  existing `interactive.error` frame with code `MAINTENANCE_HOLD` and a
  client-safe message, keeping `sourceInstanceId` on subtree streams.
- **Wiring.** `initDomain` gives the same `FlagFileHold` HOLD-S1 built to
  `SetMaintenanceHold` and to the conversation handler when
  `queue.holdflagpath` is set, and always builds the reporter (a nil hold
  when unset).

## Task 1: Retry refuses while held

- [x] Add `TestRetry_MaintenanceHold` in `domain/engine/retry_hold_test.go`, with a fake hold that answers a script of reads. See it fail.
- [x] Case: held from the start, with non-empty variable edits: `errors.Is(err, ErrMaintenanceHold)`; row, variables and dismissals unchanged; the executor never runs.
- [x] Case: the hold raised while authorization's lookup is blocked (channel), then the lookup released: the same result.
- [x] Case: while held, an unauthorized caller, a hidden instance and a non-failed instance get their existing errors.
- [x] Case: clear, or no hold set: the retry proceeds as today.
- [x] Add `ErrMaintenanceHold`, `SetMaintenanceHold` and the locked section with its helper; make it and every `domain/engine` test pass.
- [x] Run `go test ./domain/engine/` and `gofmt -l domain/engine`.

## Task 2: An interactive send refuses while held

- [x] Add `TestHandleMessage_MaintenanceHold` in `domain/engine/conversation_hold_test.go`, with a counting fake streaming provider. See it fail.
- [x] Case: an authorized send to a waiting session while held returns `ErrMaintenanceHold`; nothing persisted, no state change, no provider call.
- [x] Case: while held, a hidden caller and a viewing peer get their existing errors.
- [x] Case: a turn admitted while clear and blocked in the provider is in `ActiveTurns()` until the provider returns, also after the hold is raised.
- [x] Case: an `ActiveTurns()` snapshot racing a send paused at its clear read (channel) either sees the turn or the send is refused.
- [x] Case: clear, the send behaves as today; the existing `EndSession` concurrency tests still pass.
- [x] Give the concrete handler the hold, the check under the turn lock, and `ActiveTurns`; make it pass.
- [x] Run `go test ./domain/engine/ -run 'HandleMessage|Conversation|EndSession|Abandon'`.

## Task 3: The walker report and the queue barrier

- [x] Add `TestWalkers` in `domain/engine/walkers_test.go`, with a fake executor that blocks on a channel. See it fail.
- [x] Case: a walker inside a script node is listed with instance id, node id, node type and a non-zero `Since`; after the run ends it is not.
- [x] Case: `Pause` and `Cancel` of a walker blocked inside a spawn node leave it listed until the node returns; a parked walker is not listed.
- [x] Case: two registrations under one instance id (the first blocked in a spawn node, the second run to completion): the first stays listed until it returns.
- [x] Case: a node that panics while `SetFailed` is blocked on a channel: the walker stays listed until the terminal write finishes.
- [x] Case: a retry admitted on a clear read whose write is blocked (channel); the hold raised; `Walkers()` waits for the section and then lists the walker; only then is the executor released.
- [x] Add `TestAdmissionBarrier` in `domain/queue/admission_barrier_test.go`: a starter delayed (channel) after the final clear read makes `AdmissionBarrier` wait until it returns.
- [x] Track registrations by identity with their current node, move deregistration last, implement `Walkers` and `AdmissionBarrier`; make both pass with `-race`.
- [x] Run `go test -race ./domain/engine/ ./domain/queue/`.

## Task 4: The activity clock

- [x] Declare `ActivityClock` in `domain/engine`. Add `TestInstanceRepo_LatestInstanceUpdate` in `adapter/sqlite/instance_activity_test.go`. See it fail.
- [x] Case: an empty table gives the zero time.
- [x] Case: two rows with seeded, distinct `updated_at`: the later one; seeding the other later changes the result.
- [x] Implement `LatestInstanceUpdate` in `adapter/sqlite/instance_activity.go`; make it pass.
- [x] Add `TestInstanceRepo_StampsAtWrite` in `adapter/sqlite/instance_repo_stamp_test.go`, one subtest each for `SetWaiting` (with and without a deadline), `SetWebhookFields` and `SetWebhookReceived`.
- [x] In each subtest: hold the single connection (an open transaction) until the setter is seen waiting and a second boundary has passed; record the time just before releasing; the persisted `updated_at` is not earlier than that time truncated to the second.
- [x] See it fail, then stamp at execution in `instance_repo.go`; run `go test ./adapter/sqlite -run 'LatestInstanceUpdate|StampsAtWrite'`; make it pass.
- [x] Run `go test ./adapter/sqlite/ -run LatestInstanceUpdate`.

## Task 5: The report and its endpoints

- [x] Add `TestHoldReporter` in `domain/engine/hold_report_test.go`, table-driven. See it fail.
- [x] Rows: no identity (`ErrUnauthenticated`) and a non-admin identity (`ErrForbidden`), each with every collaborator a fake that fails the test if called; nil hold; held; a walker; a turn; stored update 10.0 s and 10.9 s before now (not quiet) and 11 s (quiet); a future update; an empty table first seen 9 s, then 10 s ago; an empty table that gains a row; a clock error.
- [x] Rows: the order of calls is hold, barrier (only when held), now, walkers, turns, clock; a fake clock advanced 11 s between the walker sample and the clock read still gives `quiet: false` for a recent update; concurrent reports are race-free under `-race`.
- [x] Add `TestSystemHandler_GetHold` in `adapter/http/system_hold_test.go`: admin 200 with the exact keys and `[]` lists; non-admin 403 (from `requireAdmin`); a reporter returning `identity.ErrUnauthenticated` 401 and `identity.ErrForbidden` 403 (mapped with `errors.Is`, so the service check holds even if the route check is removed); any other report error 500.
- [x] Add tests that a retry refused for the hold answers 503 `MAINTENANCE_HOLD`, and that an `interactive.send` over the real WebSocket handler gets the `interactive.error` frame with that code, keeping `sourceInstanceId` on a subtree stream.
- [x] Implement the reporter, `GetHold`, the route, the `RouterDeps` field and both refusals; make them pass.
- [x] Run `go test -race ./domain/engine/ -run HoldReporter` and `go test ./adapter/http/`.

## Task 6: Wiring, through the real stack

- [ ] Add the root test `cmd/arbitron:TestMaintenanceHold_EngineRefusesAndReports_Root` in `cmd/arbitron/maintenance_hold_engine_test.go`. See it fail.
- [ ] Setup: call `initDomain` in the test body with a temporary config (database, workspace, `queue.holdflagpath`), register `ds.Close` at once, call `ds.Start`, and build the router with `ds.routerDeps(nil, nil, nil, nil)` and `NewRouterFromDeps` as `layout_http_e2e_test.go` does. A cleanup always releases every blocked script and turn.
- [ ] Case retry: flag absent, the report says `configured: true, held: false`; run `fail.sh` (`exit 1`) to `failed`; create the flag; the report says `held: true`; the retry answers 503 `MAINTENANCE_HOLD` and the row stays `failed`; remove the flag; the report says `held: false` and the retry is accepted.
- [ ] Case walker: flag absent, start `wait.sh` (prints `{}` once a release file exists); the report lists its instance with the script node's id and type `script`, `quiet: false`; release it; poll with a deadline until the row is `completed` and no walker is listed.
- [ ] Case activity: set every instance's `updated_at` to a known time 20 s ago (direct SQL in the test); the report's `last_instance_update` equals it and `quiet` is true while no walker or turn exists.
- [ ] Case turn: build a second stack with `initDomainWithModelDependencies`, blocking the follow-up stream through `ModelDependencies.ProviderTransport`; drive an interactive node to a waiting session and wait until its walker is gone; set `updated_at` 20 s back; send a follow-up; raise the flag; the report shows no walkers, exactly that instance in `turns`, and `quiet: false`; a second send is refused with `ErrMaintenanceHold`; release the turn and poll until `turns` is empty.
- [ ] Case unset: with no path configured, the report says `held: false, configured: false`.
- [ ] Case settled: with the flag raised, no walker or turn, and `updated_at` set 20 s back, the report says `held: true`, empty `walkers` and `turns`, the seeded `last_instance_update` and `quiet: true`.
- [ ] Factor the reporter construction `initDomain` uses into one function in `cmd/arbitron`.
- [ ] Add `TestHoldReporterWiring` in `cmd/arbitron/maintenance_hold_reporter_test.go`: that function with a real `queue.Manager` whose starter is held on a channel after S1's final clear read; raise the hold; a report stays pending while the starter is held.
- [ ] Same test: release the starter, which registers a walker kept alive on a channel; the report completes and lists that instance; a no-op barrier fails the pending assertion (assert it).
- [ ] Wire the hold into the engine and the conversation handler, the barrier and the reporter into `domainStack.httpDeps`; make the root test and every `cmd/arbitron` test pass.
- [ ] Run `go test ./cmd/arbitron/` and `gofmt -l cmd/arbitron domain adapter`.
