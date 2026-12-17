---
slice: METHOD-A6-hold-and-dismissed-flags
title: arb pauses and resumes with a hold key, and lists dismissed runs on request
depends_on: [METHOD-A5-pause-hold-engine]
root_test: cmd/arbitron:TestHoldAndDismissedFlags_Root
entry_point: RegisterInstanceTools
scope_paths: [adapter/mcp/tools_instance.go, adapter/mcp/tools_instance_test.go, adapter/mcp/deps.go, adapter/http/instance_handler.go, adapter/http/instance_handler_test.go, adapter/http/server_test.go, adapter/arbcli/commands_instance.go, cmd/arbitron/, docs/slices/METHOD-A6-hold-and-dismissed-flags.md]
produces: []
consumes: [PauseHold, ResumeHold, ErrPauseHoldReplaced, RegisterInstanceTools, InstanceListRequest]
---

# METHOD-A6-hold-and-dismissed-flags

The owner's answer to DR-059: question 1, option A (the pause skill resumes
only its own pauses, with a server-checked hold key) and question 2, option A
(`arb instance list` gains `--include-dismissed`). METHOD-A4 and METHOD-A5
built the hold key in storage and the engine; this slice exposes it, and the
dismissed-runs switch, on REST, MCP and `arb`. Every change is one optional
argument, so existing callers that send well-formed requests without
`hold` see no difference; the one change for them is that a REST pause or
resume request whose query string does not parse now fails with 400
(below). It touches one risk area,
the wire contracts (`adapter/mcp/tools_instance.go`), which the owner
approved in DR-059.

## The contract

- **Pause with a hold.** REST `POST /instances/{id}/pause` accepts an
  optional `hold` query parameter; the MCP `instance_pause` tool gains an
  optional string argument `hold`; `arb instance pause <id> --hold <key>`
  sends it (an arb `Arg` with `Source: SourceFlag`, `Flag: "hold"`,
  `Dest: DestQuery`, `DestName: "hold"`). Only an omitted `hold` selects
  the plain operation: REST first parses the query with
  `url.ParseQuery(r.URL.RawQuery)` and answers 400 `BAD_REQUEST` on a parse
  error without calling the engine (`r.URL.Query()` silently drops a
  malformed entry, which could hide a malformed `hold`). This is a
  deliberate change for malformed queries only: a pause or resume request
  whose query does not parse now fails with 400 even when it has no `hold`
  (today such a query is ignored). Every well-formed request that omits
  `hold` behaves exactly as today. The handlers then check
  presence on the parsed values (`.Has("hold")`),
  MCP checks whether the argument is in the request, and a `hold` that is
  present but empty is refused (REST 400 `BAD_REQUEST`, an MCP error
  result, and `arb` exits with that error) without calling the engine. A
  nonempty `hold` calls `Engine.PauseHold(ctx, id, hold)`; an omitted one
  calls `Pause` as today. The
  response is the same `{"status":"paused"}`.
- **Resume with a hold.** The same for `POST /instances/{id}/resume`
  (including the refusal of a present but empty `hold`, so an empty key
  can never fall through to a plain resume that lifts someone else's
  pause),
  `instance_resume` and `arb instance resume <id> --hold <key>`, calling
  `Engine.ResumeHold`. A replaced or missing hold comes back as today's
  not-paused conflict (`ErrPauseHoldReplaced` wraps `instance.ErrNotPaused`,
  so the existing sentinel table maps it, with the engine's message saying
  the hold was replaced). The response on success is the same
  `{"status":"resumed"}`.
- **Dismissed runs on request.** The MCP `instance_list` tool gains an
  optional boolean `includeDismissed`, passed into the
  `engine.InstanceListRequest` field that REST's `includeDismissed` query
  parameter already sets; `arb instance list --include-dismissed` sends it
  (`Type: TypeBoolean`, `Flag: "include-dismissed"`, `Dest: DestQuery`,
  `DestName: "includeDismissed"`). With it, no row is dropped after paging,
  so pages are exact. The tool's description stops saying dismissed runs
  are always omitted.
