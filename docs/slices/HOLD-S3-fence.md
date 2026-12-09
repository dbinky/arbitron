---
slice: HOLD-S3-fence
title: While held, only the token named in the flag file may write workflows or libraries
root_test: cmd/arbitron:TestMaintenanceHold_WriteFence_Root
entry_point: initDomain
depends_on: [HOLD-S1-queue, HOLD-S2-engine]
scope_paths: [domain/identity/identity.go, domain/identity/identity_test.go, domain/workflow/write_fence.go, domain/workflow/write_fence_test.go, domain/workflow/write_fence_group_test.go, domain/workflow/service.go, domain/workflow/group_ops.go, domain/workflow/library_service.go, domain/workflow/backfill.go, domain/workflow/backfill_held_test.go, adapter/filesystem/flag_file_hold.go, adapter/filesystem/flag_file_fence.go, adapter/filesystem/flag_file_fence_test.go, adapter/http/auth_middleware.go, adapter/http/auth_middleware_test.go, adapter/http/auth_middleware_token_id_test.go, adapter/http/workflow_handler.go, adapter/http/workflow_handler_fence_test.go, adapter/http/workflow_admin_handler.go, adapter/http/library_routes.go, adapter/http/workflow_admin_fence_test.go, adapter/mcp/write_fence_test.go, cmd/arbitron/, docs/slices/HOLD-S3-fence.md]
produces: [TokenID, ErrWriteFenced, WriteFence, SetWriteFence, FenceWriter]
consumes: [initDomain, WriteJSON, ErrorResponse, Service, BackfillRegistry, MutationGate, LibraryWrite, LibraryDelete, Identity, FromContext, LocalAdminIdentity, TokenRepository, HashToken, ParsePrefix, ErrUnauthenticated, ErrForbidden, AuthMiddleware, NewAuthMiddleware, WorkflowHandler, WriteError, RouterDeps, NewRouterFromDeps, RegisterAllTools, Hold, FlagFileHold, NewFlagFileHold, HoldFlagPath, NewEdgeAuthMiddleware, ErrMutationPending, startMCPStack]
---

# HOLD-S3-fence

Decisions 0001 and 0029, design §9b ("Write fence"). HOLD-S1-queue stopped
fresh admission while the maintenance flag file exists and HOLD-S2-engine
stopped retries and interactive sends. This slice is the last part of the
server hold: while the flag file exists, the server refuses every workflow and
library write except from the one API token the flag file names. Promotion
mints that token, names it in the flag, applies and (if need be) rolls back
its change set with it, and revokes it at the end. With no other writer
possible between its snapshot and its rollback, everything the snapshot
records absent and the script then created was created by the script. For
that to hold across a restart, a server that starts while held also writes
no workflow or library file of its own.

The fence is what this slice ships. It does not ship promotion, and it does
not make every rollback safe by itself: what a read proves, which deletions
a rollback may make, and who keeps other processes away are stated below as
rules binding on promotion, each narrowed to what the server on base really
does. Where the server offers no way to meet a rule, promotion must stop,
and the gap is listed under "Decision requests".

It depends on HOLD-S2-engine for ordering and for the wire code: it edits the
same composition root and HTTP package, and its refusal uses the same
`MAINTENANCE_HOLD` code S2 gives a refused retry.

## Covered, and not covered

Covered: every public write on `domain/workflow.Service`, which is the one
place REST and MCP both go through. The write paths on base, each fenced:

- `Service.Create` (`domain/workflow/service.go:285`): REST `POST /workflows`
  (`adapter/http/workflow_handler.go:574`), MCP `workflow_create`
  (`adapter/mcp/tools_workflow.go:323`).
- `Service.Update` (`service.go:339`): REST `PUT /workflows/{name}`
  (`workflow_handler.go:609`), MCP `workflow_update` (`tools_workflow.go:364`).
- `Service.UpsertGroup` and `Service.DeleteGroup`
  (`domain/workflow/group_ops.go:60`, `:126`): MCP `workflow_group_upsert`
  and `workflow_group_delete` (`adapter/mcp/tools_workflow_group.go:78`, `:129`).
  Both load the workflow (`Service.Load`) before they write, so they are
  admitted before that load, not inside `mutate` (see the contract).
- `Service.WriteFile` (`service.go:396`): REST `PUT /workflows/{name}/files/*`
  (`workflow_handler.go:731`), MCP `workflow_write_file` (`tools_workflow.go:564`).
- `Service.DeleteFile` (`service.go:415`): REST `DELETE /workflows/{name}/files/*`
  (`workflow_handler.go:766`), MCP `workflow_delete_file` (`tools_workflow.go:608`).
- `Service.Delete` (`domain/workflow/delete.go:87`): REST `DELETE /workflows/{name}`
  (`workflow_handler.go:630`), MCP `workflow_delete` (`tools_workflow.go:395`).
- `Service.Publish` (`service.go:684`): REST `POST /workflows/{name}/publish`
  (`workflow_handler.go:410`), MCP `workflow_publish` (`tools_workflow.go:650`).
- `Service.SetVisibility` (`service.go:895`): REST `PUT /workflows/{name}/visibility`
  (`workflow_handler.go:448`), MCP `workflow_set_visibility` (`tools_workflow.go:685`).
- `Service.Copy` (`service.go:803`): REST `POST /workflows/{name}/copy`
  (`workflow_handler.go:487`), MCP `workflow_copy` (`tools_workflow.go:721`).
- `Service.Rename` (`domain/workflow/rename.go:49`), `Service.Unpublish`
  (`delete.go:179`), `Service.Duplicate`, `Archive`, `Unarchive` and
  `TransferOwnership` (`domain/workflow/admin_ops.go:29`, `:109`, `:115`,
  `:170`): MCP (`tools_workflow.go:757`, `:777`, `:804`, `:824`, `:844`,
  `:872`) and REST `POST /workflows/{name}/rename`, `/duplicate`,
  `/unpublish`, `/archive`, `/unarchive` and `/transfer`
  (`adapter/http/server.go:370`-`:375`, `workflow_admin_handler.go`), whose
  errors go through `writeLifecycleError` (`workflow_admin_handler.go:307`).
- The group operations: MCP `workflow_group_upsert` and
  `workflow_group_delete`, and REST `PUT` and `DELETE
  /workflows/{name}/groups/{nodeId}` (`server.go:379`, `:380`), whose errors
  go through `writeGroupError` (`workflow_admin_handler.go:341`).
- `Service.LibraryWrite` and `Service.LibraryDelete`
  (`domain/workflow/library_service.go:94`, `:101`): MCP `workflow_write_file`
  and `workflow_delete_file` with `name: "@lib"`
  (`adapter/mcp/tools_library.go:136`, `:150`), and REST `PUT` and `DELETE
  /workflows/@lib/files/*` (`workflow_handler.go:823`, `:881`, routed to
  `library_routes.go`), whose errors go through `writeLibraryError`
  (`library_routes.go:56`).

Also covered: reading a bearer token in local mode (decision 0029), the
token field of the flag file, the refusal on REST and on MCP, and the two
startup steps that can create a workflow or library path without a caller,
and the one that can rewrite a manifest without a caller:

- `migrateFlatStore` (`cmd/arbitron/flatstore_migrate.go:54`, called from
  `initDomain`, `cmd/arbitron/main.go:744`): moves flat workflow folders
  into the default user's private scope.
- `seedSampleWorkflows` (`cmd/arbitron/sample_seed.go:24`), run by the
  `seedWorkflows` closure from `initDomain` (`main.go:986`) and again from
  `Start` (`main.go:1654`): creates sample workflows and `_lib` files
  through the repository and the library store
  (`domain/samples/seeder.go:134`, `seeder_revision.go:141`,
  `seeder_lib.go:57`), not through the fenced methods.

- `Service.BackfillRegistry` (`domain/workflow/backfill.go:26`, called from
  `initDomain`, `main.go:972`): for a workflow with no registry row it
  inserts the row and then rewrites the whole manifest to store the id
  (`backfill.go:101`). A failure is logged and startup goes on
  (`main.go:972`), so one clean start does not prove every workflow is
  registered, and a later held start could rewrite a manifest. While held
  it registers and does not rewrite (see "Held backfill").

The standalone `arbitron mcp` command runs all three too: `startMCPStack`
(`main.go:1823`) calls `initDomain` and `Start` on the same workspace. So a
second process started after the snapshot could create a path the snapshot
recorded absent. While held, the first two are skipped (see "Held startup").

