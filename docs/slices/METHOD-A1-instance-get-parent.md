---
slice: METHOD-A1-instance-get-parent
title: Instance get shows a spawned run's parent to a caller who can view it
root_test: cmd/arbitron:TestInstanceGetParent_Root
entry_point: arbcli.Run
scope_paths: [domain/engine/engine.go, domain/engine/layout_access.go, domain/engine/instance_get_parent_test.go, domain/engine/linked_viewer.go, domain/engine/lookup_expired_test.go, domain/engine/graph_state_test.go, adapter/sqlite/instance_repo.go, adapter/sqlite/instance_repo_test.go, adapter/apimap/instance.go, adapter/apimap/instance_test.go, adapter/apidto/, cmd/arbitron/, docs/slices/METHOD-A1-instance-get-parent.md]
produces: []
consumes: [Instance, GetInstance, RegisterInstanceTools, arbcli.Run]
depends_on: []
---

# METHOD-A1-instance-get-parent

Found while planning the pause skill (METHOD-P7): `arb instance list` rows
carry `parentInstanceId`, but `arb instance get` does not. A caller holding
one run's id can read its parent today only from the graph-state endpoint
(`GET /instances/{id}/graph-state`, which returns `parentInstanceId` when
the caller can view the parent), which `arb` does not expose, or by paging
the list; `arb instance get` should carry it.
`apimap.Instance` (`adapter/apimap/instance.go`) never copies
`instance.Instance`'s `ParentInstanceID`. REST `GET /instances/{id}` and
the MCP `instance_get` tool both answer with `apimap.Instance`, and
`arb instance get` calls the REST route, so one mapping change reaches all
three. The response gains one optional field; no argument changes.

A caller may be able to view a spawned run but not its parent (a private
parent owned by someone else). The graph-state view already hides the link
for that caller (`hideUnviewableParentLink`, `domain/engine/graph_state.go`,
covered by
`TestGraphState_SelectedBranchRunShowsItsBodyAndHidesUnviewableParentLink`,
whose recording viewer `gsViewer` forwards to the real
`Engine.GetInstance`),
and `get` must do the same, in the service layer.

## The contract

`Engine.GetInstance` (`domain/engine/engine.go`), after it has authorized
the requested run, checks the parent link: when `ParentInstanceID` is set,
it loads the parent through the repository, under its own bounded
context: `context.WithTimeout(ctx, parentLookupTimeout)`, an unexported
constant of 250 milliseconds in `engine.go`, derived from the caller's
context so a cancelled request still stops it. Unless the parent loads and
`canView` is true for it, it returns the run with every parent-owned
identifier cleared together: `ParentInstanceID`, `ParentNodeID`,
`GroupRunID` and `GroupTaskKey` (`GroupTaskKind` too, if set). That covers
a parent that is absent, one the caller cannot view, and any other
repository error on the parent read: the parent's visibility is then
unknown, so the link is hidden (nothing is disclosed) and the error is not
returned, so the request for the authorized run never fails because of its
parent. A caller who can view both still sees them. REST `GET
/instances/{id}`, the MCP `instance_get` tool and `arb instance get` all
read through `GetInstance`, so all three omit an unviewable parent.

