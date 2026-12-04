# `arb` CLI — Implementation Plans: Shared Contract

**Spec:** `docs/specs/2026-12-04-arb-cli-spec.md`
**Designs:** `docs/designs/2026-12-04-arb-cli-design-phase-{1..5}.md` (phase 1 §0 holds the cross-phase decisions and package map).

Every task file in this directory implicitly includes this README. Read it before Step 1 of any task. The names, signatures, paths and constants below are the **single source of truth**: a task that uses a different spelling is wrong, not the README.

## Execution order and the split point

Tasks run strictly in this order: phase 1 tasks 1→N, phase 2 tasks 1→N, phase 3, phase 4, then phase 5. Phases 1–4 preserve existing MCP/REST response shapes except the explicitly approved pre-split repairs `DEP-SECRET-OUTPUT`, `DEP-TRIGGER-PRIORITY`, and `DEP-NOTIF-NO-IDENTITY` below. Those changes land in phase 2 tasks 3 and 15; all other pre-existing request behavior remains compatible. Secret-safe internal logging in phase 1 task 5 changes no wire bytes. **The last commit of phase 4 (phase 4, final task) is the split point.** Its commit message ends with the trailer line `Split-Point: arb-cli phase 1-4` so the first PR can be cut with `git log --grep='Split-Point: arb-cli'`. No phase-5 change (MCP shapes, MCP error codes, subscribe removal, phase-5 docs) may land before it.

## Global constraints (all tasks)

- Go module `github.com/arbitron/arbitron`, Go 1.25.5. Run `gofmt -w` on touched Go files. Go gate: `go test ./...`. Dashboard gate (run at the end of every phase): `cd dashboard && npx tsc --noEmit && npx vitest run`.
- Hexagonal layering: nothing under `domain/` imports `adapter/`. Authorization lives in services; handlers/tools never re-implement it.
- Tests that need the real server stack live in package `main` under `cmd/arbitron` and boot it with `initStartedDomain(ctx, configPath)` (`cmd/arbitron/started_domain_test.go`), then build REST with `adapthttp.NewRouterFromDeps(ds.httpDeps())` and MCP with `newMCPServer(ds)` (introduced in phase 1 task 1). Use `bootGroupAuthoringStack(t)` (`cmd/arbitron/group_authoring_e2e_test.go`) or the new `bootArbStack(t)` (phase 1 task 2) for a local-mode config. Use `callMCPTool`/`mcpText` (`cmd/arbitron/group_authoring_e2e_test.go`) for MCP calls and `adminCtxForLocalUser(t, ds)` (`cmd/arbitron/spawn_e2e_test.go`) for the local admin identity.
- Fixtures use synthetic secrets only (`sk-test-SYNTHETIC-0001`, `https://user:SYNTHETIC-PW@example.invalid/x`).
- Green verification commands must preserve test/build exit status: run Bash with `set -e -o pipefail`; expected-red commands use an explicit `if command; then exit 1; fi`. A `grep`/`tail` exit status or an unconditional final `echo` is never test evidence.
- Times are RFC 3339 (`time.RFC3339`). Commit after every green task with the exact command the task gives. Commit messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- No operator server address, hostname, port, or person is ever committed (phase 5 public-repo rule). Synthetic loopback fixture addresses and `example.invalid` test data remain allowed.

## Package map (who may import what)

| Package | Job | May import |
|---|---|---|
| `adapter/buildinfo` | `Version`, `Commit`, `Date` (ldflags) | stdlib only |
| `adapter/apidto` | response types + `APIVersion` | stdlib only |
| `adapter/apimap` | domain → `apidto` mappers, redactions, error classifier, list windows | `domain/...`, `adapter/apidto` |
| `adapter/apiparity` | parity rows, REST-only routes, embedded compatibility rules + removed-tool list | stdlib only |
| `adapter/importboundary` | the import-boundary checker | stdlib only |
| `adapter/restclient` | HTTP + websocket REST client | `adapter/apidto`, stdlib, `nhooyr.io/websocket` |
| `adapter/arbcli` | command table, runner, composites, output, exit codes, server selection | `adapter/apidto`, `adapter/apiparity`, `adapter/restclient`, `adapter/buildinfo`, cobra, `gopkg.in/yaml.v3` |
| `cmd/arb` | composition root only | `adapter/arbcli`, `adapter/buildinfo`, existing `github.com/mattn/go-isatty` for terminal detection |

## Cross-phase symbols (exact)