- **Interfaces.** The engine interfaces the handlers call
  (`adapter/mcp/deps.go`'s engine port and `adapter/http`'s instance
  service) gain `PauseHold` and `ResumeHold`; `*engine.Engine` already has
  them (METHOD-A5), and every test fake that implements those interfaces
  gains both, including `routerMockService` in
  `adapter/http/server_test.go` (passed to `NewRouterFromDeps`) and
  `stubEngine` in `adapter/mcp/tools_instance_test.go`. `cmd/arbitron/arb_inprocess_helpers_test.go`'s rule (every arb
  argument is an argument of its MCP tool) holds, since each new flag
  matches a new tool argument.

## Task 1: The flags reach the engine (root test)

- [ ] Add the root test `cmd/arbitron:TestHoldAndDismissedFlags_Root` in
  `cmd/arbitron/hold_dismissed_flags_test.go`. It boots the domain stack
  with `bootGraphStateStack(t)`, builds the MCP server with
  `adaptmcp.NewServerWithDeps("root", "test", ds.mcpDeps())` and calls the
  entry point `adaptmcp.RegisterInstanceTools(srv)`, dispatching
  `tools/call` through `srv.MCPServer().HandleMessage` under
  `adminCtxForLocalUser(t, ds)`, as `lunaroute_connection_wiring_test.go`
  does. One
  subtest each:
  - `instance_pause` with `hold: "h1"` on a waiting run, then
    `instance_resume` with `hold: "h1"`, returns it to `waiting`;
  - `instance_pause` with `hold: "h1"`, a plain `instance_pause` of the
    same run, then `instance_resume` with `hold: "h1"` returns an error
    result whose text says the hold was replaced, and the run is still
    `paused`;
  - `instance_pause` and `instance_resume` with no `hold` behave as today
    (for REST, every well-formed query without `hold`);
  - `instance_resume` and `instance_pause` with `hold: ""` return an error
    result and leave the run as it was, and
    `arb instance resume <id> --hold ""` exits non-zero and changes
    nothing;
  - with one run dismissed by the caller (through the dismissal repository),
    `instance_list` without `includeDismissed` omits it and with
    `includeDismissed: true` returns it.
  The same cases run once more through `arb` in process
  (`--hold`, `--include-dismissed`), as `arb_cli_e2e_test.go` drives `arb`.
- [ ] Run `go test ./cmd/arbitron/ -run TestHoldAndDismissedFlags_Root -count=1`
  and confirm it fails.
- [ ] In `adapter/http/instance_handler_test.go` add
  `TestPauseResume_HoldQuery`: a fake service records which of
  `Pause`/`PauseHold`/`Resume`/`ResumeHold` was called and with what key,
  for requests with `?hold=k` and with no `hold`; `?hold=` (present,
  empty) returns 400 and calls none of them; a malformed query such as
  `?hold=%zz` returns 400 `BAD_REQUEST` and calls none of them; a `ResumeHold` returning
  `ErrPauseHoldReplaced` maps to the not-paused conflict. In
  `adapter/mcp/tools_instance_test.go` add the matching
  `TestInstancePauseResume_HoldArg` and
  `TestInstanceList_IncludeDismissedArg` on `stubEngine`. Run
  `go test ./adapter/http/ ./adapter/mcp/ -run 'Hold|IncludeDismissed' -count=1`
  and confirm they fail.
- [ ] Make the changes in "The contract" (the tool arguments and
  descriptions, the handlers, the REST query reads, the arb `Arg` entries,
  the interface methods and every fake).
- [ ] Run the root test alone and see it pass, then
  `go test ./adapter/http/ ./adapter/mcp/ ./adapter/arbcli/ ./cmd/arbitron/ -count=1`;
  all pass, including the arb/MCP argument-parity test.
- [ ] Run `gofmt -l adapter cmd` and
  `go vet ./adapter/http/ ./adapter/mcp/ ./adapter/arbcli/ ./cmd/arbitron/`;
  both are clean.