Not fenced, on purpose:

- Commit recovery: `settleBeforeBoot` (`cmd/arbitron/layout_wiring.go:50`),
  the layout worker's recovery retries, and the settlement a manifest read
  or a write runs under its destination's lock. Recovery starts nothing
  new: it finishes or undoes a write that was admitted earlier. It can
  restore or remove a whole workflow tree, so promotion may not accept a
  snapshot of a workflow until that workflow is settled (see "Settlement
  before the snapshot").
- The registry rows `Service.BackfillRegistry` inserts
  (`domain/workflow/backfill.go:95`): database only. Its manifest write is
  not exempt; see "Held backfill" in the contract.
- `BackfillReferences` and `SweepOrphans` (`main.go:974`, `:982`): they
  write database rows only, never a workflow or library file.
- Layout. The background arranger's `layout.json` cache and the two
  `layout/retry` routes (`domain/layout/query.go:180`, `:233`) write derived
  display data keyed by an already saved revision. They change no manifest,
  supporting file or library file, so the snapshot does not record them.
- Reads: list, get, read file, list files, validate, stats, audit, library
  list and read.
- Everything that is not a workflow or library write: tokens (the promotion
  mints and revokes its token while held), schedules, profiles, connections,
  settings, triggers (they queue, HOLD-S1), pause, cancel and an explicit
  resume (allowed by design).
- No file matching `adapter/mcp/tools_*.go` changes (see the MCP mapping in
  the contract).

## Contract (owned by this plan)

- **Identity.** `identity.Identity` gains `TokenID uuid.UUID`: the id of the
  API token that authenticated this request, `uuid.Nil` when the request was
  not authenticated by a token. `BuildIdentity` and `LocalAdminIdentity` leave
  it nil; only the HTTP auth middleware sets it. It grants nothing: no
  existing predicate reads it.
- **Local mode reads a bearer.** `NewAuthMiddleware` keeps its signature; in
  local mode it now keeps the token repository it is given (nil stays legal).
  `resolve` first establishes the local admin exactly as today (including the
  500 when the default user cannot be resolved, before any token read). Then,
  only if the `Authorization` header starts with `Bearer `, the trimmed value
  passes `identity.ParsePrefix` and a repository is present, it looks up
  `GetByHash(identity.HashToken(raw))`. If that succeeds and the token's
  `UserID` is the local default user, the request's identity is a copy of the
  local admin with `TokenID` set to the token's id; the cached local admin is
  never changed, so the next request without a bearer has a nil `TokenID`. In
  every other case the identity is the unchanged local admin with a nil
  `TokenID`: no header, another scheme, a value that is not token-shaped, an
  unknown or revoked token (revocation deletes the row, so both are
  `ErrNotFound`), a token of another user, a lookup error (logged at warn,
  never with the header value) or no repository. Local mode never answers 401
  and never redirects, with or without a bearer. A value that is not
  token-shaped never reaches the repository; a token-shaped one costs exactly
  one lookup, known or not. Local mode does not record last use. The token is
  looked up on every request: nothing about a token is cached.
- **This changes one existing subtest.**
  `TestAuthMiddleware_Bearer_Security/local mode ignores bearer`
  (`adapter/http/auth_middleware_test.go:711`) sends `arb_whatever_bogus`
  with a real fake repository and requires zero lookups. That value passes
  `ParsePrefix` (`domain/identity/token_format.go:56`), so it now costs one
  lookup. Task 1 rewrites that subtest; it is the only existing assertion the
  contract reverses.
- **Other modes.** In org mode the existing bearer branch sets `TokenID` to
  the token's id; a session cookie leaves it nil, also when a valid bearer is
  sent with it (the cookie wins and the token is not looked up, as today).
  Edge mode never sets it, also when a bearer accompanies a valid edge
  header. Status codes and every other identity field are unchanged in all
  modes. The stdio MCP transport (`stdioContext`) carries no token, so it
  cannot write workflows or libraries while held.
- **Error.** `workflow.ErrWriteFenced`, a sentinel whose text is exactly
  `MAINTENANCE_HOLD: workflow and library writes are held for maintenance`.
  It wraps nothing and is not `ErrForbidden`, `ErrUnauthorized` or
  `ErrSharedReadOnly`. It never carries a token id, a path or the flag's
  contents.
- **Port**, in `domain/workflow/write_fence.go`:
  `type WriteFence interface { FenceWriter(ctx context.Context) (held bool, tokenID uuid.UUID) }`.
  `held` false means no hold. `held` true with `uuid.Nil` means held and
  nobody may write.
- **Service.** `func (s *Service) SetWriteFence(f WriteFence)`, a setter like
  `SetMutationGate`. With no fence set the admission check does nothing at
  all, so every operation behaves exactly as today (same errors, same order,
  same leases). With a fence set, one unexported check, `admitWrite(ctx)`:
  resolve the caller with the existing `caller` helper (no identity returns
  its `identity.ErrUnauthenticated` wrap, without reading the fence); read
  `FenceWriter` once; not held, pass; held, pass only when
  `tokenID != uuid.Nil` and equals the caller's `TokenID`, else return
  `ErrWriteFenced`. Two nil ids never match.
- **Where the check runs.** Today's `mutate` body becomes an unexported
  lease-only helper; `mutate` is `admitWrite`, then that helper. So the check
  runs before the execution lease is taken (a refused caller never queues
  behind run starts). This covers Create, Update, WriteFile, DeleteFile,
  Publish and Copy, and through `mutateAdmin` (whose `requireAdmin` stays
  first) Rename, Duplicate, Archive, Unarchive, TransferOwnership, Delete and
  Unpublish. In `SetVisibility`, before `withMutations`. In `libraryMutate`,
  after its three authorization checks (caller and store, scope, shared needs
  admin) and before path validation.
- **Group operations.** `UpsertGroup` and `DeleteGroup` call `admitWrite` as
  their first statement, before `Service.Load`. A refused caller therefore
  causes no repository read, no publication lookup and no `admin.override`
  audit record (`Load` records one when an admin reads a restricted shared
  workflow, `service.go:438`), and gets `ErrWriteFenced` whatever the
  workflow, the group or the arguments are. After admission both persist
  through the lease-only helper around `update` (`UpsertGroup` no longer
  through `mutate`, `DeleteGroup` no longer through `Update`), so the fence
  is read once and the mutation lease is still taken exactly once.
- **Error precedence, by operation.** These errors come before the fence
  and keep today's values. In every row the fence is not read and no lease
  is taken.
  - Admin lifecycle (Rename, Duplicate, Archive, Unarchive,
  TransferOwnership, Delete, Unpublish): `requireAdmin`
  (`domain/workflow/rename.go:19`) returns `ErrForbidden` both for a missing
  identity and for a non-admin, as existing tests pin
  (`delete_test.go:177`, `mutation_gate_test.go:124`). Never
  `ErrUnauthenticated`.
  - Caller-checked (Create, Update, UpsertGroup, DeleteGroup, WriteFile,
  DeleteFile, Publish, Copy, SetVisibility): a missing identity gets
  `identity.ErrUnauthenticated`.
  - Library (LibraryWrite, LibraryDelete): a missing identity gets
  `identity.ErrUnauthenticated`, a missing store `ErrLibraryUnavailable`,
  another user's scope its existing error, a non-admin shared write
  `ErrUnauthorized`.
- **Then the fence, then everything else.** Every other error (reserved or
  invalid name or path, not found, already exists, shared read-only, group
  arguments or validation, running instances, pending recovery) comes after
  the fence, so a fenced caller gets `ErrWriteFenced` whatever the target;
  there is no exception. A refusal writes nothing: no repository, library,
  registry, publication or audit call, and no lease. The fence only refuses;
  the matching token still passes every existing check and gets every
  existing error.
- **Admission is read once.** A write admitted on a clear read or on a
  matching token completes even if the flag changes during it, and a refused
  write stays refused. That is per process. In the serving process,
  promotion's restart (step 6) lies between raising the flag and the
  snapshot, so no write admitted before the hold is alive at the snapshot.
  Another process is not drained by that restart, and nothing in this slice
  keeps one from starting later; see "Exclusive use".
- **Held startup.** When `queue.holdflagpath` is set, `initDomain` builds the
  one `FlagFileHold` before the flat-store migration (today it is built at
  `main.go:1135`, after seeding) and gives that same instance to the queue
  manager, to HOLD-S2's consumers and to the fence. `migrateFlatStore` and
  each pass of `seedSampleWorkflows` (in `initDomain` and in `Start`) read
  `Held` live just before they would run; held, the step is skipped with one
  info log line naming it, and nothing else about startup changes (the
  default user is still resolved, the three backfills and settlement still
  run, the registry backfill without its manifest write). Both steps are idempotent and marker- or ledger-guarded, so they run
  at the next start without the flag. A stat error counts as held, as in
  `Held`. With the path unset nothing is skipped. This covers `serve` and
  the standalone `arbitron mcp` alike, since both start through `initDomain`.
- **An unexpected restart between snapshot and rollback** therefore creates
  nothing. Recovery may finish or undo the one script write the crash
  interrupted; until it has, a manifest read of either endpoint of that
  write answers pending. A write is not a reliable signal there (see "What
  a write to an unsettled destination answers"), which is why the script
  reads the manifest again before its next write after a restart and stops
  on anything but success or a clean not-found. The flag and the token
  survive the restart.
- **Held backfill.** `BackfillRegistry` asks the service's fence, just
  before each manifest write it would make, whether the hold is on (no
  fence set: not held; the token is not looked at, a start has no caller
  token). Held, an unregistered workflow still gets its registry row (the
  manifest's id when it has one, else a new one) and the manifest is not
  rewritten: no `repo.Update`, the bytes on disk stay as they were. The row
  is what a held trigger needs: the engine refuses a trigger whose name has
  no row (`domain/engine/engine.go:635`,
  `adapter/sqlite/workflow_identity_repo.go:208`), and the unchanged
  HOLD-S1 root test starts held with an unregistered workflow and triggers
  it (`cmd/arbitron/maintenance_hold_test.go:76`). A read of such a
  workflow already adopts the registered id without writing
  (`domain/workflow/service.go:499`). Not held, the backfill is as today,
  with one addition that finishes a held registration: a private-scope
  workflow whose name has a row in this same scope and owner, and whose
  manifest has no id, gets the registered id written into its manifest,
  under the same lock and settlement as today's write. A shared-scope
  manifest with no id whose name already has a row is left as it is
  (decision 0045); it resolves by its registry row. First-time registration is unchanged in
  both scopes: a clear start still registers an unregistered workflow and
  writes its id, as today. When the name already has a registry row, a
  manifest that already has an id is never rewritten by the backfill, and a
  row of another scope or owner is left alone. So a held start changes no manifest, and the first clear start
  stores the same id the held start registered in a private manifest.
- **Settlement before the snapshot.** `settleBeforeBoot` tolerates a
  destination it cannot settle and a deadline, so a healthy start does not
  prove every destination settled. What the server guarantees, and the root
  test pins: a manifest read (`Service.Load`, behind `GET /workflows/{name}`
  and `workflow_get`) settles each destination it looks at under that
  destination's lock (the caller's private scope, then the shared scope when
  the private one has no such workflow; `adapter/filesystem/workflow_operations.go:43`)
  and answers `ErrMutationPending` while one is unsettled: REST 503
  `UNAVAILABLE`, and an MCP tool error whose text is exactly
  `workflow destination is awaiting durable mutation recovery; retry shortly`
  (`adapter/mcp/tools_layout.go:18`); never not-found and never stale
  content, also for a name that has no folder. A supporting-file read and a
  file list do not settle (`adapter/filesystem/file_reader.go:39`).
- **What a write to an unsettled destination answers.** Narrower than a
  read. An update or a file write first picks its target by probing which
  scope has the workflow, and only then settles
  (`domain/workflow/service_revision.go:129`, `:155`;
  `service_revision_support.go:16`). So by the fence's token: a write to an
  unsettled workflow that exists answers pending and writes nothing; a
  write to an unsettled name that has no folder (the destination of an
  interrupted relocation) answers not-found, before any settlement. Neither
  writes anything. This slice changes no settlement code and promises no
  more than that.
- **The snapshot rule, binding on promotion.** For each workflow the change
  set names, read the manifest first, and again after any restart inside
  the window, before the first write to it. Accept that workflow's snapshot
  only when the read succeeded or answered a clean not-found. Every other
  answer (pending, any other status, an I/O or transport error) stops the
  promotion before its first write; a not-found from a write is never
  taken as proof of absence. After such a read, under the hold, only the
  fence's token can start a new mutation there. `@lib` files have no commit
  journal and need no settlement.
- **What a read does not prove (scope).** The server on base has no
  operation that names an exact owner, scope, name and path, and this slice
  adds none. The root test pins three facts promotion must plan around.
  - A manifest read returns the first visible copy: the caller's private
  one, else the shared one. Nothing in the answer says which.
  - A supporting-file read falls back per file, private then shared
  (`adapter/filesystem/file_reader.go:115`): with a private workflow and a
  shared workflow of one name, a file only the shared one has is returned
  for the private one's name.
  - A clean not-found says only that neither the caller's private scope nor
  the shared scope has the workflow. The name can still be registered to
  another owner: names are unique across all owners, a create of it
  answers already-exists, and an admin delete resolves the name in that
  registry, not in the caller's scopes (`domain/workflow/rename.go:150`,
  `delete.go:112`), so it would remove the other owner's folder.
- **The scope rules, binding on promotion.** Before it applies anything,
  promotion must establish for every file the change set touches that its
  snapshot (content or absence) and its inverse both act on the scope the
  change set declares. Ruling out two manifests of one name is not enough:
  a shared folder of that name with a supporting file and no
  `workflow.json` is also read by fallback, and so is a tree that is
  absent only because its recovery is undecided. So the other candidate
  scope must hold no folder of that name, no fallback file and no
  unresolved recovery. When promotion cannot prove that, it stops before
  its first write. This slice gives it no operation to prove it with
  (decision request 1) and adds none.
- **Proof that promotion created a workflow.** Rollback deletes a whole
  workflow only on an acknowledged create of exactly that name, by the
  fence's token, in this run, on the transport used: over REST a 201; over
  MCP a `workflow_create` result with `isError` false, `status` equal to
  `created` and `name` equal to the requested name
  (`adapter/mcp/tools_workflow.go:335`). A recorded not-found alone
  authorizes no deletion. Any other outcome for a name recorded absent (a
  tool error, another status, a timeout, a dropped connection) is
  ambiguous: the folder can be in place although the answer was an error
  or was lost. Promotion then keeps the hold, deletes nothing of that name
  automatically, and reports the name and what it observed for
  reconciliation by a person.
- **Restorable byte for byte, binding on promotion.** Before its first
  mutation, promotion must prove that every existing supporting or library
  file the change set overwrites or deletes can be put back byte for byte
  through the transport it uses. Two facts on base stand in the way over
  MCP, and this slice changes neither. Both MCP file readers return the
  stored bytes as JSON text (`adapter/mcp/tools_workflow.go:522`,
  `adapter/mcp/tools_library.go:114`), so a byte that is not valid UTF-8
  arrives as U+FFFD; a file written over REST can hold such bytes
  (`adapter/http/workflow_handler.go:725`), a restore from that snapshot
  writes different bytes, and a second MCP read still equals the snapshot.
  And both MCP writers, like the REST file route, refuse content over
  10 MiB (`tools_workflow.go:560`, `tools_library.go:129`,
  `workflow_handler.go:303`), so a larger file can be deleted and not
  restored. So promotion stops before its first mutation when a snapshot
  taken only over MCP contains U+FFFD, unless an independent read that
  preserves bytes settles what the file holds, and when an original is
  larger than the write limit of the transport that would restore it.
- **Exclusive use, binding on promotion.** The fence binds every process of
  this build that is configured with the same flag path. It cannot bind a
  process of an older build or one configured without the flag path, and
  nothing in the server stops such a process from opening the same
  workspace and database (its file locks are per destination, not per
  process: `adapter/filesystem/manifest_lock.go:112`). Exclusive use is
  therefore a precondition promotion must hold from before the snapshot
  until verification after apply or rollback has ended, not a check made
  once. If promotion cannot establish that no other launch path can open
  that workspace and database for the whole window, it stops before the
  snapshot. This slice ships no mechanism for it (decision request 2).
- **The flag file's token field.** The flag is a JSON object (`by`, `reason`,
  `started_at`, `build`); this slice adds `token_id`: the token's id as
  `token_create` returns it (its `id`, a lower-case hyphenated UUID), never
  the token itself. Only `token_id` is read; the other fields are not
  validated.