Callers that only authorize a run, and never read its parent fields, do
not make the parent read at all, so it cannot use up their context's
deadline before their own storage reads: `authorizeView` (trace, variable
history and intervention reads) and `InstanceLayoutSnapshot`
(`domain/engine/layout_access.go`) call `getAuthorized` (below) instead of
`GetInstance`, and `cmd/arbitron/main.go` passes `engine.LinkedViewer(eng)`
to `NewSubtreeEventBridge` as well as to `NewGraphStateReader`. The
remaining callers keep `GetInstance`: REST and MCP instance get (which
load the layout afterwards), the cancel responses, and the WebSocket
stream handler (which goes on to subscribe to the subtree, read history
and run interactive commands with the same context, and calls
`GetInstance` again for each waiting descendant and each interactive
target). For them each parent read gets a cancellation deadline: the
context passed to the repository expires at the earlier of
`parentLookupTimeout` from now and the caller's own deadline, and its own
timeout never cancels the caller's context. What this slice guarantees is
that deadline on the context it hands to the repository, and that any
error from the read hides the link. A read that returns after its
deadline also hides it: once the repository call returns, `GetInstance`
checks the lookup context: if `Err()` is non-nil (the caller cancelled,
or the deadline was recorded), or the current time is at or after the
lookup context's deadline (`Deadline()`, checked as well because a
context can report a nil `Err()` for a moment after its deadline passes;
the check is an unexported `lookupExpired(ctx context.Context, now
time.Time) bool` in `engine.go`, called with `time.Now()`), it hides the
link even when the parent loaded and is viewable, so a late
success never decides visibility. How promptly a read already waiting
inside the database returns at that deadline is the SQLite adapter's and
driver's behaviour, not changed here (the adapter passes the context to
`QueryRowContext` and configures a 5-second busy timeout, so a read
waiting on a lock may run past the deadline up to that timeout), and the
decoding after the row is read does not consult the context. So:
- with time to spare (the usual case, and every request with no deadline),
  a parent read that fails or is cancelled at its deadline hides the link,
  and the work that follows runs as today, with the time that read took
  taken from any deadline; a WebSocket connection that makes several
  lookups pays that for each;
- with less than 250 milliseconds left on the caller's deadline, the
  parent read's deadline is the caller's, and a slow read can use up the
  rest of it. `GetInstance` still returns the
  run, with the link hidden, and no error; the caller's following reads in
  that context then fail as they would have when its deadline passed
  anyway (REST and MCP instance get fall back to an unavailable layout, as
  they do today when the layout read fails; the WebSocket subtree
  subscription fails as it does today on an expired context).
A parent read that does not stall (an indexed primary-key read) adds only
its own time. Every caller gets the same run, state and current node as
today.

Graph state needs the raw link: it reads `ParentNodeID` to render a
selected branch run's body (`contextNodeIDs`), then hides an unviewable
parent itself (`hideUnviewableParentLink`). So the authorization moves into
an unexported `(e *Engine) getAuthorized(ctx, id)` that loads and
authorizes the run and returns it unchanged; `GetInstance` calls it and
then applies the parent check. A new
`engine.LinkedViewer(e *Engine) InstanceViewer`
(`domain/engine/linked_viewer.go`) returns a viewer whose `GetInstance` is
`getAuthorized`, and `cmd/arbitron/main.go` passes `engine.LinkedViewer(eng)`
instead of `eng` to `NewGraphStateReader` and `NewSubtreeEventBridge`
only. Their output is then unchanged.

`apidto.Instance` gains `ParentInstanceID *string`
(`json:"parentInstanceId,omitempty"`), set by `apimap.Instance` from
`inst.ParentInstanceID` when it is not nil, and omitted for a root run. If
`InstanceRepo` does not load `parent_instance_id` into the
`instance.Instance` that `GetInstance` returns, the slice makes it do so
(the column already exists).

## Task 1: The parent on get (root test)

