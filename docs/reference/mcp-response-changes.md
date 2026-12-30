# MCP response changes (arb CLI release)

This release makes the Arbitron MCP server return the **same JSON as the REST
API** for every tool, gives MCP tool errors the REST error **code**, makes
`interactive_send_message` return the assistant's completed reply, renames the
remaining snake_case settings arguments to camelCase, and removes the four MCP
event-subscription tools, which never delivered events.

MCP remains supported. For agents and scripts the default interface is now the
`arb` command-line client: `arb commands --json` lists every command and the MCP
tool it replaces. The REST API (`/api/v1`) is unchanged by this release.

How the release body is produced: the release pipeline is unchanged and sets no
release body. When tagging, the operator links to or pastes this document into
the GitHub release body.

## Who is affected

- MCP clients and agent prompts that read fields out of MCP tool results.
- Workflows and `@lib` files (prompts, scripts, templates) that tell an agent to
  call an Arbitron MCP tool and then use a field from its result.
- Anything that matches on MCP error text.
- Anything that calls a removed subscribe tool.

To find affected loaded content on a server, run `arb workflow check-refs`
(read-only) against it, selecting the server with `--server` or `ARB_SERVER`.
It reports each reference to a removed tool or obsolete field as one JSON line
(`kind`, `workflow`, `scope`, `file`, `line`, `tool`, `token`, `confidence`) and
exits `0` when clean and `5` when there are findings. A `candidate` finding is
an obsolete key found without the tool's name in the same file, but with the tool
named in another file of the same workflow/scope or `@lib` scope; review it
before deciding it is a real reference. A key that is still a current MCP
argument of the tool (`id` for `instance_retry`, `context_window` for
`profile_create`) is always a `candidate`: naming the tool in the same file
cannot confirm it, because that is also how every caller spells the argument.
An argument whose name differs only in REST (the "REST name only" rows below)
is not reported. Keys are not reported when the tool is
named nowhere in that scan unit. `--dispositions <file>` retires triaged
candidates; confirmed findings are never retired. Wildcard rules without a matchable token are
listed in `unscanned_rules` on the stderr coverage line; they do not produce
findings. Repair content through the normal workflow and `@lib` update paths.

## 1. Results use the REST shapes

Every retained tool now returns the canonical REST result for the same request,
built by the same shared mapper. In practice:

- Keys are camelCase. Domain structs that MCP used to return directly (for
  example `instance_get`, `trace_get`, `trace_get_node`, `variables_history`,
  `trace_interventions` and the rows of `instance_list`) no longer carry
  PascalCase keys such as `WorkflowName` or `OwnerID`; they carry the REST keys
  (`workflowName`, `ownerId`, …) and the REST derived fields (for example
  `webhookUrl`, `interactiveNodeId`, `interactiveActive` and `layout` on an
  instance). REST and the shared shapes omit empty values on renamed keys.
- Redactions are identical on both surfaces: a submitter's account identity is
  shown only to the run owner or an admin, a webhook secret hash is never
  returned, Teams webhook URLs are redacted, and credentials embedded in
  connection, profile and catalog URLs are removed.
- Mutation results are the REST results for the same operation (status objects
  and created resources) instead of MCP-specific `{"status": …, "name": …}`
  maps.

The table at the end of this document lists every key path that changed, per
tool.

### File reads and deletes

- `workflow_read_file` (including `name: "@lib"`) returns a JSON object instead
  of the raw file text:

  ```json
  {"workflow": "commit-review", "path": "prompts/review.md", "content": "…file text…"}
  ```

  For an `@lib` read that passes `scope`, the object also carries that
  `"scope"`; the default effective read (private, then shared) omits it. Read
  the text from `content`.
- `workflow_write_file` (ordinary workflows and `@lib` alike) returns
  `{"status": "written"}`, the REST result; it no longer echoes `name`,
  `path` or `scope`.
- `workflow_delete_file` and the other delete tools return the REST
  `?result=json` status object: `workflow_delete_file` returns
  `{"status": "deleted", "name", "path"}` (plus `"scope"` for `@lib`),
  `workflow_delete` returns `{"status": "deleted", "name"}`, and
  `schedule_delete` / `token_revoke` return `{"status", "id"}`.