- **Adapter.** `func (h *FlagFileHold) FenceWriter(ctx context.Context) (bool, uuid.UUID)`
  in `adapter/filesystem/flag_file_fence.go`, on the shared instance. It
  calls `Held` first: clear returns `(false, uuid.Nil)` and reads nothing, so
  the fence and the queue agree on when the hold is on. Held, it reads the
  file live on every call (no cache) and names the writer only when every
  rule below holds; anything else returns `(true, uuid.Nil)`: fail closed.
  - Bounded I/O. Open read-only with `O_NONBLOCK` and `O_NOFOLLOW`, then
  `Stat` the open handle: it must be a regular file of at most 65536
  bytes. Read through a limit of 65537 bytes and refuse more than 65536.
  A FIFO, socket, device, directory or symlink (dangling or not, whatever
  it points at) is refused without reading it, and never blocks the call.
  - The bytes read are valid UTF-8 (`utf8.Valid` on the bounded slice,
  checked before any decoding). Go's decoder replaces a damaged byte inside
  a string instead of refusing it, so without this check a damaged flag
  with an intact `token_id` would pass.
  - One JSON object followed by nothing but white space. Walk it with
  `json.Decoder.Token` on a decoder set to `UseNumber`, so a number in a
  field that is not read is taken as written and a syntactically valid
  large one does not spoil a good flag; never by decoding into a struct (Go matches struct
  fields without regard to case) or a map (which keeps the last
  duplicate).
  - Exactly one top-level key equals `token_id` under case folding, and it
  is spelled exactly `token_id`. Two `token_id` keys are refused even when
  their values are equal; `TOKEN_ID` alone, or beside `token_id`, is
  refused.
  - Its value is a JSON string that `uuid.Parse` accepts, whose parsed
  `String()` equals the value byte for byte (36 characters, lower case,
  hyphenated), and that is not the nil UUID.