- [ ] Add the root test `cmd/arbitron:TestInstanceGetParent_Root` in
  `cmd/arbitron/instance_get_parent_test.go`. It calls the shipped CLI's
  entry point, `arbcli.Run` (`adapter/arbcli/runner.go`), directly in the
  root test's own body (not through `runArb`, since the wiring gate reads
  only that body), against the production REST router. Each call builds an
  `arbcli.Env` as `runArbWith` (`cmd/arbitron/arb_inprocess_helpers_test.go`)
  does: `Args` `instance get <id>`, `Getenv` returning `ARB_SERVER` = the
  server URL and temp-dir `HOME` and `XDG_CONFIG_HOME`, `bytes.Buffer`
  `Stdout`/`Stderr`, `Stdin: strings.NewReader("")` (the runner refuses a
  nil `Stdin` before any request), `Now: time.Now`, a context-aware `Sleep`, and a fresh
  `Interrupt` channel; the test asserts on the returned exit code and the
  `Stdout` buffer. It also checks the MCP tool through the production constructor
  `newMCPServer(ds)` (`cmd/arbitron/main.go`). One subtest each:
  - visible parent, as the local admin: `startArbServer(t)` serves the
    production router with production auth; the test creates, through
    `srv.DS.instanceRepo`, a root run `p` and a spawned child `c` of `p`
    (`ParentInstanceID: &p`, `ParentNodeID`, `SpawnMode` as
    `queue_ancestors_wire_test.go` sets them). `arbcli.Run` with
    `instance get c` against `srv.URL` exits 0 and its stdout JSON has
    `parentInstanceId` equal to `p`; for `p` it exits 0 and its stdout has no
    `parentInstanceId` key. Through `newMCPServer(srv.DS)`,
    `tools/call instance_get` (dispatched with `MCPServer().HandleMessage`
    under `adminCtxForLocalUser`, results decoded as
    `lunaroute_connection_wiring_test.go`'s caller does) gives the same two
    answers.
  - unviewable parent, as a non-admin: `startArbServerAs(t, &u1Identity)`
    serves the production router as `u1`. Before inserting runs, the test
    seeds two non-admin users, `u1` and `u2`, through
    `srv.DS.userRepo.Create` (as `mcp_shapes_admin_test.go` seeds
    `shapeUserID`), since `instances.owner_id` must name a user. It creates
    a private root run `q` owned by `u2` and a child `d` of `q` owned by
    `u1`. The test first confirms through `srv.DS.instanceRepo` that `d`'s
    stored parent is `q`, then `arbcli.Run` with `instance get d` against
    `srv.URL` exits 0 and its stdout has no `parentInstanceId` key; and
    `instance_get` for `d` through `newMCPServer(srv.DS)` under `u1`'s
    identity returns the run with no `parentInstanceId` key.
- [ ] In the same file add
  `TestInstanceGetParent_GraphStateRouteKeepsBranchBody`, through the
  production REST router as a non-admin: with two seeded users as above, it
  runs the `gs-fanout` workflow of `graph_state_e2e_test.go` (a
  `parallel_group` with branches) owned by `u2` and private, so its branch
  runs are created, and gives `u1` a branch run of its own to read (a
  branch child owned by `u1`, created through `ds.instanceRepo` with the
  group fields the running group writes). It then calls
  `GET /api/v1/instances/{branch}/graph-state` through
  `apiRouterAs(t, ds, u1Identity)` (`rest_parity_helpers_test.go`) and
  asserts the branch body's nodes are rendered and that the selected
  run's execution context, `contexts[0]` (the one
  `hideUnviewableParentLink` clears), has no `parentInstanceId`,
  `groupRunId` or `taskKey`. Task keys elsewhere in the response, such as
  the definition-level ones under `layout.owner`, are not part of the
  check. Run it and confirm it passes on
  today's code (the baseline).
- [ ] Run `go test ./cmd/arbitron/ -run TestInstanceGetParent_Root -count=1`
  and confirm it fails.
- [ ] Add `domain/engine/instance_get_parent_test.go` with
  `TestGetInstance_HidesUnviewableParentLink`, against today's
  `GetInstance`: a non-admin who can view a child but not its parent gets
  the child with `ParentInstanceID`, `ParentNodeID`, `GroupRunID` and
  `GroupTaskKey` nil; a viewer of both gets them set; an admin gets them
  set; a child whose parent row is missing gets them nil; and when the
  repository's `Get` for the parent returns an error other than
  `ErrNotFound` (a wrapping fake repository), `GetInstance` for the child,
  even for an admin, returns the child with no error, its state and current
  node set, and the four parent fields nil.
  In the same file add `TestGetInstance_StalledParentLookupIsBounded`,
  with a wrapping repository fake whose `Get` for the parent's id blocks
  until its context is done and records that context's deadline. With a
  caller context that has no deadline, the recorded deadline is set and no
  more than 250 milliseconds after the moment the fake's `Get` for the
  parent was called (recorded by the fake, after the child's lookup and
  authorization), `GetInstance` returns
  the child, the parent fields nil and no error, and the caller's context
  is not cancelled (`ctx.Err()` is nil), so a following repository read in
  it succeeds. With a caller context whose deadline is 100 milliseconds
  away, the recorded deadline equals the caller's deadline (not a later,
  detached one), and `GetInstance` returns the child the same way. And
  with a fake that waits until its context's deadline has passed and then
  returns the parent with no error (a parent the caller can view),
  `GetInstance` returns the child with the parent fields nil. And add
  `TestLookupExpired` in `domain/engine/lookup_expired_test.go` (an
  internal test, `package engine`): for a stub
  context whose `Err()` returns nil and whose `Deadline()` is one
  millisecond before `now` (as a context can report before its
  cancellation is recorded), `lookupExpired` is true; it is true for a
  context with a non-nil `Err()`; and false for one with no error and a
  deadline after `now`, or with no deadline.
  And add `TestViewOnlyCallers_SkipParentRead`, with a repository fake
  that counts `Get` calls per id: `GetInstance` for a child reads the
  parent's id once, while reading the child's trace (through
  `authorizeView`) and its layout snapshot (`InstanceLayoutSnapshot`) never
  reads the parent's id. Run
  `go test ./domain/engine/ -run 'GetInstance_HidesUnviewableParentLink|GetInstance_StalledParentLookupIsBounded|ViewOnlyCallers_SkipParentRead|LookupExpired' -count=1`
  and confirm the package fails to compile (`lookupExpired` does not
  exist yet); after adding a stub `lookupExpired` that returns false,
  confirm all four fail on their assertions (today `GetInstance`
  never reads the parent and never clears its fields).
