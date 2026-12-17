---
slice: METHOD-A1-instance-get-parent
title: Instance get shows a spawned run's parent to a caller who can view it
root_test: cmd/arbitron:TestInstanceGetParent_Root
entry_point: RegisterInstanceTools
scope_paths: [domain/engine/engine.go, domain/engine/instance_get_parent_test.go, domain/engine/linked_viewer.go, domain/engine/graph_state_test.go, adapter/sqlite/instance_repo.go, adapter/sqlite/instance_repo_test.go, adapter/apimap/instance.go, adapter/apimap/instance_test.go, adapter/apidto/, cmd/arbitron/, docs/slices/METHOD-A1-instance-get-parent.md]
produces: []
consumes: [Instance, GetInstance, RegisterInstanceTools]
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
it loads the parent through the repository. Unless the parent loads and
`canView` is true for it, it returns the run with every parent-owned
identifier cleared together: `ParentInstanceID`, `ParentNodeID`,
`GroupRunID` and `GroupTaskKey` (`GroupTaskKind` too, if set). That covers
a parent that is absent, one the caller cannot view, and any other
repository error on the parent read: the parent's visibility is then
unknown, so the link is hidden (nothing is disclosed) and the error is not
returned, so the request for the authorized run never fails because of its
parent. A caller who can view both still sees them. REST `GET
/instances/{id}`, the MCP `instance_get` tool and `arb instance get` all
read through `GetInstance`, so all three omit an unviewable parent. Every
other caller of `GetInstance` (`authorizeView` for trace and variable
reads, `InstanceLayoutSnapshot`, the cancel responses, the WebSocket stream
handler and the subtree event bridge) gets the same run, state and current
node as today, and none of them reads the parent fields, so none changes
behaviour.

Graph state needs the raw link: it reads `ParentNodeID` to render a
selected branch run's body (`contextNodeIDs`), then hides an unviewable
parent itself (`hideUnviewableParentLink`). So the authorization moves into
an unexported `(e *Engine) getAuthorized(ctx, id)` that loads and
authorizes the run and returns it unchanged; `GetInstance` calls it and
then applies the parent check. A new
`engine.LinkedViewer(e *Engine) InstanceViewer`
(`domain/engine/linked_viewer.go`) returns a viewer whose `GetInstance` is
`getAuthorized`, and `cmd/arbitron/main.go` passes `engine.LinkedViewer(eng)`
instead of `eng` to `NewGraphStateReader` only. Its output is then
unchanged.

`apidto.Instance` gains `ParentInstanceID *string`
(`json:"parentInstanceId,omitempty"`), set by `apimap.Instance` from
`inst.ParentInstanceID` when it is not nil, and omitted for a root run. If
`InstanceRepo` does not load `parent_instance_id` into the
`instance.Instance` that `GetInstance` returns, the slice makes it do so
(the column already exists).

## Task 1: The parent on get (root test)

- [ ] Add the root test `cmd/arbitron:TestInstanceGetParent_Root` in
  `cmd/arbitron/instance_get_parent_test.go`. It builds a domain stack the
  way `cmd/arbitron/queue_ancestors_wire_test.go` does and creates, through
  the instance repository, a root run `p` and a spawned child `c` of `p`
  (`ParentInstanceID: &p`, `ParentNodeID`, `SpawnMode` as that test sets
  them). It then builds an MCP server itself and calls the entry point
  directly: `srv := adaptmcp.NewServerWithDeps("root", "test",
  ds.mcpDeps())`, then `adaptmcp.RegisterInstanceTools(srv)`, and
  dispatches `tools/call` requests with `srv.MCPServer().HandleMessage`
  under `adminCtxForLocalUser`, decoding results as
  `lunaroute_connection_wiring_test.go`'s caller does. It asserts that
  `instance_get` for `c` returns `parentInstanceId` equal to `p`, and that
  `instance_get` for `p` has no `parentInstanceId` key. In the same test
  it first seeds two non-admin users through `ds.userRepo.Create` (as
  `cmd/arbitron/mcp_shapes_admin_test.go` seeds `shapeUserID`), `u1` and
  `u2`, since `instances.owner_id` must name a user. It creates a private
  root run `q` owned by `u2` and a child `d` of `q` owned by `u1`. Under the
  local admin, `instance_get` for `d` returns `parentInstanceId` equal to
  `q`; under `u1`'s identity, `instance_get` for `d` returns the run with
  no `parentInstanceId` key.
- [ ] In the same file add
  `TestInstanceGetParent_GraphStateRouteKeepsBranchBody`, through the
  production REST router as a non-admin: with the same two seeded users, it
  runs the `gs-fanout` workflow of `graph_state_e2e_test.go` (a
  `parallel_group` with branches) owned by `u2` and private, so its branch
  runs are created, and gives `u1` a branch run of its own to read (a
  branch child owned by `u1`, created through `ds.instanceRepo` with the
  group fields the running group writes). It then calls
  `GET /api/v1/instances/{branch}/graph-state` through
  `apiRouterAs(t, ds, u1Identity)` (`rest_parity_helpers_test.go`) and
  asserts the branch body's nodes are rendered and the response has no
  parent id, group run id or task key. Run it and confirm it passes on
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
  node set, and the four parent fields nil. Run
  `go test ./domain/engine/ -run GetInstance_HidesUnviewableParentLink -count=1`
  and confirm it fails on its assertions.
- [ ] Run
  `go test ./domain/engine/ -run TestGraphState_SelectedBranchRunShowsItsBodyAndHidesUnviewableParentLink -count=1`
  and confirm it passes against today's engine (the baseline). Its
  `gsViewer` (`domain/engine/graph_state_test.go`) records each id asked
  for and forwards to the real `Engine.GetInstance` (`inner: eng`).
- [ ] Make the parent check in `GetInstance` and the `getAuthorized` split
  from "The contract". Run
  `go test ./cmd/arbitron/ -run TestInstanceGetParent_GraphStateRouteKeepsBranchBody -count=1`
  and confirm it now fails (the branch body is lost, because `main.go`
  still passes the redacting `eng`). Then run
  `go test ./domain/engine/ -run 'GetInstance_HidesUnviewableParentLink|TestGraphState_SelectedBranchRunShowsItsBodyAndHidesUnviewableParentLink' -count=1`:
  the parent test passes and the graph-state test now fails, because the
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
  `cmd/arbitron/main.go` to `NewGraphStateReader` (after which
  `TestInstanceGetParent_GraphStateRouteKeepsBranchBody` passes again), the DTO field and its
  mapping, and the repository load if it is missing.
- [ ] Run the root test alone and see it pass, then
  `go test ./domain/engine/ ./adapter/apimap/ ./adapter/sqlite/ ./adapter/http/ ./adapter/mcp/ ./adapter/arbcli/ ./cmd/arbitron/ -count=1`;
  all pass.