- **Adapter, the rest.** Fail-closed inputs include an empty file, an
  unreadable file, invalid UTF-8 anywhere in the file, invalid JSON, a JSON
  array or string, trailing data, a
  missing field, `null`, a number, an empty string, an upper-case, braced or
  unhyphenated UUID, padding spaces, and a file removed between `Held` and
  the read. One warning is logged on entering a malformed or unreadable
  episode and repeats are suppressed until a call that names a writer or
  finds no hold; the file's contents are never logged. Safe for concurrent
  callers. A private seam (a func field holding the bounded read) is
  replaced in tests.
- **HTTP.** A refused write answers 503 with code `MAINTENANCE_HOLD` and the
  message `workflow and library writes are held for maintenance`, in the
  existing error envelope, on every workflow and library write route: the
  eight workflow routes, the six lifecycle routes, the two group routes and
  the two `@lib` file routes. One helper in `workflow_handler.go` maps
  `errors.Is(err, workflow.ErrWriteFenced)` and writes the response with
  `WriteJSON` and an `ErrorResponse` carrying `MAINTENANCE_HOLD` and the
  fixed message, as `writeMutationPending` does: `WriteError` and
  `writeClassifiedError` replace every 5xx message with `internal server
  error` (`adapter/http/errors.go:27`). It runs first in the eight
  workflow handlers' error branches and first in `writeLifecycleError`,
  `writeGroupError` (`workflow_admin_handler.go`) and `writeLibraryError`
  (`library_routes.go`), before their mutation-pending and classifier
  branches.
- **MCP.** No file under `adapter/mcp/` changes except a new test. Every
  workflow write tool already puts the service error's text into its error
  result, so a refused call is a tool error (`isError`) whose text contains
  `MAINTENANCE_HOLD: workflow and library writes are held for maintenance`.
  The test pins that for every tool, so a later change that hides it fails.
  The identity is the one the auth middleware attached to this request: an
  MCP session opened with a token does not keep that token's rights after
  it is revoked.
- **Wiring.** When `queue.holdflagpath` is set, `initDomain` passes the one
  `FlagFileHold` to `workflowSvc.SetWriteFence`, on the service REST and MCP
  share, before the `BackfillRegistry` call (`main.go:972`) so a held start
  registers without rewriting. Unset, no fence is set. The auth middleware already receives the
  token repository in local mode (`main.go:716`).

NOTE: the two library tools sanitise unknown errors (`libToolError`,
`adapter/mcp/tools_library.go:65`), so a fenced `@lib` write or delete is a
tool error reading `failed to write library file` or `failed to delete
library file`, without the code. It is still refused and nothing is written;
the tests assert `isError` and unchanged library contents in both scopes.
Giving it the code means editing `tools_library.go`, a wire-contract file and
so a second R3 area, which one slice may not reach; it is left to a follow-up.

NOTE: the fence does not depend on the auth mode. In edge mode no request
carries a token, so while held nobody can write workflows or libraries there.
Production is local mode (design §9b).

NOTE: for promotion, the flag. A flag without a valid `token_id` means nobody
writes, so the flag can be raised first and the token named later. Replace
the flag by writing a temporary file in the same directory and renaming it
over the path. Never unlink the old flag first: that reopens the queue and
the writes for a moment. A half-written flag is malformed and refuses the
script's own writes until it is whole. The flag must be a regular file.

NOTE: for promotion, the window. Restarting the serving unit does not end
a standalone `arbitron mcp` process; see "Exclusive use" in the contract.
Script nodes run with the server's file permissions, so the window also
relies on the drain and on resuming nothing before step 10. A trigger still
queues while held, also against a workflow the script created; a rollback
delete of that workflow is then refused for its running instances.
Promotion leaves the hold in place on that failure, as on any other.

NOTE: for promotion, seeding. A held start seeds nothing, so sample
workflows and `_lib` files that are new in the installed build do not appear
at step 6. They are seeded at the first start after the flag is removed.
A change set that needs one of them sooner names it.

NOTE: for promotion, one missing inverse. `Service.DeleteFile` only deletes
from the caller's private workflow (`service.go:420`), while `WriteFile` lets
an admin write into a shared-only workflow. A change set that adds a
supporting file to an existing shared-only workflow has no supported
rollback yet; promotion must refuse such a change set until one exists.

NOTE: for promotion, a second missing inverse. A file whose bytes the
snapshot transport cannot carry (invalid UTF-8 read over MCP) or whose size
the restoring write refuses (over 10 MiB) has no byte-exact restore.
Promotion stops before its first mutation for such a file; see "Restorable
byte for byte" in the contract.

## Departures

Round 2 of the cross-family review raised six findings. Each was checked
against base and each is right; none is rejected. Two are met by narrowing
what the slice promises, not by the mechanism the review sketched:

- Snapshot scope. The review asked to bind snapshot existence, content and
  rollback to one owner, scope, name and path. Base has no such operation
  (`domain/workflow/service_revision.go:129` picks the scope by probing;
  `adapter/filesystem/file_reader.go:115` falls back per file;
  `domain/workflow/rename.go:150` resolves a delete by name alone). Adding
  them is a new read and delete surface over REST and MCP, outside this
  slice. The plan pins the shipped behaviour in the root test and makes
  promotion stop (the scope rules) or keep the hold and report (the proof
  rule).
- Exclusive use. The review asked how production keeps other launch paths
  away for the whole window. Base has no process-level lock
  (`adapter/filesystem/manifest_lock.go:112` locks one destination). The
  plan states the precondition and makes promotion stop when it cannot
  hold it.

One finding is met with slightly more than was asked: the held backfill
takes the review's database-only route, and the clear-start step that
stores the registered id is limited to a private-scope manifest with no id
and a row of the same scope and owner (decision 0045). First-time
registration on a clear start is unchanged in both scopes.

## Decision requests

The three candidates below went to the owner as DR-009, answered 1A, 2A,
3A, 4A (decisions 0041-0044): exact-scope operations in a follow-up hold
slice (0041), exclusive use through the service manager (0042), refusing a
change with no byte-exact inverse (0043), and `MAINTENANCE_HOLD` on the two
`@lib` MCP tools in that follow-up slice (0044). Nothing here is built by
this slice.

Main has since gained part of what 0041 asks for: REST accepts
`workflowScope=private|shared` on manifest reads, file lists and file reads
with `result=json`, and a raw `GET /workflows/@lib/files/*?scope=shared`
returns the stored bytes, invalid UTF-8 included. The follow-up slice
narrows to what remains: access to an arbitrary owner's scope, an
exact-scope delete of a workflow's supporting file, and restores above the
write limit.

## Task 1: A request carries its token's id