### `instance_list` defaults

`instance_list` now applies the same defaults as `GET /api/v1/instances`:

- With no `limit`, it returns up to **500** rows (previously 50). `limit` is
  still capped at 500; `offset` is unchanged.
- Runs the caller has **dismissed** in the dashboard are omitted, as they are in
  the REST list. Each row carries `"dismissed": false`.

### Approved pre-split repairs

The additive build also ships the owner's approved compatibility repairs:
invalid trigger priority returns 400 `BAD_REQUEST` (`DEP-TRIGGER-PRIORITY`),
notification reads without identity fail closed (`DEP-NOTIF-NO-IDENTITY`), and
credential-bearing settings `catalogUrl` is redacted on REST, MCP and the
dashboard (`DEP-SECRET-OUTPUT`). Local-mode middleware supplies the local admin.
Token tools remain retained on MCP/REST and token creation returns its one-time
plaintext there; `arb` has no token-management command and never prints a token
(`DEP-TOKEN-POLICY`).

Owner-decided error-code changes (2026-12-09), identical on REST, MCP and `arb`:

- `schedule_run_now` (`POST /schedules/{id}/run`) on a schedule whose workflow
  is missing or deleted returns 404 `NOT_FOUND` instead of a sanitized 500
  `INTERNAL_ERROR`; `arb schedule run-now` exits 3.