- [ ] Run
  `go test ./domain/engine/ -run TestGraphState_SelectedBranchRunShowsItsBodyAndHidesUnviewableParentLink -count=1`
  and confirm it passes against today's engine (the baseline). Its
  `gsViewer` (`domain/engine/graph_state_test.go`) records each id asked
  for and forwards to the real `Engine.GetInstance` (`inner: eng`).
- [ ] Make the parent check in `GetInstance` and the `getAuthorized` split
  from "The contract", with `authorizeView` and `InstanceLayoutSnapshot`
  calling `getAuthorized`. Run
  `go test ./cmd/arbitron/ -run TestInstanceGetParent_GraphStateRouteKeepsBranchBody -count=1`
  and confirm it now fails (the branch body is lost, because `main.go`
  still passes the redacting `eng`). Then run
  `go test ./domain/engine/ -run 'GetInstance_HidesUnviewableParentLink|GetInstance_StalledParentLookupIsBounded|ViewOnlyCallers_SkipParentRead|TestGraphState_SelectedBranchRunShowsItsBodyAndHidesUnviewableParentLink' -count=1`:
  the parent, stalled-lookup and view-only tests pass and the graph-state
  test now fails, because the
  redacting `Engine` viewer has cleared `ParentNodeID` and the branch
  body's nodes are lost.
- [ ] Add `domain/engine/linked_viewer.go` with `LinkedViewer`, and in
  `domain/engine/graph_state_test.go` change the shared fixture's viewer
  (`newGSFixture`) from `&gsViewer{inner: eng}` to
  `&gsViewer{inner: engine.LinkedViewer(eng)}`, matching the production
  wiring. `gsViewer` still records every id asked for, so the
  authorization assertions (`wasAsked`) hold, and no assertion of any
  graph-state test changes: the selected branch run again renders its
  body's nodes with no `ParentInstanceID`, `GroupRunID` or task key in its
  execution context.
  Add to `TestGetInstance_HidesUnviewableParentLink` that
  `LinkedViewer(e).GetInstance` returns the parent fields set for the
  non-admin while still refusing a run that caller cannot view.
  Run `go test ./domain/engine/ -count=1`; all pass.
- [ ] In `adapter/apimap/instance_test.go` add a test that `Instance`
  copies a non-nil `ParentInstanceID` and leaves the field nil (absent from
  the JSON) for a root run; if `InstanceRepo.Get` does not load
  `parent_instance_id`, add a test in `adapter/sqlite/instance_repo_test.go`
  that it does. Run `go test ./adapter/apimap/ ./adapter/sqlite/ -count=1`
  and confirm the new tests fail.
- [ ] Make the rest of "The contract": `LinkedViewer` wired in
  `cmd/arbitron/main.go` to `NewGraphStateReader` and
  `NewSubtreeEventBridge` (after which
  `TestInstanceGetParent_GraphStateRouteKeepsBranchBody` passes again), the DTO field and its
  mapping, and the repository load if it is missing.
- [ ] Run the root test alone and see it pass, then
  `go test ./domain/engine/ ./adapter/apimap/ ./adapter/sqlite/ ./adapter/http/ ./adapter/mcp/ ./adapter/arbcli/ ./cmd/arbitron/ -count=1`;
  all pass.