- [ ] Add `TestIdentity_TokenIDDefaultsNil` in `domain/identity/identity_test.go`: `BuildIdentity` and `LocalAdminIdentity` return a nil `TokenID`; `WithIdentity` then `FromContext` round-trips a set one. See it fail to compile.
- [ ] Add the `TokenID` field with its doc comment; run `go test ./domain/identity/`.
- [ ] Add `TestAuthMiddleware_Local_Bearer` in `adapter/http/auth_middleware_token_id_test.go`, table-driven over the package's fake user and token repositories, with a probe handler that records the identity. See it fail.
- [ ] Row: a valid token of the default user gives 200 and the token's id as `TokenID`; `UserID`, `Username`, `Role` and `Departments` equal those of a request with no header.
- [ ] Rows, each 200 with the local admin and a nil `TokenID`: no header; `Basic x`; `Bearer` with nothing after it; `Bearer not-a-token`; a token-shaped value the repository does not know; a token created then deleted (revoked); a token whose `UserID` is another user; a repository that returns a plain error; a nil repository.
- [ ] Row: with a real fake repository, a value that is not token-shaped (`Bearer not-a-token`) makes zero `GetByHash` calls; a token-shaped one, known or unknown, makes exactly one. No row calls `TouchLastUsed`.
- [ ] Row, one middleware instance, four requests in order: bearer A gives A's id; no header gives nil (the cached local admin was not changed); A is deleted from the repository; bearer A gives nil. All four are 200 with the same `UserID` and `Role`.
- [ ] Row: a browser navigation (`GET /`, `Accept: text/html`) with a revoked bearer is 200, not a redirect and not 401.
- [ ] Row: the default user cannot be resolved: 500 as today, with zero token lookups, even with a valid bearer.
- [ ] Rewrite the subtest `local mode ignores bearer` of `TestAuthMiddleware_Bearer_Security` in `adapter/http/auth_middleware_test.go` (line 711) as `local mode looks up a token-shaped bearer`: the same request (`Bearer arb_whatever_bogus`, a real fake repository) is 200 with role admin, a nil `TokenID` and exactly one `GetByHash` call, where it required zero.
- [ ] Extend `TestAuthMiddleware_Local_IgnoresBearerToken` and `TestAuthMiddleware_Local_NeverReadsCookie` in the same file to assert a nil `TokenID`, and correct their comments and the `NewAuthMiddleware` doc comment (local mode now reads a bearer); their assertions otherwise pass unchanged.
- [ ] Add `TestAuthMiddleware_Org_TokenID` in the new file: an org bearer request carries the token's id; a session-cookie request carries nil; a valid cookie sent with a valid bearer carries the cookie's user, a nil `TokenID` and zero `GetByHash` calls; an invalid org bearer is still 401. See it fail.
- [ ] Add `TestAuthMiddleware_Edge_TokenID` in the new file, with `newEdgeMW` and the fake verifier of `auth_middleware_edge_test.go`: a valid edge header sent with `Authorization: Bearer` and a token-shaped value is 200 with the edge user and a nil `TokenID`.
- [ ] Implement: keep the repository in local mode, the lookup in `resolve`, and `TokenID` in the org bearer branch. Make them and every `adapter/http` test pass.
- [ ] Run `go test ./domain/identity/ ./adapter/http/` and `gofmt -l domain/identity adapter/http`.

## Task 2: The fence in the workflow service

- [ ] Add `TestService_WriteFence` in `domain/workflow/write_fence_test.go`, with a fake fence that answers a script of reads and counts them, a counting mutation gate, and the package's existing service fixtures. See it fail to compile.
- [ ] Table of operations for this task: Create, Update, WriteFile, DeleteFile, Delete, Publish, SetVisibility, Copy, Rename, Unpublish, Duplicate, Archive, Unarchive, TransferOwnership, LibraryWrite and LibraryDelete in the private scope, LibraryWrite and LibraryDelete in the shared scope. (The two group operations are Task 3.)
- [ ] Case, every operation: held for token A, an admin caller with a nil `TokenID` gets `errors.Is(err, ErrWriteFenced)`; the repository, library, registry, publication store and audit recorder saw no call that writes and the gate gave no lease.
- [ ] Case, every operation: held for token A, a caller with token B is refused the same way.
- [ ] Case, every operation: held with a nil writer, a caller with a nil `TokenID` is refused, and so is a caller with token A (two nil ids must not match).
- [ ] Case, every operation: held for token A, the caller with token A gets exactly the result the same call gives with no fence set (the same error or success, and the same write recorded).
- [ ] Case, every operation: not held, and no fence set: callers with and without a token get today's result, and `TestService_ExecutionAffectingWritesRunUnderMutationGate` still passes unchanged.
- [ ] Case, no identity while held: Rename, Duplicate, Archive, Unarchive, TransferOwnership, Delete and Unpublish return `ErrForbidden` (and not `identity.ErrUnauthenticated`); Create, Update, WriteFile, DeleteFile, Publish, Copy, SetVisibility and the four library calls return `identity.ErrUnauthenticated`. Every one: zero fence reads, zero leases.
- [ ] Case, non-admin while held: the seven admin operations return `ErrForbidden` and a shared library write or delete returns `ErrUnauthorized`, not `ErrWriteFenced`; zero fence reads, zero leases.
- [ ] Case, order: while held, a refused admin caller gets `ErrWriteFenced` (not invalid-name, not-found, already-exists, invalid-path or shared-read-only) for a reserved name on Create, a missing workflow, an existing name, an invalid library path and a shared-only workflow.
- [ ] Case, the fence only refuses: held for token A, a non-admin caller with token A updating a shared-only workflow still gets `ErrSharedReadOnly`.
- [ ] Case, read once: each operation that reaches the fence reads it exactly once and, on success, takes the leases it takes today. A write admitted on token A whose repository call blocks (channel) completes after the fake turns to a nil writer; one admitted while clear completes after the fake turns held.
- [ ] Case, reads: while held with a nil writer, `Load`, `List`, `ListFiles`, `LoadForLayout`, `AuthorizeLayoutRetry`, `GetGroup`, `ListGroups`, `LibraryList` and `LibraryRead` succeed and never read the fence.
- [ ] Case, text: `ErrWriteFenced.Error()` is exactly the contract's text.
- [ ] Add `write_fence.go` (sentinel, port, setter, `admitWrite`); split `mutate` into the check and a lease-only helper; call the check in `SetVisibility` and `libraryMutate`. Make it and every `domain/workflow` test pass.
- [ ] Run `go test ./domain/workflow/` and `gofmt -l domain/workflow`.

## Task 3: Group operations are admitted before they load

- [ ] Add `TestService_WriteFence_Groups` in `domain/workflow/write_fence_group_test.go`, with Task 2's fake fence and gate, a repository that counts loads, a publisher lookup that counts `PublicationOf` calls and a recording audit service. See it fail.
- [ ] Case, refused (held for A; callers with no token and with token B), for `UpsertGroup` and `DeleteGroup` on an existing workflow with a group: `ErrWriteFenced`, zero repository loads and writes, zero `PublicationOf` calls, zero audit records, zero leases, one fence read.
- [ ] Case, refused whatever the target: a missing workflow, a missing group, and an upsert whose arguments are invalid (an empty node id; an unknown continuation target) each return `ErrWriteFenced`, not `ErrNotFound`, `ErrGroupNotFound` or `ErrGroupUpsertInvalid`.
- [ ] Case, no override audit: a shared workflow published to a department the admin caller is not in (so `Load` would record `admin.override`); a refused `UpsertGroup` and `DeleteGroup` leave the audit recorder empty. With no fence set the same calls do record it (this proves the fixture bites).
- [ ] Case, the token: the caller with token A gets `ErrNotFound` for a missing workflow, `ErrGroupNotFound` for a missing group, `ErrGroupUpsertInvalid` for invalid arguments, and for a valid upsert and delete the same view and stored workflow as with no fence set, with exactly one fence read and one lease each.
- [ ] Case, no identity while held: both return `identity.ErrUnauthenticated` with zero fence reads, loads and leases.
- [ ] Case, read once: a valid upsert admitted on token A whose repository update blocks (channel) completes after the fake turns to a nil writer.
- [ ] In `group_ops.go` call `admitWrite` first in `UpsertGroup` and `DeleteGroup` and persist through the lease-only helper; make it, the existing group tests (unchanged) and every `domain/workflow` test pass.
- [ ] Run `go test ./domain/workflow/` and `gofmt -l domain/workflow`.