- `interactive_end_session` (`POST /instances/{id}/interact/end`) while a turn
  is in flight returns 409 `CONFLICT` ("a turn is in progress; wait for the
  current response"), the same as abandon, instead of a sanitized 500
  `INTERNAL_ERROR`; `arb interactive end` exits 5.
- `system_update_queue_config` (`PUT /system/config/queue`) accepts each cap
  (global and per-user) only in 1 through 256, whether sent as a JSON number
  or, on MCP, as a string. 0 no longer means "unlimited" through the API: 0,
  257 and above, negatives and overflow are 400 `BAD_REQUEST` and change
  neither cap; `arb system update-queue-config` exits 5 (a fraction or a
  non-number, or a value past int64, is refused locally, exit 2). A cap
  already stored outside the range (a `config.yaml` 0 = unlimited) is still
  read and honoured; only writes are checked.
- Workflow create and parallel-group upsert and delete are now audited: each
  success adds one event (`workflow.create`, `workflow.group_upsert`,
  `workflow.group_delete`) to the `workflow_audit` trail
  (`GET /workflows/{name}/audit`); a refused operation adds none.

### Other per-tool behaviour changes

These follow from returning the REST result; the table at the end lists the
key paths.

- `instance_trigger` returns `{"instanceId", "state"}` (`state` is `running` or
  `queued`) instead of `{"id", "queued"}`; an omitted priority means `normal`.
- `instance_pause`, `instance_resume` and `instance_retry` return `{"status"}`;
  `instance_cancel` returns `{"status", "state"}`; none echo `id`.
  `instance_rerun` returns `{"instanceId", "state": "running"}` instead of
  `{"status": "rerun", "newId"}`. `instance_set_priority` returns
  `{"status": "priority_updated"}` instead of
  `{"status": "updated", "id", "priority"}`.
- A malformed `parent` on `instance_list` is `INVALID_PARENT`, as on REST.
- `workflow_get` returns the canonical REST `?result=json` workflow read: the
  flat saved definition plus its existing `arrangement` summary (no geometry).
  Its saved revision, fallback status and retry eligibility remain available.
  `workflow_create` and `workflow_update` return the saved definition.
  `workflow_audit` events use camelCase keys and an empty trail is `[]`.
  A rejected `workflow_group_upsert` is `GROUP_VALIDATION_FAILED`.
- `interactive_end_session` returns `{"output": {…}}` (an empty object when the
  node produced none) instead of the bare output map.
- `notification_list` returns `{"items", "hasMore"}` with REST paging defaults
  instead of a bare array; `notification_unread_count` returns `{"count"}`
  instead of `{"unreadCount"}`; `notification_mark_read` returns
  `{"status": "ok"}` instead of `{"status": "all marked read"}`;
  `notification_dismiss` returns `{"status": "dismissed"}` and
  `user_set_role` returns `{"status": "ok"}` — neither echoes `id` or `role`
  any more. `token_revoke` (`{"status": "revoked", "id"}`) and
  `schedule_delete` (`{"status": "deleted", "id"}`) keep their shape: it is the
  REST `?result=json` result.
- `system_update_queue_config` and `system_update_teams_config` return the
  REST results (no `"status": "updated"`), and a queue re-evaluation failure
  after an accepted cap change is logged on the server, as on REST, instead of
  failing the call.
- `token_list`, `user_list` and `schedule_list` accept `limit` and `offset`
  with the REST semantics.
- The connection, profile, `provider_capabilities`, `model_catalog_*` and
  `model_identity_policy_*` tools return the REST resources with camelCase keys
  (for example `baseUrl`, `selectionMode`, `connectionRef`, `contextWindow`,
  `listingSupported`, `policyRevision`, `canonicalId`); their argument names
  are unchanged. Connection MCP arguments remain `api_key` and `base_url`; do
  not rename them. The frozen reference below labels their MCP-to-REST input
  differences as renames, although this release retains those MCP arguments.
  Passwords are removed from `baseUrl` and from URL-valued
  `extras`. `connection_list` and `profile_list` accept `limit` and `offset`,
  and an empty list is `[]`. Catalog timestamps are RFC 3339 UTC strings.
- LunaRoute gateway failures reached through these tools are now REST's
  sanitized `UPSTREAM_ERROR` ("internal server error") instead of a guidance
  sentence such as "LunaRoute rejected the credential"; the safe classified diagnostics remain available only without credentials or a raw provider cause.

## 2. Errors carry the REST error code

A failing tool call is still an MCP tool error (`isError: true`), but its text
is now a JSON object with the stable REST error code:

Before:

```text
failed to get instance: instance not found
```

After:

```json
{"error":{"code":"NOT_FOUND","message":"instance not found"}}
```

- `code` is the same code REST returns for the equivalent request
  (`BAD_REQUEST`, `NOT_FOUND`, `FORBIDDEN`, `UNAUTHENTICATED`, `CONFLICT`,
  `NOT_INTERACTIVE_WAIT`, `UNAVAILABLE`, `UPSTREAM_ERROR`, `TURN_INTERRUPTED`,
  `INTERNAL_ERROR`, and the route-specific codes REST already uses). Branch on
  `code`; the `message` wording may differ from REST and may change.
- Server-side failures are reported as
  `{"error":{"code":"INTERNAL_ERROR","message":"internal server error"}}` (or
  their 5xx code with the same message). Provider and storage error detail is
  logged on the server, never returned.
- REST keeps its existing flat envelope `{"error":"…","code":"…"}`.

## 3. `interactive_send_message` returns the reply

`interactive_send_message` still waits for the turn to finish, but it now
returns the **completed turn result** captured for that exact turn — the same
JSON that `GET /api/v1/instances/{id}/interact/turns/{turnId}` returns and that
`arb interactive send` prints.

Before:

```json
{"status": "sent", "instanceId": "00000000-0000-0000-0000-000000000001"}
```

After:

```json
{
  "turnId": "00000000-0000-0000-0000-0000000000a1",
  "instanceId": "00000000-0000-0000-0000-000000000001",
  "nodeId": "interview",
  "status": "completed",
  "reply": "Thanks — which repository should I review?",
  "sessionCompleted": false,
  "createdAt": "2026-12-04T10:00:00Z",
  "completedAt": "2026-12-04T10:00:07Z"
}
```

- When the message ends the session, `sessionCompleted` is `true` and `output`
  carries the node's completion output.
- A turn that fails is a coded tool error (for example `UPSTREAM_ERROR` for a
  provider failure); an overlapping send to the same instance is `CONFLICT`; an
  instance that is not waiting on an interactive step is `NOT_INTERACTIVE_WAIT`;
  an instance you cannot see is `NOT_FOUND`.
- Do not reconstruct replies from `interactive_get_history`; history remains a
  separate read and now returns the REST shape
  `{"instanceId", "nodeId", "conversation"}`.

## 4. Settings use camelCase everywhere

`system_settings_get` and `system_settings_update` use `catalogUrl` and
`teamsWebhookUrl`, matching REST:

- `system_settings_update` **arguments** are renamed: `catalog_url` →
  `catalogUrl`, `teams_webhook_url` → `teamsWebhookUrl`. The old names are
  rejected with `BAD_REQUEST`. Omit an argument to keep the stored value; pass
  an empty `teamsWebhookUrl` to clear the webhook.
- Responses carry `catalogUrl`, `teamsWebhookUrl` (redacted) and
  `teamsConfigured`. On REST and MCP, credentials embedded in `catalogUrl` are redacted by the same shared projection. A redacted value cannot be sent back as a new catalog URL; omit the field to retain the configured URL.
- The `arb` command flags for these settings are unchanged; only the MCP
  argument names moved to camelCase.

## 5. Removed tools

`instance_subscribe`, `instance_unsubscribe`, `system_subscribe` and
`system_unsubscribe` are gone. They registered subscriptions whose events were
never delivered to any MCP client. Calling one now returns the MCP library's
standard unknown-tool error (JSON-RPC error, "tool '…' not found").

Use `arb instance watch` and `arb system watch` instead:

- `arb instance watch <instance-id>` — one JSON event per line until the run
  finishes (`--subtree` includes spawned children, `--timeout` bounds the wait;
  exit `0` completed, `7` failed or cancelled, `8` timed out). Stopping the watch
  does not affect the run.
- `arb system watch` — every event visible to you, one JSON line each, until
  interrupted.
- For a one-off status check, `instance_get` / `arb instance get <instance-id>`.

## 6. Per-tool reference

<!-- BEGIN GENERATED: compat-rules -->
<!-- Generated from adapter/apiparity/compat_rules.json and removed_tools.json by
     ARB_UPDATE_RELEASE_NOTES=1 go test ./adapter/apiparity -run TestReleaseNotesCoverCompatRules
     Do not edit by hand. -->

### Per-tool response changes

| Tool | Change | Old path | New shape | Note |
|---|---|---|---|---|
| all tools | changed envelope | `$` | — | tool errors: the plain-text MCP error becomes {"error":{"code":…,"message":…}} using the REST classifier's code |
| `connection_create` | renamed key | `$.connection.base_url` | `$.connection.baseUrl` | — |
| `connection_create` | REST name only | `args.api_key` | `args.apiKey` | MCP argument unchanged: keep api_key; REST spells it apiKey |
| `connection_create` | REST name only | `args.base_url` | `args.baseUrl` | MCP argument unchanged: keep base_url; REST spells it baseUrl |
| `connection_get` | changed value | `$.base_url` | — | — |
| `connection_get` | renamed key | `$.base_url` | `$.baseUrl` | — |
| `connection_list` | changed value | `$[].base_url` | — | — |
| `connection_list` | renamed key | `$[].base_url` | `$[].baseUrl` | — |
| `connection_models` | renamed key | `$.listing_supported` | `$.listingSupported` | — |
| `connection_models` | renamed key | `$.models[].context_tokens` | `$.models[].contextTokens` | — |
| `connection_models` | renamed key | `$.models[].output_tokens` | `$.models[].outputTokens` | — |
| `connection_models` | renamed key | `$.models[].request_settings` | `$.models[].requestSettings` | — |
| `connection_update` | renamed key | `$.connection.base_url` | `$.connection.baseUrl` | — |
| `connection_update` | REST name only | `args.api_key` | `args.apiKey` | MCP argument unchanged: keep api_key; REST spells it apiKey |
| `connection_update` | REST name only | `args.base_url` | `args.baseUrl` | MCP argument unchanged: keep base_url; REST spells it baseUrl |
| `instance_cancel` | removed key | `$.id` | — | — |
| `instance_get` | renamed key | `$.CompletedAt` | `$.completedAt` | — |
| `instance_get` | renamed key | `$.CreatedAt` | `$.createdAt` | — |
| `instance_get` | renamed key | `$.CurrentNodeID` | `$.currentNodeId` | — |
| `instance_get` | removed key | `$.Department` | — | — |
| `instance_get` | removed key | `$.FailedNodeID` | — | — |
| `instance_get` | removed key | `$.GroupRunID` | — | — |
| `instance_get` | removed key | `$.GroupTaskKey` | — | — |
| `instance_get` | removed key | `$.GroupTaskKind` | — | — |
| `instance_get` | renamed key | `$.ID` | `$.id` | — |
| `instance_get` | removed key | `$.ModelPinRouteConnections` | — | — |
| `instance_get` | removed key | `$.ModelPinRoutes` | — | — |
| `instance_get` | removed key | `$.ModelPins` | — | — |
| `instance_get` | removed key | `$.ModelPinsVersion` | — | — |
| `instance_get` | renamed key | `$.OriginalVariables` | `$.originalVariables` | — |
| `instance_get` | renamed key | `$.OwnerID` | `$.ownerId` | — |
| `instance_get` | removed key | `$.ParentInstanceID` | — | — |
| `instance_get` | removed key | `$.ParentNodeID` | — | — |
| `instance_get` | renamed key | `$.Priority` | `$.priority` | — |
| `instance_get` | renamed key | `$.QueuedAt` | `$.queuedAt` | — |
| `instance_get` | removed key | `$.ScheduleID` | — | — |
| `instance_get` | removed key | `$.SpawnDepth` | — | — |
| `instance_get` | removed key | `$.SpawnMode` | — | — |
| `instance_get` | renamed key | `$.State` | `$.state` | — |
| `instance_get` | removed key | `$.TriggerSource` | — | — |
| `instance_get` | renamed key | `$.UpdatedAt` | `$.updatedAt` | — |
| `instance_get` | renamed key | `$.Variables` | `$.variables` | — |
| `instance_get` | renamed key | `$.Visibility` | `$.visibility` | — |
| `instance_get` | removed key | `$.WaitingUntil` | — | — |
| `instance_get` | removed key | `$.WebhookReceivedAt` | — | — |
| `instance_get` | removed key | `$.WebhookSecretHash` | — | — |
| `instance_get` | removed key | `$.WebhookToken` | — | — |
| `instance_get` | removed key | `$.WorkflowID` | — | — |
| `instance_get` | renamed key | `$.WorkflowName` | `$.workflowName` | — |
| `instance_get` | renamed key | `$.WorkflowSnapshot` | `$.workflowSnapshot` | — |
| `instance_list` | removed key | `$[].Backend` | — | — |
| `instance_list` | removed key | `$[].ChildCount` | — | — |
| `instance_list` | removed key | `$[].Effort` | — | — |
| `instance_list` | removed key | `$[].FailedNodeID` | — | — |
| `instance_list` | renamed key | `$[].FriendlyStep` | `$[].friendlyStep` | — |
| `instance_list` | removed key | `$[].GitRef` | — | — |
| `instance_list` | removed key | `$[].Model` | — | — |
| `instance_list` | renamed key | `$[].NodeType` | `$[].nodeType` | — |
| `instance_list` | removed key | `$[].Provider` | — | — |
| `instance_list` | removed key | `$[].QueuePosition` | — | — |
| `instance_list` | renamed key | `$[].RetryCount` | `$[].retryCount` | — |
| `instance_list` | renamed key | `$[].RunName` | `$[].runName` | — |
| `instance_list` | removed key | `$[].Submitter` | — | — |
| `instance_pause` | removed key | `$.id` | — | — |
| `instance_rerun` | removed key | `$.newId` | — | — |
| `instance_rerun` | removed key | `$.status` | — | — |
| `instance_resume` | removed key | `$.id` | — | — |
| `instance_retry` | removed key | `$.id` | — | — |
| `instance_set_priority` | removed key | `$.id` | — | — |
| `instance_set_priority` | removed key | `$.priority` | — | — |
| `instance_set_priority` | changed value | `$.status` | — | — |
| `instance_trigger` | removed key | `$.id` | — | — |
| `instance_trigger` | removed key | `$.queued` | — | — |
| `interactive_end_session` | changed envelope | `$` | — | MCP returned the bare node output map; the canonical result is {"output": {...}} |
| `interactive_get_history` | removed key | `$.messages` | — | — |
| `interactive_get_history` | removed key | `$.nonce` | — | — |
| `interactive_get_history` | removed key | `$.sessionId` | — | — |
| `interactive_send_message` | changed envelope | `$` | — | MCP replied {"status":"sent","instanceId":…}; the canonical result is the accepted turn's InteractiveTurnResult |
| `model_catalog_list` | changed value | `$.entries` | — | — |
| `model_catalog_list` | changed value | `$.reports[].changes` | — | — |
| `model_catalog_list` | renamed key | `$.reports[].path_status` | `$.reports[].pathStatus` | — |
| `model_catalog_list` | renamed key | `$.reports[].publication_pending` | `$.reports[].publicationPending` | — |
| `model_catalog_list` | renamed key | `$.reports[].slice_status` | `$.reports[].sliceStatus` | — |
| `model_catalog_list` | changed value | `$.unmatched_targets` | — | — |
| `model_catalog_list` | renamed key | `$.unmatched_targets` | `$.unmatchedTargets` | — |
| `model_catalog_refresh` | changed value | `$.changes` | — | — |
| `model_catalog_refresh` | renamed key | `$.path_status` | `$.pathStatus` | — |
| `model_catalog_refresh` | renamed key | `$.publication_pending` | `$.publicationPending` | — |
| `model_catalog_refresh` | renamed key | `$.slice_status` | `$.sliceStatus` | — |
| `model_identity_policy_get` | renamed key | `$.rules[].version_groups` | `$.rules[].versionGroups` | — |
| `model_identity_policy_update` | renamed key | `$.rules[].version_groups` | `$.rules[].versionGroups` | — |
| `model_identity_policy_update` | REST name only | `args.expected_revision` | `args.expectedRevision` | MCP argument unchanged: keep expected_revision; REST spells it expectedRevision |
| `model_identity_policy_update` | REST name only | `args.rules[].version_groups` | `args.rules[].versionGroups` | MCP argument unchanged: keep version_groups; REST spells it versionGroups |
| `notification_dismiss` | removed key | `$.id` | — | — |
| `notification_list` | changed envelope | `$` | — | — |
| `notification_mark_read` | changed value | `$.status` | — | — |
| `notification_unread_count` | removed key | `$.unreadCount` | — | — |
| `profile_create` | renamed key | `$.effective.context_window` | `$.effective.contextWindow` | — |
| `profile_create` | renamed key | `$.profile.connection_ref` | `$.profile.connectionRef` | — |
| `profile_create` | renamed key | `$.profile.context_window` | `$.profile.contextWindow` | — |
| `profile_create` | renamed key | `$.profile.selection_mode` | `$.profile.selectionMode` | — |
| `profile_create` | REST name only | `args.connection_ref` | `args.connectionRef` | MCP argument unchanged: keep connection_ref; REST spells it connectionRef |
| `profile_get` | renamed key | `$.connection_ref` | `$.connectionRef` | — |
| `profile_get` | renamed key | `$.context_window` | `$.contextWindow` | — |
| `profile_get` | renamed key | `$.selection_mode` | `$.selectionMode` | — |
| `profile_list` | renamed key | `$[].connection_ref` | `$[].connectionRef` | — |
| `profile_list` | renamed key | `$[].context_window` | `$[].contextWindow` | — |
| `profile_list` | renamed key | `$[].selection_mode` | `$[].selectionMode` | — |
| `profile_update` | renamed key | `$.effective.context_window` | `$.effective.contextWindow` | — |
| `profile_update` | renamed key | `$.profile.connection_ref` | `$.profile.connectionRef` | — |
| `profile_update` | renamed key | `$.profile.context_window` | `$.profile.contextWindow` | — |
| `profile_update` | renamed key | `$.profile.selection_mode` | `$.profile.selectionMode` | — |
| `profile_update` | REST name only | `args.connection_ref` | `args.connectionRef` | MCP argument unchanged: keep connection_ref; REST spells it connectionRef |
| `provider_capabilities` | renamed key | `$.claude-cli.context_tiers` | `$.claude-cli.contextTiers` | — |
| `provider_capabilities` | renamed key | `$.claude-cli.effort_levels` | `$.claude-cli.effortLevels` | — |
| `provider_capabilities` | renamed key | `$.claude-code.context_tiers` | `$.claude-code.contextTiers` | — |
| `provider_capabilities` | renamed key | `$.claude-code.effort_levels` | `$.claude-code.effortLevels` | — |
| `provider_capabilities` | renamed key | `$.claude-code.model_overrides` | `$.claude-code.modelOverrides` | — |
| `provider_capabilities` | renamed key | `$.claude-code.model_overrides.sonnet-4.6.effort_floor` | `$.claude-code.model_overrides.sonnet-4.6.effortFloor` | — |
| `provider_capabilities` | renamed key | `$.claude-code.model_overrides.sonnet-4.6.effort_levels` | `$.claude-code.model_overrides.sonnet-4.6.effortLevels` | — |
| `provider_capabilities` | renamed key | `$.codex.context_tiers` | `$.codex.contextTiers` | — |
| `provider_capabilities` | renamed key | `$.codex.effort_levels` | `$.codex.effortLevels` | — |
| `provider_capabilities` | renamed key | `$.opencode.context_tiers` | `$.opencode.contextTiers` | — |
| `provider_capabilities` | renamed key | `$.opencode.effort_levels` | `$.opencode.effortLevels` | — |
| `provider_capabilities` | renamed key | `$.pi.context_tiers` | `$.pi.contextTiers` | — |
| `provider_capabilities` | renamed key | `$.pi.effort_levels` | `$.pi.effortLevels` | — |
| `system_settings_update` | renamed key | `args.catalog_url` | `args.catalogUrl` | — |
| `system_settings_update` | renamed key | `args.teams_webhook_url` | `args.teamsWebhookUrl` | — |
| `system_update_queue_config` | removed key | `$.status` | — | — |
| `system_update_teams_config` | removed key | `$.status` | — | — |
| `trace_get` | renamed key | `$[].Attempt` | `$[].attempt` | — |
| `trace_get` | renamed key | `$[].CompletedAt` | `$[].completedAt` | — |
| `trace_get` | removed key | `$[].Error` | — | — |
| `trace_get` | renamed key | `$[].ID` | `$[].id` | — |
| `trace_get` | renamed key | `$[].InstanceID` | `$[].instanceId` | — |
| `trace_get` | removed key | `$[].LLMConversation` | — | — |
| `trace_get` | removed key | `$[].LLMModel` | — | — |
| `trace_get` | removed key | `$[].LLMTokensIn` | — | — |
| `trace_get` | removed key | `$[].LLMTokensOut` | — | — |
| `trace_get` | renamed key | `$[].NodeID` | `$[].nodeId` | — |
| `trace_get` | renamed key | `$[].Output` | `$[].output` | — |
| `trace_get` | renamed key | `$[].ResolvedInputs` | `$[].resolvedInputs` | — |
| `trace_get` | removed key | `$[].ScriptExitCode` | — | — |
| `trace_get` | removed key | `$[].ScriptStderr` | — | — |
| `trace_get` | removed key | `$[].ScriptStdout` | — | — |
| `trace_get` | renamed key | `$[].StartedAt` | `$[].startedAt` | — |
| `trace_get` | renamed key | `$[].Status` | `$[].status` | — |
| `trace_get_node` | renamed key | `$.Attempt` | `$.attempt` | — |
| `trace_get_node` | renamed key | `$.CompletedAt` | `$.completedAt` | — |
| `trace_get_node` | removed key | `$.Error` | — | — |
| `trace_get_node` | renamed key | `$.ID` | `$.id` | — |
| `trace_get_node` | renamed key | `$.InstanceID` | `$.instanceId` | — |
| `trace_get_node` | removed key | `$.LLMConversation` | — | — |
| `trace_get_node` | removed key | `$.LLMModel` | — | — |
| `trace_get_node` | removed key | `$.LLMTokensIn` | — | — |
| `trace_get_node` | removed key | `$.LLMTokensOut` | — | — |
| `trace_get_node` | renamed key | `$.NodeID` | `$.nodeId` | — |
| `trace_get_node` | removed key | `$.Output` | — | — |
| `trace_get_node` | renamed key | `$.ResolvedInputs` | `$.resolvedInputs` | — |
| `trace_get_node` | removed key | `$.ScriptExitCode` | — | — |
| `trace_get_node` | removed key | `$.ScriptStderr` | — | — |
| `trace_get_node` | removed key | `$.ScriptStdout` | — | — |
| `trace_get_node` | renamed key | `$.StartedAt` | `$.startedAt` | — |
| `trace_get_node` | renamed key | `$.Status` | `$.status` | — |
| `trace_interventions` | renamed key | `$[].Action` | `$[].action` | — |
| `trace_interventions` | renamed key | `$[].ActorUserID` | `$[].actorUserId` | — |
| `trace_interventions` | renamed key | `$[].CreatedAt` | `$[].createdAt` | — |
| `trace_interventions` | removed key | `$[].Detail` | — | — |
| `trace_interventions` | renamed key | `$[].ID` | `$[].id` | — |
| `trace_interventions` | renamed key | `$[].InstanceID` | `$[].instanceId` | — |
| `user_set_role` | removed key | `$.id` | — | — |
| `user_set_role` | removed key | `$.role` | — | — |
| `variables_history` | renamed key | `$[].CapturedAt` | `$[].capturedAt` | — |
| `variables_history` | renamed key | `$[].ID` | `$[].id` | — |
| `variables_history` | renamed key | `$[].InstanceID` | `$[].instanceId` | — |
| `variables_history` | renamed key | `$[].NodeID` | `$[].nodeId` | — |
| `variables_history` | renamed key | `$[].Variables` | `$[].variables` | — |
| `workflow_audit` | renamed key | `$[].Action` | `$[].action` | — |
| `workflow_audit` | renamed key | `$[].ActorID` | `$[].actorId` | — |
| `workflow_audit` | changed value | `$[].Detail` | — | detail was a JSON-encoded string; it is now the JSON value |
| `workflow_audit` | renamed key | `$[].Detail` | `$[].detail` | — |
| `workflow_audit` | renamed key | `$[].ID` | `$[].id` | — |
| `workflow_audit` | renamed key | `$[].OccurredAt` | `$[].occurredAt` | — |
| `workflow_audit` | renamed key | `$[].Target` | `$[].target` | — |
| `workflow_create` | removed key | `$.status` | — | — |
| `workflow_read_file` | changed envelope | `$` | — | MCP returned raw text; the canonical result is a JSON document |
| `workflow_update` | removed key | `$.status` | — | — |
| `workflow_write_file` | removed key | `$.name` | — | — |
| `workflow_write_file` | removed key | `$.path` | — | — |
| `workflow_write_file` | removed key | `$.scope` | — | — |

### Removed tools

| Tool | Use instead |
|---|---|
| `instance_subscribe` | `arb instance watch <instance-id>` (add `--subtree` for spawned children) |
| `instance_unsubscribe` | stop `arb instance watch` (Ctrl-C); the run continues on the server |
| `system_subscribe` | `arb system watch` |
| `system_unsubscribe` | stop `arb system watch` (Ctrl-C) |

<!-- END GENERATED: compat-rules -->

## 7. Added later: workspace expiry

These are additions from a later release. Nothing above is renamed or removed.
They apply to REST and MCP alike. See
[Workspace expiry](../install/README.md#workspace-expiry).

- `instance_get` (`GET /api/v1/instances/{id}`) has an optional
  `workspaceExpiredAt`, an RFC 3339 time. It is present once the run's
  workspace has expired. List rows do not carry it.
- Notifications have an optional `message`, omitted when empty. Only the new
  `workspaces_expiring` type sets it. That notification belongs to no run: its
  `instanceId` is the all-zero UUID and its `workflowName` is
  `Workspace cleanup`.
- `instance_retry` on an expired failed run fails with code `WORKSPACE_EXPIRED`
  (REST status 409) and changes nothing. Use `instance_rerun`. An expired
  cancelled or completed run gets the usual error for a run that is not failed.
