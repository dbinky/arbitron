---
slice: METHOD-A1-instance-get-parent
title: Instance get shows a spawned run's parent to a caller who can view it
root_test: cmd/arbitron:TestInstanceGetParent_Root
entry_point: arbcli.Run
scope_paths: [adapter/apimap/instance_parent.go, adapter/apimap/instance_parent_test.go, adapter/apidto/instance.go, adapter/http/instance_handler.go, adapter/http/instance_handler_test.go, adapter/mcp/tools_instance.go, adapter/mcp/tools_instance_test.go, cmd/arbitron/, docs/slices/METHOD-A1-instance-get-parent.md]
produces: [VisibleParentID]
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
REST `GET /instances/{id}` (`InstanceHandler.Get`,
`adapter/http/instance_handler.go`) and the MCP `instance_get` tool
(`instanceGetHandler`, `adapter/mcp/tools_instance.go`) both answer with
`apimap.Instance`, which never carries the parent, and `arb instance get`
calls the REST route. The response gains one optional field; no argument
changes.

A caller may be able to view a spawned run but not its parent (a private
parent owned by someone else). The graph-state view already hides the link
for that caller (`hideUnviewableParentLink`, `domain/engine/graph_state.go`,
covered by
`TestGraphState_SelectedBranchRunShowsItsBodyAndHidesUnviewableParentLink`,
and `get` must do the same, using the service layer's own authorization.

## The contract

- **Only the two detail reads gain a parent visibility check.** The REST
  and MCP detail handlers below are the only new callers. Nothing else
  changes, including the paths that already follow parent links: graph
  state (`hideUnviewableParentLink` in `domain/engine/graph_state.go`
  calls `GetInstance` on the parent id) and subtree streaming (the
  WebSocket interactive target check calls `SubtreeEventBridge.InSubtree`,
  which walks parent links through `parentOf`, reading them from the
  instance repository on cache misses) keep their existing traversal; the
  cancel responses, `authorizeView` and `InstanceLayoutSnapshot` are
  unchanged. The engine is not edited.
- **The visibility check is the service layer's own.** A new
  `apimap.VisibleParentID(ctx context.Context, svc InstanceGetter, inst
  *instance.Instance) (*string, error)` in `adapter/apimap/instance_parent.go`,
  where `InstanceGetter` is the one-method interface `GetInstance(ctx
  context.Context, id uuid.UUID) (*instance.Instance, error)` that the REST service and the
  MCP engine dependency already satisfy. For an already authorized `inst`:
  - `inst.ParentInstanceID` nil (a root run): returns nil, nil;
  - otherwise it calls `svc.GetInstance(ctx, *inst.ParentInstanceID)` with
    the request's own context. `Engine.GetInstance` authorizes that read
    exactly as it authorizes any read, and returns `instance.ErrNotFound`
    both for a parent that does not exist and for one the caller cannot
    view (it never reveals which). So: success returns the parent's id;
    an error matching `instance.ErrNotFound` returns nil, nil (the parent
    is gone or not the caller's to see; nothing is disclosed); any other
    error is returned, wrapped as `apimap.ErrParentLookup`.
- **An inconclusive lookup fails the read, never looks like a root run**
  (decision 0140, the owner's answer to DR-064).
  `InstanceHandler.Get` and `instanceGetHandler` call `VisibleParentID`
  after their existing `GetInstance` and set `ParentInstanceID` on the
  response (`apidto.Instance` gains `ParentInstanceID *string`,
  `json:"parentInstanceId,omitempty"`). When it returns an error, REST
  answers with `WriteError(w, 500, "INTERNAL_ERROR", "failed to resolve
  parent instance")` (which, like every 5xx, sends the body
  `{"error":"internal server error","code":"INTERNAL_ERROR"}` and logs only
  the status and code, discarding the message), the MCP tool returns through the existing
  `instanceInternalError` path, a tool error with code `INTERNAL_ERROR` and
  message `internal server error` (the shipped sanitized message, as for
  every other internal error in that file), and `arb instance get` therefore exits non-zero and writes
  its own error envelope to stderr (`adapter/arbcli/errors.go`: a nested
  error object with the REST code `INTERNAL_ERROR`, a message and the HTTP
  status). A successful response without
  `parentInstanceId` thus means the run has no parent the caller can see:
  for an admin, who can see every run, that is a root run or one whose
  parent has been deleted. The pause skill (METHOD-P7) relies on this: on
  an error it stops and reports the run, rather than guessing its
  ancestry.
- **Existing consumers of the detail route.** REST `GET /instances/{id}`
  has other callers: `arb instance watch` (`adapter/arbcli/instance_watch.go`)
  reads it for its first and terminal snapshots, `arb`'s interactive send
  (`adapter/arbcli/interactive_send.go`) reads it to check the run's state
  while waiting, and the dashboard's execution view loads it. The slice
  accepts two effects on them. The response can now carry the optional
  `parentInstanceId` (additive, omitted for a root run). The interactive
  send and the dashboard read only the fields they use and ignore it.
  `arb instance watch` reads `state` to decide when to exit and forwards
  the whole detail response as `arb.state.data` in the terminal snapshot
  it emits, so that snapshot now includes `parentInstanceId` for a run
  with a parent the caller can see, with no change to the watch code. And the new 500 adds one failure cause: a
  storage error, other than not-found, on the parent's primary-key read
  in the same request. That is the same class of failure as a storage
  error on the run's own read, which already answers 500 on this route
  today, and each of those callers already treats a 500 from it as it
  does today (the watch aborts its first snapshot, the interactive wait
  ends with that error, the dashboard shows its load error). Nothing in
  them changes, and none of them is edited.
- **The graph-state view is unchanged.** It keeps its own parent handling
  (`hideUnviewableParentLink`).

## Task 1: The parent on get (root test)

- [x] Add the root test `cmd/arbitron:TestInstanceGetParent_Root` in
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
  `newMCPServer(ds)` (`cmd/arbitron/main.go`). Three subtests: the first
  two against the production stack, the third against a fake server for
  `arb`'s side of the failure contract:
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
  - inconclusive lookup: an `httptest` server that answers the CLI's
    handshake, `GET /api/v1/health`, with 200 and `{"apiVersion":1}` (as
    `newFakeServer` in `adapter/arbcli/runner_test.go` does), and `GET /api/v1/instances/{id}`
    with 500 and the body `WriteError` writes for it,
    `{"error":"internal server error","code":"INTERNAL_ERROR"}`, recording
    each path it serves. `arbcli.Run` with `instance get <id>` against it
    exits non-zero, writes nothing to stdout, its stderr envelope's error
    carries code `INTERNAL_ERROR` and status 500, and the fake recorded a
    request to the instance path (so the failure is the get, not the
    handshake).
- [x] Run `go test ./cmd/arbitron/ -run TestInstanceGetParent_Root -count=1`
  and confirm it fails (no `parentInstanceId` on any get).
- [x] Add `adapter/apimap/instance_parent_test.go` with
  `TestVisibleParentID`, using a fake `InstanceGetter`: a root run gives
  nil and no error without calling the fake; a parent the fake returns
  gives its id; a fake `instance.ErrNotFound` (wrapped) gives nil and no
  error; any other fake error gives an error matching
  `apimap.ErrParentLookup` and no id; and the fake receives the caller's
  context unchanged. Run `go test ./adapter/apimap/ -run
  TestVisibleParentID -count=1` and confirm it fails to compile.
- [x] In `adapter/http/instance_handler_test.go` add
  `TestInstanceHandlerGet_Parent`, with the package's fake service: a
  child whose parent the fake returns answers 200 with `parentInstanceId`;
  a parent the fake reports as `instance.ErrNotFound` answers 200 with no
  `parentInstanceId`; a parent lookup error answers 500 with code
  `INTERNAL_ERROR`. In
  `adapter/mcp/tools_instance_test.go` add `TestInstanceGetTool_Parent`
  with `stubEngine`: the same three cases, the third as a tool error whose
  code is `INTERNAL_ERROR` and whose message is `internal server error`,
  both asserted. Run `go test ./adapter/http/ ./adapter/mcp/
  -run 'InstanceHandlerGet_Parent|InstanceGetTool_Parent' -count=1` and
  confirm both fail.
- [x] Add `apidto.Instance.ParentInstanceID`, `apimap.VisibleParentID` and
  `apimap.ErrParentLookup`, and call `VisibleParentID` from
  `InstanceHandler.Get` and `instanceGetHandler` as "The contract" says.
  Run the three tests above and see them pass.
- [x] Run the root test alone and see it pass, then
  `go test ./adapter/apimap/ ./adapter/apidto/ ./adapter/http/ ./adapter/mcp/ ./adapter/arbcli/ ./domain/engine/ ./cmd/arbitron/ -count=1`;
  all pass, including every existing graph-state, stream and cancel test
  (none of them changes).
- [x] Run `gofmt -l adapter cmd` and `go vet ./adapter/apimap/
  ./adapter/http/ ./adapter/mcp/ ./cmd/arbitron/`; both are clean.