## Task 4: A held backfill registers without rewriting

- [ ] Add `TestBackfillRegistry_Held` in `domain/workflow/backfill_held_test.go`, with Task 2's fake fence, the package's fake registry and a repository that records `Update` calls and keeps each manifest's stored bytes. See it fail.
- [ ] Case, held, no id in the manifest: `BackfillRegistry` returns nil; the registry has a row for the name with a non-nil id, in the scanned scope and owner; zero `Update` calls; the stored manifest is byte-identical. A `Load` of the workflow then returns that registered id.
- [ ] Case, held, an id in the manifest: the row carries the manifest's id; zero `Update` calls.
- [ ] Case, held twice: a second held run adds no row, changes no id and makes zero `Update` calls.
- [ ] Case, held with a nil writer and held naming a token: the same result (the backfill has no caller token, only the hold matters).
- [ ] Case, held then clear, a private-scope workflow: after the held run, a run with the fake answering not held makes exactly one `Update` for that workflow, and the stored manifest now carries the id the held run registered; a third run makes zero.
- [ ] Case, clear, a private-scope manifest that already has an id differing from its row, for the same owner: zero `Update` calls, the manifest is unchanged.
- [ ] Case, clear, the name's row belongs to another owner's private scope: zero `Update` calls for the caller's same-named folder.
- [ ] Case, clear, a shared-scope workflow whose name already has a row, with no id in its manifest (decision 0045): zero `Update` calls, the stored manifest is byte-identical, the row keeps its id, and `Load` returns that id.
- [ ] Case, held then clear, a shared-scope workflow: after the held run, record the row's non-nil id. After the clear run: zero `Update` calls for it, the stored manifest is byte-identical, the row still has the recorded id, and `Load` returns it.
- [ ] Case, live read: with two unregistered private-scope workflows and a fake that answers not held for the first read and held from the second on, the first manifest is rewritten and the second is not; both have rows.
- [ ] Case, no fence set: `TestBackfillRegistry_RegistersUnregistered`, `_Idempotent`, `_PreservesExistingIDs`, `_NoRegistry_NoOp`, `_AlreadyExistsOnRegister` and `_RegisterErrorPropagates` pass unchanged. If one of them pins no write for a registered workflow whose manifest has no id, stop and report; do not edit it.
- [ ] In `backfill.go` read the fence before the manifest write (held: register only) and, not held, store the registered id into a manifest that has none when the row is this scope's and the scope is private (decision 0045: a shared manifest whose name already has a row is left as it is; first-time registration, with its id write, is unchanged in both scopes); make it and every `domain/workflow` test pass.
- [ ] Run `go test ./domain/workflow/` and `gofmt -l domain/workflow`.

## Task 5: The flag file names the writer

- [ ] Add `TestFlagFileHold_FenceWriter` in `adapter/filesystem/flag_file_fence_test.go`, table-driven over file contents. See it fail to compile.
- [ ] Rows that name the writer: the full flag with `by`, `reason`, `started_at`, `build` and `token_id`; `token_id` alone; unknown extra fields; a trailing newline; `token_id` as the first and as the last key.
- [ ] Rows that give `(true, uuid.Nil)`: an empty file; `{}`; the four original fields without `token_id`; `null`, a number, `""`, an object and an array as the value; an upper-case UUID; a 32-character UUID without hyphens; a braced UUID; a UUID with a leading or trailing space; the nil UUID; a truncated object; two objects; a JSON array; a JSON string.
- [ ] Rows, bytes: a flag with a valid `token_id` and one invalid UTF-8 byte (`0xff`) inside the `reason` string gives `(true, uuid.Nil)`; the same with the byte inside an unknown key, and with a lone continuation byte after the closing brace, too. A flag with a valid `token_id` and an extra field whose value is the number `1e999`, and one with a 40-digit integer, names the writer.
- [ ] Rows, keys, each `(true, uuid.Nil)`: `token_id` twice with ids A then B; twice with B then A; twice with the same id; `TOKEN_ID` alone with a valid id; `Token_Id` alone; `token_id` valid beside `TOKEN_ID`. A `token_id` nested inside another field's object does not count: with no top-level one the answer is `(true, uuid.Nil)`.
- [ ] Rows, size: a valid flag padded with trailing spaces to exactly 65536 bytes names the writer; the same padded to 65537 bytes gives `(true, uuid.Nil)`.
- [ ] Rows, file type, each `(true, uuid.Nil)`: a directory; a dangling symlink; a symlink to a valid flag file; a path whose parent is a regular file.
- [ ] Row, FIFO: `syscall.Mkfifo` at the path with no writer (a setup error fails the test: the gates run on Linux, where it succeeds); `FenceWriter` through the real read returns `(true, uuid.Nil)` within 2 seconds, measured in a goroutine so a blocked open fails the test instead of hanging it.
- [ ] Row, unreadable: a read seam that returns a permission error gives `(true, uuid.Nil)` (the seam, because a test running as root can read any mode).
- [ ] Row: an absent path gives `(false, uuid.Nil)` and the read seam is never called.
- [ ] Row, removed mid-call: a read seam that deletes the flag and returns a not-exist error gives `(true, uuid.Nil)`; the next call gives `(false, uuid.Nil)`.
- [ ] Row, live: replacing the file by rename between calls changes the answer (valid A, then valid B, then malformed, then removed), with no restart.
- [ ] Row, logging: malformed, malformed, valid, malformed logs two warnings; no log line holds the file's contents. Concurrent `FenceWriter` and `Held` calls are race-free under `-race`.
- [ ] Implement `FenceWriter` with the bounded read behind the seam, the `utf8.Valid` check before decoding, the token walk with `UseNumber`, and its own warning state; `Held` and `TestFlagFileHold` are unchanged. Make it pass.
- [ ] Run `go test -race ./adapter/filesystem/ -run FlagFileHold` and `gofmt -l adapter/filesystem`.

## Task 6: The refusal over REST and MCP