### Phase 1
- `adapter/buildinfo`: `var Version = "dev"`, `var Commit = "none"`, `var Date = "unknown"`; `func Line(binary string) string` → `"<binary> <Version> (commit <Commit>, built <Date>)"`. ldflags prefix: `-X github.com/arbitron/arbitron/adapter/buildinfo.Version=…` (same for `Commit`, `Date`). Makefile variable `BUILDINFO_PKG := github.com/arbitron/arbitron/adapter/buildinfo`.
- `cmd/arbitron/main.go`: `func newMCPServer(ds *domainStack) *adaptmcp.Server` = `adaptmcp.NewServerWithDeps("arbitron", buildinfo.Version, ds.mcpDeps())` + `adaptmcp.RegisterAllTools`. Both `runServe` and `runMCP` call it.
- `adapter/apidto` types (JSON tags reproduce today's REST bytes): `Instance`, `LayoutView` (+ its nested copies), `LayoutRetryAck`, `InstanceSummary`, `InstanceListItem` (embeds `InstanceSummary` + `Dismissed bool json:"dismissed"`), `EnrichedInstanceSummary`, `EnrichedInstanceListItem`, `InstanceList`, `NodeExecution`, `VariableSnapshot`, `Intervention`, `StatusResult{Status string json:"status"; ...}`, `WorkflowDefinition` (`= json.RawMessage`, the domain workflow marshalled exactly), `WorkflowSummary`, `Schedule`, `Notification`, `NotificationList`, `UnreadCount`, `Token`, `TokenCreated`, `User`, `SystemSettings`, `SystemConfig`, `ValidationResult`, `WorkflowStats`. Phase 1 task 3/4 fix exact fields by copying today's handler-local types.
- `adapter/apimap`:
  - `type Classification struct { Status int; Code string }`
  - `func Classify(err error) Classification` — unknown → `{500, "INTERNAL_ERROR"}`.
  - `func StatusForCode(code string) int` — inverse lookup used for stored turn failures (unknown code → 500).
  - Mappers: `Instance(inst *instance.Instance) apidto.Instance`, `LayoutView(v layout.View) *apidto.LayoutView`, `InstanceSummary(s instance.InstanceSummary) apidto.InstanceSummary`, `EnrichedSummary(e instance.EnrichedInstanceSummary, revealIdentity bool) apidto.EnrichedInstanceSummary`, `RevealIdentity(ctx context.Context, ownerID uuid.UUID) bool` (owner or admin), `NodeExecution(*instance.NodeExecution) apidto.NodeExecution`, `VariableSnapshot(*instance.VariableSnapshot) apidto.VariableSnapshot`, `Intervention(*instance.Intervention) apidto.Intervention`, `WorkflowDefinition(*workflow.Workflow) (apidto.WorkflowDefinition, error)`, `Schedule(*schedule.Schedule) apidto.Schedule`, `Notification(...)`, `Token(identity.Token) apidto.Token`, `User(instance.User) apidto.User`, `TeamsWebhookURL(raw string) string` (delegates to `config.RedactWebhookURL`).
- `adapter/importboundary`: `type Rule struct { Package string; Forbidden []string; Allowed []string }`, `func Check(rule Rule, deps []string) []string` (returns violating import paths), `func ListDeps(pkg string) ([]string, error)` (runs `go list -deps -f '{{.ImportPath}}' <pkg>`). The guard test is `adapter/importboundary/boundary_test.go:TestImportBoundaries` with a `rules` table; later phases append rows.
- Golden harness: `cmd/arbitron/rest_golden_test.go:TestRESTGoldens`, fixtures in `cmd/arbitron/testdata/rest-golden/<case>.json`, regenerated only with `ARB_UPDATE_GOLDEN=1`.

### Phase 2
- `adapter/apidto`: `const APIVersion = 1`; `type Health struct { Status string json:"status"; Version string json:"version"; APIVersion int json:"apiVersion" }`; `Connection`, `DiscoveryView`, `Profile`, `ProfileMutation`, `CapabilityRules`, `CatalogView`, `RefreshReport`, `IdentityPolicy`, `AuditEvent`, `GroupView`, `GroupDeleteResult`, `LibraryListing{Private []string json:"private"; Shared []string json:"shared"}`, `FileContent{Workflow string json:"workflow"; Path string json:"path"; Scope string json:"scope,omitempty"; Content string json:"content"}`, `InteractiveTurnReceipt{Accepted bool json:"accepted"; InstanceID string json:"instanceId"; TurnID string json:"turnId"}`, `InteractiveTurnResult{TurnID string json:"turnId"; InstanceID string json:"instanceId"; NodeID string json:"nodeId"; Status string json:"status"; Reply *string json:"reply,omitempty"; SessionCompleted bool json:"sessionCompleted"; Output map[string]any json:"output,omitempty"; Error *TurnError json:"error,omitempty"; CreatedAt string json:"createdAt"; CompletedAt *string json:"completedAt,omitempty"}`, `TurnError{Code string json:"code"; Message string json:"message"; Status int json:"status"}`, `InteractiveHistory{InstanceID string json:"instanceId"; NodeID string json:"nodeId"; Conversation map[string]any json:"conversation"}`.
- Turn statuses: `"pending"`, `"completed"`, `"failed"`.
- `adapter/apimap`: `type Window struct { Limit *int; Offset int }`, `func ParseWindowQuery(q url.Values) (Window, error)`, `func ParseWindowArgs(args map[string]any) (Window, error)`, `func ApplyWindow[T any](items []T, w Window) []T` (nil `Limit` = everything from `Offset`; omitted params = unchanged behaviour), `var ErrInvalidWindow`. Task 2 owns `func WindowNodeExecutions([]instance.NodeExecution, Window) []instance.NodeExecution`, `WindowVariableSnapshots([]instance.VariableSnapshot, Window) []instance.VariableSnapshot`, `WindowInterventions([]instance.Intervention, Window) []instance.Intervention`, `WindowAuditEvents([]audit.Event, Window) []audit.Event`, `WindowUsers([]instance.User, Window) []instance.User`, `WindowTokens([]identity.Token, Window) []identity.Token`, and `WindowSchedules([]schedule.Schedule, Window) []schedule.Schedule` in `adapter/apimap/record_window.go`. Explicit windows sort copies using the documented timestamp/ID tie-breakers before slicing; omitted windows preserve legacy order. Task 2 adds internal `instance.User.CreatedAt time.Time` (`json:"-"`), populated from `users.created_at` by `adapter/sqlite/user_repo.go:toDomainUser` and batch reads, plus `notification.ListFilters.StableOrder bool`, produced by the explicit-window parsers and applied in SQL before pagination; neither changes public DTO fields. `func RedactURLCredentials(raw string) string` (strips userinfo and masks secret-looking query values).
- `adapter/apidto.WorkflowRead = json.RawMessage` is the flat workflow manifest plus the retained MCP `arrangement` summary; `apimap.WorkflowRead(wf *workflow.Workflow, v layout.View) (apidto.WorkflowRead, error)` produces it. Phase 2 task 8 owns authorized, revision-consistent query/fallback and `GET /workflows/{name}?result=json`; legacy GET without that query stays unchanged. Phase 5 task 3 and the CLI consume this canonical binding.
- **Canonical JSON counterparts** of legacy raw/no-content routes and legacy workflow read/write JSON projections = the **same method and path plus the fixed query `result=json`** (`apiparity.CanonicalQuery = "result=json"`). Without the query the legacy wire behaviour is unchanged.
- Pagination query/arg names: `limit`, `offset` on REST and MCP.
- `@lib` (moved to `domain/workflow/library_route.go`): `func RouteLibrary(name, scope string) (isLib bool, err error)`, `func ParseLibraryScope(ctx context.Context, raw string) (scope Scope, isDefault bool, err error)`, `var ErrReservedLibraryName`, `var ErrScopeOnlyForLibrary`, `var ErrInvalidLibraryScope`. `ErrReservedLibraryName` classifies as 404 `NOT_FOUND` (reserved wrong-case spelling retains refusal); invalid scope/scope-only/path errors are 400. REST query `scope=private|shared`.
- Exact-scope reads (DEP-SCAN-SCOPE): `workflow.Service.LoadExact(ctx, scope Scope, name string) (*Workflow, error)`, `ListFilesExact(ctx, scope Scope, name string) ([]string, error)`, `ReadFileExact(ctx, scope Scope, name, rel string) ([]byte, error)`; REST query `workflowScope=private|shared` on `GET /workflows/{name}`, `GET /workflows/{name}/files`, `GET /workflows/{name}/files/*?result=json`.
- Canonical workflow-read service (phase 2 task 8): `domain/layout.WorkflowReadService`, `NewWorkflowReadService(workflows WorkflowReadAccess, layouts WorkflowLayoutReader) *WorkflowReadService`, `Read(ctx context.Context, name string, scope *workflow.Scope) (*workflow.Workflow, layout.View, error)`; task 8 also adds `(*layout.QueryService).WorkflowLayoutExact(ctx context.Context, scope workflow.Scope, name string) (layout.View, error)`; its new `WorkflowLayoutReader` port declares both that method and ordinary `WorkflowLayout`. Exact reads and locked revision reloads use `workflow.Service.LoadExact` through narrow `ExactWorkflowAccess`; missing support fails closed without changing existing `WorkflowAccess` or its fakes. Root field `domainStack.workflowRead *layout.WorkflowReadService` is constructed from `ds.workflowSvc`/`ds.layoutQuery()` and injected as `RouterDeps.WorkflowRead`. Phase 5 task 3 adds MCP port `WorkflowReadService` with that same `Read` method and `Deps.WorkflowRead WorkflowReadService`, supplied by `mcpDeps` from the identical root instance.
- Admin services (DEP-PARITY): `domain/settings/system_admin.go`: `type SystemAdmin struct`, `func NewSystemAdmin(teams *config.SettingsStore, queue QueueConfigurator, queueSettings QueueSettingsStore) *SystemAdmin`, `func (a *SystemAdmin) UpdateQueueConfig(ctx context.Context, globalCap, perUserCap int) (QueueConfigResult, error)`, `func (a *SystemAdmin) UpdateTeamsConfig(ctx context.Context, upd TeamsUpdate) (config.TeamsSettings, error)`; admin gate inside (`identity.ErrForbidden`-classified → 403).
- Shared queue-cap wiring (phase 2 task 9): `queue.Manager.SetQueueCapsStore(*config.QueueCapsStore)` shares `domainStack.queueCaps` with `settings.SystemAdmin`; `SystemAdmin.ApplyQueueConfigLegacy(ctx context.Context, globalCap, perUserCap int) (QueueConfigResult, error)` preserves the pre-split MCP update behavior. `mcpDeps` injects the same `QueueCaps`/`SystemAdmin` pointers, avoiding unsynchronized duplicate config writes.
- Instance list query (DEP-PARITY): `domain/engine/instance_list_query.go`: `type InstanceListQuery struct`, `func (q *InstanceListQuery) List(ctx context.Context, req InstanceListRequest) (InstanceListPage, error)` — the REST dismissal-aware list moved out of `InstanceHandler.List`.
- Interactive turns (DEP-INTERACTIVE):
  - `domain/instance/interactive_turn.go`: `type TurnStatus string` (`TurnPending`, `TurnCompleted`, `TurnFailed`), `type InteractiveTurn struct { ID, InstanceID uuid.UUID; NodeID string; NodeExecutionID uuid.UUID; Status TurnStatus; Reply *string; SessionCompleted bool; Output map[string]any; ErrorCode, ErrorMessage string; CreatedAt time.Time; CompletedAt *time.Time }`, `type InteractiveTurnRepository interface { Create(ctx, *InteractiveTurn) error; Complete(ctx, *InteractiveTurn) error; Fail(ctx, id uuid.UUID, code, message string, at time.Time) error; Get(ctx, instanceID, turnID uuid.UUID) (*InteractiveTurn, error); FailPending(ctx, code, message string, at time.Time) (int, error); DeleteFinishedBefore(ctx, cutoff time.Time) (int, error) }`, `var ErrTurnNotFound`.
  - SQLite: `adapter/sqlite/migrations/041_interactive_turns.{up,down}.sql`, `adapter/sqlite/interactive_turn_repo.go:NewInteractiveTurnRepo(db *sql.DB) *InteractiveTurnRepo`.
  - `domain/engine/interactive_turns.go`: `type InteractiveTurnService interface { AcceptMessage(ctx, instanceID uuid.UUID, content string) (instance.InteractiveTurn, error); TurnResult(ctx, instanceID, turnID uuid.UUID) (instance.InteractiveTurn, error); History(ctx, instanceID uuid.UUID) (InteractiveHistory, error); SendMessageSync(ctx, instanceID uuid.UUID, content string) (instance.InteractiveTurn, error); SetLifetimeContext(ctx context.Context) }`, `type InteractiveHistory struct { InstanceID uuid.UUID; NodeID string; Conversation map[string]any }`, `var ErrTurnServiceNotStarted`, `var ErrEmptyMessage`, `func ClassifyTurnFailure(err error) (code, message string)`, setter `SetTurnStore(instance.InteractiveTurnRepository)` on the concrete handler. Turn failure codes: `NOT_FOUND`, `FORBIDDEN`, `NOT_INTERACTIVE_WAIT`, `CONFLICT`, `UPSTREAM_ERROR`, `TURN_INTERRUPTED`, `INTERNAL_ERROR`. `apimap.Classify`: `ErrNotInteractiveWait`→409 `NOT_INTERACTIVE_WAIT`; `ErrInteractiveTurnInProgress`→409 `CONFLICT`; `ErrTurnServiceNotStarted`→503 `UNAVAILABLE`; `ErrEmptyMessage`→400 `BAD_REQUEST`; `instance.ErrTurnNotFound`→404 `NOT_FOUND`; `StatusForCode("UPSTREAM_ERROR")`=502, `StatusForCode("TURN_INTERRUPTED")`=503.
  - Composition root: `domainStack.interactiveTurns engine.InteractiveTurnService`, `domainStack.turnRepo instance.InteractiveTurnRepository`; `Start(ctx)` calls `ds.interactiveTurns.SetLifetimeContext(ctx)` after `FailPending(ctx, "TURN_INTERRUPTED", …)` and `DeleteFinishedBefore(now-7d)`. Retention: finished turns kept 7 days.
  - REST: `POST /api/v1/instances/{id}/interact/messages` body `{"content":"…"}` → 202 `InteractiveTurnReceipt`; `GET /api/v1/instances/{id}/interact/turns/{turnId}` → 200 `InteractiveTurnResult`; `GET /api/v1/instances/{id}/interact/history` → 200 `InteractiveHistory`.
  - Bus: a failed detached turn publishes `interactive.error` with `Data: {"message", "code", "turnId"}`.
- `RouterDeps` new fields (exact): `Version string`, `Connections *provider.ConnectionService`, `ModelDiscovery *provider.ModelDiscoveryService`, `Profiles *provider.ProfileService`, `ModelCatalog ModelCatalogAdmin`, `IdentityPolicy *modelidentity.PolicyService`, `AuditSvc *audit.Service`, `SystemAdmin *settings.SystemAdmin`, `InstanceList *engine.InstanceListQuery`, `InteractiveTurns engine.InteractiveTurnService`, `WorkflowRead *layout.WorkflowReadService`. All filled in `cmd/arbitron/main.go:domainStack.httpDeps()`.
- `adapter/apiparity`:
  - `type ResultKind string` consts `ResultJSON = "json"`, `ResultAccepted = "accepted"`, `ResultLegacyRaw = "legacy-raw"`, `ResultLegacyJSON = "legacy-json"`, `ResultLegacyNoContent = "legacy-no-content"`.
  - `type Binding struct { Method, Path string; Query string; Result ResultKind; Role string }` (`Path` relative to `/api/v1`, chi pattern syntax; `Role` is `""`, `"accept"` or `"result"`).
  - `type Row struct { Tool string; REST []Binding; Exempt string; CLIExclusion string; Note string }`. `Exempt` removes a row from parity (removed tools); `CLIExclusion` is a permanent reason a retained row has no `arb` command while staying in MCP↔REST equality. Only the three token rows carry it: `CLIExclusion: "spec non-goal: token management"` (constant `cliExclusionTokenMgmt`).
  - `type RESTOnly struct { Method, Path, Reason string; CLICommand string }`.
  - `func Rows() []Row`, `func Lookup(tool string) (Row, bool)`, `func RESTOnlyRoutes() []RESTOnly`, `const CanonicalQuery = "result=json"`.
  - `type CompatRule struct { Tool string json:"tool"; Kind string json:"kind"; Path string json:"path"; Replacement string json:"replacement,omitempty"; Note string json:"note,omitempty" }`, kinds `removed_key`, `renamed_key`, `changed_value`, `changed_envelope`; `func CompatibilityRules() []CompatRule` from embedded `adapter/apiparity/compat_rules.json`; `func RemovedTools() []string` from embedded `adapter/apiparity/removed_tools.json` (`instance_subscribe`, `instance_unsubscribe`, `system_subscribe`, `system_unsubscribe`).
- Parity tests: `cmd/arbitron/parity_table_test.go:TestParityTable`, harness `cmd/arbitron/parity_fixtures_test.go:TestParityFixtures` (phase 2: key-difference guard; phase 5: full equality).

### Phase 3
- `adapter/restclient`: `type Config struct { BaseURL string; CACertPEM []byte; Token string; Transport http.RoundTripper; Timeout time.Duration }`, `func New(cfg Config) (*Client, error)`, `func (c *Client) BaseURL() string`, `type Request struct { Method, Path string; Query url.Values; Body []byte }`, `type Response struct { Status int; Body []byte; Envelope *ErrorEnvelope }`, `type ErrorEnvelope struct { Error string json:"error"; Code string json:"code" }`, `func (c *Client) Do(ctx context.Context, req Request) (*Response, error)`, `type UnreachableError struct { URL string; Err error }`, `func (c *Client) Health(ctx context.Context) (apidto.Health, *Response, error)`.
- `adapter/arbcli`:
  - `type Env struct { Args []string; Getenv func(string) string; Stdin io.Reader; Stdout, Stderr io.Writer; StdoutIsTerminal bool; Version, Commit, Date string; Transport http.RoundTripper; Now func() time.Time; Sleep func(context.Context, time.Duration) error; Interrupt <-chan struct{} }`, `func Run(ctx context.Context, env Env) int`.
  - Exit codes: `ExitOK=0`, `ExitError=1`, `ExitUsage=2`, `ExitNotFound=3`, `ExitAuth=4`, `ExitRejected=5`, `ExitUnavailable=6`, `ExitRunFailed=7`, `ExitTimeout=8`, `ExitInterrupted=130`; `func ExitForStatus(status int) int`.
  - `type CLIError struct { Code, Message string; Status int; Exit int }` written to stderr as `{"error":{"code":…,"message":…,"status":…}}`; CLI codes `USAGE`, `UNREACHABLE`, `INCOMPATIBLE_SERVER`, `INTERNAL`, `TIMEOUT`, `RUN_FAILED`, `INTERRUPTED`, `FINDINGS`.
  - `func WriteJSONValue(w io.Writer, body []byte, terminal bool) error` (json.Indent / json.Compact, trailing newline).
  - Server selection: `type ServerSelection struct { URL, CACertPath, Source string }`, `func SelectServer(flagServer, flagCA string, getenv func(string) string, readFile func(string) ([]byte, error)) (ServerSelection, error)`; env `ARB_SERVER`, `ARB_CA_CERT`, `ARB_TOKEN`, `ARB_API_KEY`; config `$XDG_CONFIG_HOME/arb/config.yaml` else `$HOME/.config/arb/config.yaml`, keys `server`, `ca_cert`; default `http://localhost:8080`.
  - `const MinAPIVersion = 1`.
  - Command table: `type Marker string` (`MarkerNone=""`, `MarkerComposite="composite"`, `MarkerCLIOnly="cli-only"`); `type Source string` (`SourcePositional`, `SourceFlag`, `SourceDocument`, `SourceContent`, `SourceSecret`, `SourceURL`, `SourceInputs`, `SourceWindow`); `type Dest string` (`DestPath`, `DestQuery`, `DestBody`, `DestNone`); `SourceURL` maps a logical URL argument to an ordinary-value flag plus a mutually exclusive file/stdin source; credential-bearing direct flag values are rejected locally, and secret file contents/components are registered before I/O (task 4 declares it, task 5 resolves it, task 8 consumes it for connection `base_url`). `type Conversion string` (`ConvNone`, `ConvJSONString`, `ConvNumberString`); `type Arg struct { Name string; Type string; Required bool; Description string; Source Source; Flag string; Dest Dest; DestName string; Conversion Conversion; EnvVar string }`; `type Command struct { Path []string; Tool string; Marker Marker; Short string; Args []Arg; QuietField string; QuietAbsentWhenFalse string; Run CompositeFunc }`; `type CompositeFunc func(ctx context.Context, rc *RunContext, args []string) error`; `func CommandTable() []Command`.
  - `type RunContext struct { Env *Env; Client *restclient.Client; Server ServerSelection; Stdout, Stderr io.Writer; Terminal, Table, Quiet bool; QuietAbsentWhenFalse string }`; The runner copies `Command.QuietAbsentWhenFalse` into the per-command context; only `schedule_run_now` may set it to `"fired"` with `QuietField: "instanceId"`: under quiet output explicit `fired:false` emits zero bytes and succeeds, `fired:true` requires the strict identifier, and missing/non-boolean `fired` is INTERNAL. Creation aliases `workflow copy/duplicate/publish` and run triggers `instance rerun` / `schedule run-now` support quiet identifiers too. The runner creates the context without opening a connection; `Connect`/`Handshake` initialize it lazily so offline discovery and CLI-version reporting do not depend on config or CA validity. `func (rc *RunContext) Call(ctx context.Context, b apiparity.Binding, pathParams map[string]string, query url.Values, body []byte) (*restclient.Response, error)` (substitutes `{param}` and `*` with `url.PathEscape`d values, appends `b.Query`); `func (rc *RunContext) Emit(resp *restclient.Response, quietField string) error` (2xx → output rules; non-2xx → `*CLIError` from status/envelope); `func (rc *RunContext) Fail(err error) int` (writes the stderr envelope, returns the exit code).
  - `arb commands --json` element: `{"path","description","tool","marker","positionals":[{"name","description","required"}],"flags":[{"name","type","required","description"}],"inputs":[...]}`.
  - In-process test driver: `cmd/arbitron/arb_inprocess_helpers_test.go:runArb(t *testing.T, baseURL string, stdin string, env map[string]string, args ...string) (stdout, stderr string, code int)`.
- `cmd/arb/main.go`: wires `os.Args[1:]`, `os.Getenv`, std streams, terminal detection by `isatty.IsTerminal(os.Stdout.Fd())` (`github.com/mattn/go-isatty`, already present in `go.mod`; `/dev/null` and pipes are not terminals), `buildinfo.*`, `signal.NotifyContext`; `os.Exit(arbcli.Run(...))`.

### Phase 4
- `adapter/restclient/websocket.go`: `type Frame struct { Raw json.RawMessage; Type string; Timestamp string; SourceInstanceID string; InstanceID string; Data json.RawMessage }`, `type Stream struct`, `func (c *Client) OpenInstanceStream(ctx context.Context, id string, subtree bool) (*Stream, error)`, `func (c *Client) OpenSystemStream(ctx context.Context) (*Stream, error)`, `func (s *Stream) Next(ctx context.Context) (Frame, error)`, `func (s *Stream) Close() error`, `type UpgradeError struct { Status int; Envelope *ErrorEnvelope }`, `var ErrStreamClosed`.
- `adapter/arbcli`: `reconnect.go:ReconnectDelays = []time.Duration{1s, 2s, 4s}`; CLI line types `arb.state`, `arb.reconnecting`; `checkrefs.go` finding JSON `{"kind","workflow","scope","file","line","tool","token","confidence"}` with kinds `removed_tool`, `obsolete_field`, `changed_response` and confidence `confirmed` / `candidate`.
- Release artifacts: `arb_<version>_<os>_<arch>` beside `arbitron_<version>_<os>_<arch>`.

### Phase 5
- `adapter/mcp/errors.go`: `func ToolError(err error) *gomcp.CallToolResult` → text `{"error":{"code":…,"message":…}}` using `apimap.Classify`; `func ToolErrorCode(code, message string) *gomcp.CallToolResult`.
- `adapter/mcp/deps.go` gains `WorkflowRead WorkflowReadService` (phase 5 task 3; shared root instance above), `InteractiveTurns engine.InteractiveTurnService`, `InstanceList *engine.InstanceListQuery`, `SystemAdmin *settings.SystemAdmin`.
- Release notes: `docs/reference/mcp-response-changes.md`, checked by `adapter/apiparity/release_notes_test.go:TestReleaseNotesCoverCompatRules`.

## Dependency provenance and gate meaning

A named planned producer closes a planning dependency; it does not claim that code is already implemented. Implementers run tasks in the order above and verify each producer before its consumers. Every owner decision is recorded below (resolved 2026-12-04); operator-only work lives in "Operator follow-up (not for implementation)" sections and never in checkbox steps. Never exclude a known outcome, array, redacted field or load-bearing argument from equality to make parity green.

| Dependency | Producer tasks and production sink |
|---|---|
| DEP-SHARED | Phase 1 tasks 1, 3–5 create build metadata, DTOs, mappers and classifier; task 2 drives the production router before/after while preserving caller payloads and raw files; task 5 makes `adapter/http/errors.go:WriteError` log status/code without arbitrary internal detail (`TestWriteError_InternalDetailNeverLogged`), consumed by phase-5 secret-error/log tests; task 6 enforces boundaries. |
| DEP-PARITY | Phase 2 tasks 1, 3–9, 12–15 produce routes, authorized shared queries, `httpDeps` injections, health, registry and per-row fixtures; phase 3 task 11 closes the CLI inventory; phase 5 task 8 requires actual response equality. The owner decisions below define the contracts it checks. |
| DEP-PAGING | Phase 2 task 2 creates shared windows including retained per-run list results; task 7 supplies both library scopes; phase 3 tasks 5–8 supply CLI flags; phase 5 tools consume those same windows. Omitted arguments preserve legacy defaults. |
| DEP-INTERACTIVE | Phase 2 tasks 10–12 create durable correlated turn records, capture at the conversation producer, inject lifetime/store/services in `domainStack`, and expose receipt/result/history; phase 4 task 4 waits for that exact result; phase 5 task 6 returns it synchronously. |
| DEP-CHECK-RULES | Phase 2 tasks 13 and 15 produce embedded persistent removal/compatibility data and fixtures; phase 4 task 5 consumes it; phase 5 tasks 7–10 preserve the rules after tool removal and generate notes/repair tests. |
| DEP-CLI | Phase 3 tasks 1–10 create and wire config/input/client/runner/binary; phase 4 tasks 1–4 wire websocket watching, signals, reconnects and waiting send; phase 4 task 10 drives the real executable. |
| DEP-RETAINED-LAYOUT-READ | Phase 2 task 8 supplies canonical workflow manifest plus the existing retained MCP arrangement summary via `WorkflowRead`, without changing legacy REST. Phase 5 task 3 preserves that information and its regression tests; phase 3 uses the canonical parity binding. |
| DEP-SCAN-SCOPE (exact reads) | Phase 2 task 8 produces service-authorized exact-scope workflow reads and `QueryService.WorkflowLayoutExact` (including locked stale-revision refresh), consumed by phase 4 task 5 and the canonical read service. This closes same-name private/shared shadowing; by owner decision DEP-SCAN-SCOPE the caller-visible scope is sufficient, so no cross-user listing is built. |

## Resolved owner decisions (2026-12-04)

Each former escalation is closed by the owner's choice below. Implementers follow these rules without asking again.

- `DECISION: DEP-TOKEN-POLICY` (option A) — `token_create/list/revoke` remain retained MCP tools with their REST routes, and they stay in MCP↔REST equality (`token_create` keeps returning the one-time plaintext on both). The `arb` CLI permanently builds **no** token command and never prints a token: tokens mean nothing in local mode (every caller is the local admin), and token management belongs with the later login/auth work. The three rows carry `CLIExclusion: "spec non-goal: token management"`; the inventory test (phase 3 task 11) pins exactly these three as excluded. No spec amendment.
- `DECISION: DEP-SECRET-OUTPUT` (option A) — settings output redacts catalog credentials on every surface. Producer: phase 2 task 3 makes `adapter/apimap.SystemSettings` return `CatalogURL: RedactURLCredentials(v.CatalogURL)` (the single projection behind REST `GET/PUT /system/settings`, the dashboard and phase-5 MCP). Credential-free URLs keep their bytes; the change is listed in the release notes. Round-trip guard: `domain/settings.Service.Update` rejects a `catalogUrl` containing the redaction marker (400 `INVALID_SETTINGS`), and the dashboard Settings page re-sends `catalogUrl` only when edited. `Service.ReadInternal` stays unredacted.
- `DECISION: DEP-SCAN-SCOPE` (option A) — the caller-visible scope (caller's private plus visible shared workflows and `@lib`) is sufficient. In local mode — the supported target, and how the operator's servers run — that is complete coverage. `check-refs` states the boundary on stderr without escalation wording; no cross-user listing is built and no follow-up is planned.
- `DECISION: DEP-TRIGGER-PRIORITY` (option A) — an invalid trigger priority is a standard 400 `BAD_REQUEST` (`invalid priority "<v>": must be high, normal, or low`) on REST and MCP. Producer: phase 2 task 15 (pre-split) adds `domain/instance.ValidatePriority`/`ErrInvalidPriority`, called by `Engine.TriggerWithDepartment` and classified by `apimap.Classify`. The invalid-input equality case stays enabled.
- `DECISION: DEP-NOTIF-NO-IDENTITY` (option A) — notification reads without identity fail closed everywhere. Producer: phase 2 task 15 (pre-split) adds `domain/notification.OwnerScope` (no identity → `&uuid.Nil`); REST `notifOwnerID` and MCP `mcpNotifOwnerID` delegate to it. Authorized test change: `adapter/http/notification_handler_test.go:TestNotificationHandler_OwnerScoping/no_identity_in_context_yields_nil_OwnerID_(local_mode)` becomes `no_identity_in_context_fails_closed` asserting `uuid.Nil`. Local mode is unaffected because the auth middleware always injects the local admin identity.
- `DECISION: DEP-DEV-TOOLING-REFRESH` (option A) — refreshing the dev host's installed `arbdev.sh` tooling is operator follow-up (phase 4 task 6, "Operator follow-up (not for implementation)"); the bats suites are the implementation's verification.
- `DECISION: DEP-ROLLOUT` (option A for H1–H7) — inventory, deployments, before/after server scans, loaded-content repairs and release publication are operator follow-up (phase 5 task 11, "Operator follow-up (not for implementation)"). Phase 5 task 11 ships the runbook, PR template and their tests.

## Task index

| Phase | Task | Title |
|---|---|---|
| 1 | 1 | `adapter/buildinfo`, ldflags, `newMCPServer` wiring |
| 1 | 2 | REST golden characterization harness (`bootArbStack`, `TestRESTGoldens`) |
| 1 | 3 | `apidto`/`apimap` for instances, traces, variables, interventions, layout; instance handlers switch |
| 1 | 4 | `apidto`/`apimap` for workflows, schedules, notifications, tokens, users, system settings; handlers switch |
| 1 | 5 | Shared error classifier `apimap.Classify`; handler mappers delegate |
| 1 | 6 | Import-boundary checker and guard test |
| 2 | 1 | `/health` version handshake |
| 2 | 2 | List windows (`apimap.Window`) on REST and MCP list operations |
| 2 | 3 | Connection routes + secret-safe projection |
| 2 | 4 | Profile + provider-capabilities routes |
| 2 | 5 | Model catalog + identity policy routes |
| 2 | 6 | Workflow lifecycle, audit and group routes |
| 2 | 7 | Shared `@lib` routing + REST `@lib` file routes |
| 2 | 8 | Canonical JSON counterparts (`result=json`) + exact-scope reads |
| 2 | 9 | Shared admin services: `SystemAdmin`, `InstanceListQuery` |
| 2 | 10 | Interactive turn store (domain port + SQLite) |
| 2 | 11 | Conversation accept-then-run, turn results, history |
| 2 | 12 | Interactive REST routes + composition-root lifetime wiring |
| 2 | 13 | `adapter/apiparity` table + compatibility rules |
| 2 | 14 | Parity table test (MCP tools ↔ REST routes) |
| 2 | 15 | Per-row fixture harness + key-difference guard |
| 3 | 1 | `adapter/restclient` HTTP client |
| 3 | 2 | Output writer, error envelope, exit codes |
| 3 | 3 | Server selection, config file, CA |
| 3 | 4 | Command table types, flag derivation, generic runner, handshake |
| 3 | 5 | Input conventions |
| 3 | 6 | Command entries: workflows, files, `@lib`, groups, layout |
| 3 | 7 | Command entries: instances, traces, variables, interactive history, layout |
| 3 | 8 | Command entries: administration |
| 3 | 9 | `arb version`, `arb commands --json`, help |
| 3 | 10 | `cmd/arb` composition root + real-router CLI e2e |
| 3 | 11 | Parity test `arb` column + import-boundary rows |
| 4 | 1 | Websocket client |
| 4 | 2 | `arb instance watch` |
| 4 | 3 | `arb system watch` + signals |
| 4 | 4 | `arb interactive send` (waiting composite) |
| 4 | 5 | `arb workflow check-refs` |
| 4 | 6 | `make dist` + release/build workflows |
| 4 | 7 | `install.sh` installs the pair |
| 4 | 8 | `install-lib.sh` over REST |
| 4 | 9 | Docs (non-breaking) |
| 4 | 10 | Root end-to-end test with the real `arb` binary (split point) |
| 5 | 1 | MCP coded tool errors |
| 5 | 2 | MCP instance/trace/variables tools → shared shapes |
| 5 | 3 | MCP workflow/library/group/audit/layout tools → shared shapes |
| 5 | 4 | MCP connection/profile/catalog/policy tools → shared shapes |
| 5 | 5 | MCP system/settings/notification/user/token/schedule tools → shared shapes |
| 5 | 6 | `interactive_send_message` returns the captured turn; history via service |
| 5 | 7 | Remove subscribe tools |
| 5 | 8 | Shape-equality test replaces the key-difference guard; stdio check |
| 5 | 9 | Release-notes document + coverage test |
| 5 | 10 | Repairs: samples, skills, AGENTS.md, README, superseded notes |
| 5 | 11 | Rollout runbook + PR template (neutral labels) |