- [ ] Add `TestWorkflowHandler_WriteFenced` in `adapter/http/workflow_handler_fence_test.go`: a handler over a real `workflow.Service` with a held fake fence, driven through the router for all eight write routes (create, update, delete, publish, visibility, copy, file write, file delete). See it fail.
- [ ] Case, each route: a caller without the token gets 503, code `MAINTENANCE_HOLD`, the contract's message, and a body in the existing error envelope; the repository saw no write.
- [ ] Case, each route: the same request while not held gets its normal status, and while held the caller whose identity carries the named token gets that same status; for create, update, file write, file delete and delete that status is 2xx (asserted as such) and the write is in the repository: authored manifest fields equal those sent, a written file is byte-identical, a deleted file or workflow is absent.
- [ ] Case: while held, `GET /workflows`, `GET /workflows/{name}`, the file list, a file read and `POST /workflows/{name}/validate` of a seeded fixture answer 200. The manifest answers are compared on the authored fields (name, nodes, edges), not on bytes, since create stamps an id; the id is asserted separately as non-nil. The file read is compared byte for byte. Validate answers `valid: true` with no hard finding in `errors`.
- [ ] Case: a missing workflow while held is 503 for the fenced caller and 404 for the token's caller.
- [ ] Add `TestWorkflowAdminHandler_WriteFenced` in `adapter/http/workflow_admin_fence_test.go`. Fixture: the fenced `workflow.Service` injected through `RouterDeps.WorkflowSvc`, with a writable registry, a publication store, a library store and an active-instance counter that returns zero, behind a held fake fence and driven through the root router. Both callers are admins and differ only in `TokenID` (lifecycle and shared-library authorization come before the fence). Seed a published workflow for unpublish and an archived one for unarchive. Routes: the six lifecycle routes (rename, duplicate, unpublish, archive, unarchive, transfer with `{"newOwner":"<a distinct non-nil UUID>"}`), the two group routes (`PUT` and `DELETE /workflows/{name}/groups/{nodeId}`) and the two `@lib` file routes (`PUT` and `DELETE /workflows/@lib/files/*`, each with `scope=private` and `scope=shared`). See it fail.
- [ ] Case, each of those routes: a caller without the token gets 503, code `MAINTENANCE_HOLD`, the contract's exact message, and a body in the existing error envelope; nothing changed: the workflow keeps its name, owner, visibility and archive state; for rename and duplicate the proposed destination is absent from both the registry and the filesystem; for the group routes the stored manifest, edges included, is unchanged; a seeded file in each library scope is byte-identical and no file was added.
- [ ] Case, each of those routes: while held, the caller whose identity carries the named token gets the route's exact success status: 200 for the six lifecycle routes, both group routes and the `@lib` PUT; 204 for the `@lib` DELETE, and 200 with `result=json`. The change is in the store: the new name exists and the old is gone (rename); the copy exists beside the unchanged source (duplicate); the state changed (unpublish, archive, unarchive); for transfer the registry owner is the new UUID, the workflow is in the new owner's folder and the old owner's folder no longer holds it; the group is written or gone in the stored manifest; the library file is byte-identical to what was sent, or absent.
- [ ] Add the REST helper and call it first in the eight error branches and first in `writeLifecycleError`, `writeGroupError` and `writeLibraryError`; make both tests and every `adapter/http` test pass.
- [ ] Run `go test ./adapter/http/` and `gofmt -l adapter/http`.
- [ ] Add `TestWriteFence_Tools` in `adapter/mcp/write_fence_test.go`: a server from `NewServerWithDeps` and `RegisterAllTools` over a real `workflow.Service` (with a library store) and a held fake fence, called through the registered tool handlers.
- [ ] Case: `workflow_create`, `workflow_update`, `workflow_delete`, `workflow_write_file`, `workflow_delete_file`, `workflow_publish`, `workflow_set_visibility`, `workflow_copy`, `workflow_rename`, `workflow_unpublish`, `workflow_duplicate`, `workflow_archive`, `workflow_unarchive`, `workflow_transfer_ownership`, `workflow_group_upsert` and `workflow_group_delete`, without the token: `isError` is true and the text contains the sentinel's exact text; nothing written.
- [ ] Case: `workflow_write_file` and `workflow_delete_file` with `name: "@lib"`, in the private and the shared scope, without the token: `isError` is true with the existing sanitised text; a file seeded in each library scope is byte-identical afterwards and no file was added.
- [ ] Case: the same calls with the named token on the identity return `isError` false and the write is in the store (authored manifest fields equal those sent, files byte-identical, deleted things absent).
- [ ] Case, reads: while held, `workflow_list`, `workflow_get`, `workflow_list_files`, `workflow_read_file` (a workflow file and an `@lib` file) and `workflow_validate` return `isError` false for a caller without the token: manifests compared on authored fields, files byte for byte, validate with `valid: true` and no hard finding in `errors`.
- [ ] The MCP test pins behaviour: no production file under `adapter/mcp` may change in this slice. Prove it bites: run it once with the fixture's `SetWriteFence` call removed, see the refusal cases fail, and restore the call.
- [ ] Run `go test ./adapter/mcp/ -run WriteFence`, then `git status --short -- adapter/mcp` (it lists untracked files, which `git diff --stat` omits) and confirm the only line is the new test file.

## Task 7: A held start writes no workflow or library file

- [ ] Add `TestMaintenanceHold_HeldStartWritesNothing` in `cmd/arbitron/maintenance_hold_boot_test.go`: a local-mode config with `queue.holdflagpath`, `samples.seed: true` and a temporary `samples.sourcedir` holding one sample workflow (a manifest and one script file) and one `_lib` file. See it fail.
- [ ] Case, held: the flag exists (naming no token); `initDomain` then `Start` succeed; the sample workflow folder is absent from the shared scope, the `_lib` file is absent from the shared library, the seed ledger file names neither, and a `Load` of the sample answers not-found.
- [ ] Case, the standalone MCP path: with that stack closed and the flag still present, `startMCPStack(ctx, configPath, ModelDependencies{})` on the same config succeeds and the same four assertions hold.
- [ ] Case, the fixture seeds: remove the flag, close, start again: the `_lib` file and the sample's supporting file now exist with the source's bytes, the sample's manifest has the source's authored fields (name, nodes, edges) and a non-nil stamped id, and the ledger names both (so the held cases failed to seed because of the hold, not the fixture).
- [ ] Case, flat store: a workspace with one flat workflow folder and no migration marker; a held start leaves the folder in place and writes no marker; a start without the flag moves it into the default user's private scope.
- [ ] Case, the rest of startup still runs: a private workflow written to disk before the start, with no id in its `workflow.json`, loads through `ds.workflowSvc.Load` after a held start (the registry backfill is not skipped; that it leaves the manifest bytes alone is Task 8's, where the fence is wired).
- [ ] Case, unset: with no `queue.holdflagpath`, a file at the path the other cases used does not stop seeding.
- [ ] In `initDomain`, build the `FlagFileHold` before the flat-store migration and reuse that one instance where line 1135 builds it today; skip `migrateFlatStore` and `seedSampleWorkflows` (inside `seedWorkflows`, so both passes) when `Held` answers true, each with one info log line. Make it pass.
- [ ] Run `go test ./cmd/arbitron/ -run 'MaintenanceHold|Seed|FlatStore|Migrate'` and `gofmt -l cmd/arbitron`; the existing seeding and migration tests and the HOLD-S1 and HOLD-S2 root tests pass unchanged.

## Task 8: Wiring, through the real stack

- [ ] Add the root test `cmd/arbitron:TestMaintenanceHold_WriteFence_Root` in `cmd/arbitron/maintenance_hold_fence_test.go`. See it fail.
- [ ] Setup: call `initDomain` in the test body with a temporary local-mode config (database, workspace, `queue.holdflagpath`), register `ds.Close` at once, call `ds.Start`; build a router from `ds.httpDeps()` with `MCPHandler` from `NewServerWithDeps(ds.mcpDeps())` and `RegisterAllTools`, as `model_settings_wiring_test.go` does. Every request goes through that router, so the real auth middleware runs.
- [ ] Setup: mint tokens A and B with `POST /api/v1/tokens`; keep each `plaintext` and `token.id`. Helpers: write the flag (`by`, `reason`, `started_at`, `build`, `token_id`) to a temporary file and rename it over the path; call an MCP tool over `POST /mcp` with an optional bearer, every call on one initialized session (one `Mcp-Session-Id`), returning `isError` and the text.
- [ ] Setup, fixtures made while clear, each with known bytes: workflow `fx` (one script node, `ok.sh`) with supporting file `notes.md`; one file in the shared `@lib` and one in the private `@lib`. `fx` also has an authored dotfile, `.notes`, written through the file route.
- [ ] Setup, helper `fenceState`: the bytes of every `workflow.json` and supporting file and of every file in both `_lib` roots, plus the folder names of both scope roots.
- [ ] Same helper, capture: it reads each workflow's tree inside that destination's mutation lock, taken through the coordinator `initDomain` wires for the service; the layout worker publishes its cache under the same lock (`adapter/filesystem/layout_cache.go:74`), so its sibling `.write-*.tmp` file (`durable.go:46`) is never present during a capture.
- [ ] Same helper: it skips only the server's own artifacts: `layout.json` directly in a workflow's root, and entries named `.arbitron-locks`, `.arbitron-layout-journal` or `.arbitron-tree-commits` or matching the tree-copy pattern (a dot-name ending in `.tmp-` or `.old-` plus a UUID; `adapter/filesystem/manifest_lock.go:36`).
- [ ] Same helper, compared: every other dot-name and a `layout.json` in a subfolder are compared; `.write-*.tmp` is not skipped, so one seen in a capture fails the test. `fx` has a nested `sub/layout.json` authored through the file route for that.
- [ ] Setup, a paused run made while clear: trigger workflow `two-step` (`wait.sh`, which returns once a release file exists, then `ok.sh`); when its row is `running`, `POST /api/v1/instances/{id}/pause`; create the release file; poll with a deadline until the row is `paused` and `ds.eng.Walkers()` lists no walker for that instance (the row alone does not prove the original walker has returned).
- [ ] Case clear: flag absent; a create with no bearer, with bearer A, and with a made-up bearer each answer 201.
- [ ] Case no token: flag naming A; with no bearer, REST create, update, file write, file delete and delete answer 503 `MAINTENANCE_HOLD`; MCP `workflow_create`, `workflow_rename`, `workflow_archive` and `workflow_group_upsert` (valid arguments) return `isError` with the sentinel text; MCP `@lib` writes and deletes in both scopes return `isError`. `fenceState` is equal before and after; a refused file write and file delete aimed at `.notes` are among them.
- [ ] Case wrong token and stdio: the same REST and MCP writes with bearer B are refused the same way, and `ds.workflowSvc.Create` under `ds.stdioContext` returns `ErrWriteFenced`. `fenceState` is still equal.
- [ ] Case the token: with bearer A, REST create, update, file write and file delete answer 2xx; MCP `workflow_create`, `workflow_write_file` with `name: "@lib"` and `scope: "shared"`, the matching `@lib` delete, and `workflow_delete` of the created workflow return `isError` false.
- [ ] Same case, the receipt: the `workflow_create` result parses to `status` `created` and `name` equal to the requested name; a second `workflow_create` of that name with bearer A returns `isError` true and no such receipt.
- [ ] Same case: each change is read back from disk: a file with the bytes sent, a manifest with the authored fields sent plus a non-nil stamped id and its stamped revision (asserted separately, never by comparing manifest bytes), a deleted file or workflow absent.
- [ ] Case revoked, same MCP session: with bearer A an MCP `workflow_write_file` returns `isError` false; revoke A with `DELETE /api/v1/tokens/{id}` (2xx while held); on the same session with bearer A the same call now returns `isError` with the sentinel text, a REST write is 503 `MAINTENANCE_HOLD` (not 401), and `GET /workflows/fx` with bearer A is 200.
- [ ] Case malformed flag: mint token C while held (2xx). Write the flag as `{}`, as invalid JSON, with `token_id` set to C's plaintext, with C's id in upper case, with C's id under `TOKEN_ID`, with two `token_id` keys (B's id then C's), and as an empty file; each time a write with bearer C is 503 `MAINTENANCE_HOLD`. Write it naming C's id once: the same write answers 2xx without a restart. The flag names C from here on.
- [ ] Case reads: while held, with no bearer, `GET /workflows` is 200 and lists `fx`; `GET /workflows/fx` is 200 with its name; `GET /workflows/fx/files/notes.md` is 200 with the known bytes; validate is 200 with `valid: true` and no hard finding in `errors`; MCP `workflow_get` of `fx` and `workflow_read_file` of the shared `@lib` file return `isError` false with the known content.
- [ ] Case other writes: while held, with no bearer, minting and then revoking a token answer 2xx; a trigger of `fx` is accepted and its row is `queued` and still `queued` 2 seconds later.
- [ ] Case rollback delete refused: while held, with bearer C (the flag names C by now), create `busy`, trigger it (queued), then `DELETE /workflows/busy` with bearer C is refused with today's running-instances answer (not 2xx, not `MAINTENANCE_HOLD`) and its folder is still on disk.
- [ ] Case resume: while held, `POST /api/v1/instances/{id}/resume` of the paused `two-step` run with no bearer answers 2xx and, polled with a deadline, its row reaches `completed` with an execution recorded for both nodes. Before the resume the test asserts again that the row is `paused` and that no walker is listed for it; when the row completes, the flag file still exists and the `fx` row is still `queued`.
- [ ] Case held restart: close the stack with the flag in place; call `initDomain` and `Start` again on the same config, rebuild the router and open a new MCP session; a REST create with no bearer is 503 `MAINTENANCE_HOLD`, one with bearer C is 201, and `GET /workflows/fx/files/notes.md` returns the bytes last written.
- [ ] Case held backfill, two held starts: before the first `initDomain` of a second stack (own directories, flag present) write a private workflow `legacy` to disk with no id in its `workflow.json` and keep its bytes. After the held start the bytes are identical, the registry resolves `legacy` to a non-nil id, `ds.workflowSvc.Load` returns that id, and a trigger of `legacy` is accepted and `queued`.
- [ ] Same case: close, start held again: bytes still identical, the same id. Close, remove the flag, start: `workflow.json` now carries that same id, its authored fields are unchanged, and the queued row runs.
- [ ] Case scope, file fallback (on that second stack, after its clear start): a private workflow `dup` without `only-shared.md` and a shared workflow `dup` with it, both put on disk before that start; `GET /workflows/dup` returns the private manifest and `GET /workflows/dup/files/only-shared.md` is 200 with the shared file's bytes. This pins why promotion refuses a name present in both scopes.
- [ ] Case scope, fallback without a shared manifest (same stack): a private workflow `half` without `stray.md`, and a shared folder `half` holding `stray.md` and no `workflow.json`. `GET /workflows/half` returns the private manifest, the shared scope lists no `half`, and `GET /workflows/half/files/stray.md` is still 200 with the shared folder's bytes. This pins why two manifests are not the whole test.
- [ ] Case restore, bytes MCP cannot carry (while clear, over the real `POST /mcp`): `PUT /workflows/fx/files/raw.bin` with the four bytes `61 ff fe 62` is 2xx and `GET` returns them. MCP `workflow_read_file` of it returns `isError` false, text that contains U+FFFD and whose UTF-8 bytes differ from the stored ones. Writing that text back with `workflow_write_file` changes the bytes on disk, and a second MCP read equals the first. The same for a shared `@lib` file seeded on disk with those bytes.
- [ ] Case restore, over the limit (while clear): a supporting file of `fx` and a shared `@lib` file, each 10 MiB plus one byte of `a`, seeded on disk. `GET` of the supporting file returns it whole; MCP `workflow_write_file` of that content, to `fx` and to `@lib`, returns `isError` with `content too large`, and `PUT` of it over REST is refused (not 2xx); both files on disk are unchanged.
- [ ] Same case: MCP `workflow_delete_file` of the supporting file then returns `isError` false and the file is gone, which is the deletion with no restore the rule stops.
- [ ] Case scope, a name owned elsewhere (same stack): insert a row for `taken` into the registry the stack wires (`main.go:779`) as the private workflow of another user id, with its folder under that user's scope and known bytes. As the local admin, `GET /workflows/taken` is 404, `POST /workflows` creating `taken` is refused as already existing (not 201), and the other owner's folder is byte-identical afterwards.
- [ ] Same case: the test never calls delete on `taken`. It pins why a recorded not-found authorizes no rollback deletion.
- [ ] Case pending destination (after every list call, since a pending destination also fails lists): with bearer C create `pend` and its file `notes.md`, then call `ds.layout.journal.BeginRelocation` from private `pend` to private `pend-dst` with a random id, as `layout_boot_settlement_test.go` does.
- [ ] Same case, reads, with bearer C: `GET /workflows/pend` and `GET /workflows/pend-dst` are each 503 `UNAVAILABLE` (not 200, not 404), and MCP `workflow_get` of each returns `isError` with exactly the text `workflow destination is awaiting durable mutation recovery; retry shortly` (not a not-found text).
- [ ] Same case, the existing endpoint: `GET /workflows/pend/files/notes.md` is still 200 with its bytes (which is why the snapshot rule reads the manifest first); `PUT /workflows/pend` and `PUT /workflows/pend/files/notes.md` are 503 `UNAVAILABLE` with bearer C and 503 `MAINTENANCE_HOLD` with no bearer; the files of `pend` on disk are unchanged.
- [ ] Same case, the absent endpoint, pinned separately: `PUT /workflows/pend-dst` and `PUT /workflows/pend-dst/files/notes.md` with bearer C are 404 (the target probe runs before settlement, as the contract says) and 503 `MAINTENANCE_HOLD` with no bearer; no `pend-dst` folder exists afterwards. The 404 here beside the 503 of the manifest read is the reason a write's not-found is never proof of absence.
- [ ] Same case, after a restart: close the stack with the flag and the journal entry in place, start again (the intent names an id the registry does not know, so boot cannot decide it, as in `layout_boot_settlement_test.go:35`). The intent file still exists; `GET /workflows/pend` and `GET /workflows/pend-dst` with bearer C are both 503 `UNAVAILABLE`; MCP `workflow_get` of each returns `isError` with the exact recovery text.
- [ ] Same case, writes after the restart, with bearer C: `PUT /workflows/pend` is 503 `UNAVAILABLE` and `PUT /workflows/pend-dst` is 404; the files of `pend` are unchanged and no `pend-dst` folder exists.
- [ ] Case flag removed: remove the flag; a create of a new name with no bearer answers 201 with no restart.
- [ ] Case unset: a second stack with its own directories and no `queue.holdflagpath` answers 201 to a create with no bearer while a file naming no token exists at the path the first stack used.
- [ ] Wire `SetWriteFence` in `initDomain` with the one `FlagFileHold`, before the `BackfillRegistry` call; make the root test and every `cmd/arbitron` test pass, the HOLD-S1 and HOLD-S2 root tests unchanged.
- [ ] Run `go test ./cmd/arbitron/`, then `go test -race ./domain/workflow/ ./adapter/filesystem/ ./adapter/http/`, then `go test ./...`, then `gofmt -l cmd/arbitron domain adapter`.
