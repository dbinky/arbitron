package arbcli

// adminCommands returns the command-table entries for connections, profiles,
// provider capabilities, the model catalog, the identity policy, system
// settings/config/queue/Teams, notifications, users and schedules. Secrets
// (api_key, catalog/webhook URLs) are SourceSecret: a file, stdin or the
// environment, never a value flag. Token tools have no entry: spec non-goal (DEP-TOKEN-POLICY).
func adminCommands() []Command {
	return []Command{
		{
			Path:  []string{"connection", "list"},
			Tool:  "connection_list",
			Short: "List connections (metadata only; keys are never returned)",
			Args: []Arg{
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"connection", "get"},
			Tool:  "connection_get",
			Short: "Get one connection's metadata (never its key)",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Connection name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:       []string{"connection", "create"},
			Tool:       "connection_create",
			Short:      "Create a connection; the API key comes from --api-key-file or ARB_API_KEY and is never echoed",
			QuietField: "connection.name",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Unique connection name (referenced by profiles)", Source: SourcePositional, Dest: DestBody, DestName: "name"},
				{Name: "provider", Type: "string", Required: true, Description: "Provider id (azure-openai, azure-foundry, openrouter, litellm, lunaroute, ...)", Source: SourceFlag, Flag: "provider", Dest: DestBody, DestName: "provider"},
				{Name: "base_url", Type: "string", Required: true, Description: "Endpoint base URL (lunaroute: empty or https://gw.lunaroute.com)", Source: SourceURL, Flag: "base-url", Dest: DestBody, DestName: "baseUrl"},
				{Name: "api_key", Type: "string", Required: true, Description: "API key: --api-key-file <path>, --api-key-file - (stdin), or ARB_API_KEY; the file wins; sealed at rest, never echoed", Source: SourceSecret, Flag: "api-key-file", EnvVar: "ARB_API_KEY", Dest: DestBody, DestName: "apiKey"},
				{Name: "extras", Type: "object", Description: "Provider extras JSON object document (e.g. {\"api-version\":\"...\"}); may carry credentials, so it is read from --file <path> or --file -", Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: "extras"},
			},
		},
		{
			Path:  []string{"connection", "update"},
			Tool:  "connection_update",
			Short: "Update a connection; omitting every key source keeps the stored key",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Connection name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "provider", Type: "string", Required: true, Description: "Provider id", Source: SourceFlag, Flag: "provider", Dest: DestBody, DestName: "provider"},
				{Name: "base_url", Type: "string", Required: true, Description: "Endpoint base URL", Source: SourceURL, Flag: "base-url", Dest: DestBody, DestName: "baseUrl"},
				{Name: "api_key", Type: "string", Description: "Optional new API key: --api-key-file <path>, --api-key-file -, or ARB_API_KEY (when set, it replaces the stored key); never echoed", Source: SourceSecret, Flag: "api-key-file", EnvVar: "ARB_API_KEY", Dest: DestBody, DestName: "apiKey"},
				{Name: "extras", Type: "object", Description: "Provider extras JSON object document: --file <path> or --file -", Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: "extras"},
			},
		},
		{
			Path:  []string{"connection", "delete"},
			Tool:  "connection_delete",
			Short: "Delete a connection",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Connection name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:  []string{"connection", "models"},
			Tool:  "connection_models",
			Short: "List the models a connection offers, with vendor family and capability facts",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Connection name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "limit", Type: "number", Description: "Maximum rows (positive; one window)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip (non-negative)", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"profile", "list"},
			Tool:  "profile_list",
			Short: "List model profiles",
			Args: []Arg{
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"profile", "get"},
			Tool:  "profile_get",
			Short: "Get one model profile and its effective settings",
			Args: []Arg{
				{Name: "alias", Type: "string", Required: true, Description: "Profile alias", Source: SourcePositional, Dest: DestPath, DestName: "alias"},
			},
		},
		{
			Path:       []string{"profile", "create"},
			Tool:       "profile_create",
			Short:      "Create a model profile",
			QuietField: "profile.alias",
			Args: []Arg{
				{Name: "alias", Type: "string", Required: true, Description: "Unique profile alias referenced by workflow nodes", Source: SourcePositional, Dest: DestBody, DestName: "alias"},
				{Name: "kind", Type: "string", Required: true, Description: "chat or agent", Source: SourceFlag, Flag: "kind", Dest: DestBody, DestName: "kind"},
				{Name: "selection_mode", Type: "string", Description: "pinned (default) keeps the given model; following tracks the newest eligible model for --follow-target", Source: SourceFlag, Flag: "selection-mode", Dest: DestBody, DestName: "selectionMode"},
				{Name: "follow_target", Type: "object", Description: `JSON object {"provider","tier"} of catalog slugs; required for following, forbidden for pinned`, Source: SourceFlag, Flag: "follow-target", Dest: DestBody, DestName: "followTarget"},
				{Name: "connection_ref", Type: "string", Description: "Connection name supplying endpoint and key; empty = claude-cli no-key subscription", Source: SourceFlag, Flag: "connection-ref", Dest: DestBody, DestName: "connectionRef"},
				{Name: "model", Type: "string", Description: "Model id / Azure deployment / provider-model", Source: SourceFlag, Flag: "model", Dest: DestBody, DestName: "model"},
				{Name: "backend", Type: "string", Description: "Agent backend (claude-code | codex | opencode | pi); empty inherits", Source: SourceFlag, Flag: "backend", Dest: DestBody, DestName: "backend"},
				{Name: "allowed_tools", Type: "array", Description: `Per-profile tool allowlist as a JSON array, e.g. '["Read","Grep"]' (agent kind)`, Source: SourceFlag, Flag: "allowed-tools", Dest: DestBody, DestName: "allowedTools"},
				{Name: "context_window", Type: "string", Description: "Context tier: default | 200k | 1m", Source: SourceFlag, Flag: "context-window", Dest: DestBody, DestName: "contextWindow"},
				{Name: "effort", Type: "string", Description: "Reasoning effort: default | none | low | medium | high | xhigh | max", Source: SourceFlag, Flag: "effort", Dest: DestBody, DestName: "effort"},
			},
		},
		{
			Path:  []string{"profile", "update"},
			Tool:  "profile_update",
			Short: "Update a model profile; omitted flags keep their stored values",
			Args: []Arg{
				{Name: "alias", Type: "string", Required: true, Description: "Profile alias to update", Source: SourcePositional, Dest: DestPath, DestName: "alias"},
				{Name: "kind", Type: "string", Description: "chat or agent; omit to keep the stored kind", Source: SourceFlag, Flag: "kind", Dest: DestBody, DestName: "kind"},
				{Name: "selection_mode", Type: "string", Description: "Omit to keep; pinned or following", Source: SourceFlag, Flag: "selection-mode", Dest: DestBody, DestName: "selectionMode"},
				{Name: "follow_target", Type: "object", Description: `JSON object {"provider","tier"}; omit to keep`, Source: SourceFlag, Flag: "follow-target", Dest: DestBody, DestName: "followTarget"},
				{Name: "revision", Type: "number", Description: "Expected revision from profile get; the edit is rejected if the stored profile changed since", Source: SourceFlag, Flag: "revision", Dest: DestBody, DestName: "revision"},
				{Name: "connection_ref", Type: "string", Description: "Connection name; empty = claude-cli no-key subscription", Source: SourceFlag, Flag: "connection-ref", Dest: DestBody, DestName: "connectionRef"},
				{Name: "model", Type: "string", Description: "Model id / Azure deployment / provider-model", Source: SourceFlag, Flag: "model", Dest: DestBody, DestName: "model"},
				{Name: "backend", Type: "string", Description: "Agent backend (claude-code | codex | opencode | pi); empty inherits", Source: SourceFlag, Flag: "backend", Dest: DestBody, DestName: "backend"},
				{Name: "allowed_tools", Type: "array", Description: "Per-profile tool allowlist as a JSON array (agent kind)", Source: SourceFlag, Flag: "allowed-tools", Dest: DestBody, DestName: "allowedTools"},
				{Name: "context_window", Type: "string", Description: "Context tier: default | 200k | 1m", Source: SourceFlag, Flag: "context-window", Dest: DestBody, DestName: "contextWindow"},
				{Name: "effort", Type: "string", Description: "Reasoning effort: default | none | low | medium | high | xhigh | max", Source: SourceFlag, Flag: "effort", Dest: DestBody, DestName: "effort"},
			},
		},
		{
			Path:  []string{"profile", "delete"},
			Tool:  "profile_delete",
			Short: "Delete a model profile",
			Args: []Arg{
				{Name: "alias", Type: "string", Required: true, Description: "Profile alias", Source: SourcePositional, Dest: DestPath, DestName: "alias"},
			},
		},
		{
			Path:  []string{"provider", "capabilities"},
			Tool:  "provider_capabilities",
			Short: "Show the provider capability rules (backends, context tiers, efforts)",
		},
		{
			Path:  []string{"model-catalog", "list"},
			Tool:  "model_catalog_list",
			Short: "List stored catalog models with per-path usability and recent refresh reports (admin only)",
			Args: []Arg{
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"model-catalog", "refresh"},
			Tool:  "model_catalog_refresh",
			Short: "Run a catalog refresh now and return its report (admin only)",
		},
		{
			Path:  []string{"model-identity-policy", "get"},
			Tool:  "model_identity_policy_get",
			Short: "Get the model identity pattern policy and its revision (admin only)",
		},
		{
			Path:  []string{"model-identity-policy", "update"},
			Tool:  "model_identity_policy_update",
			Short: "Replace the whole identity policy from a rules document when --expected-revision is current (admin only)",
			Args: []Arg{
				{Name: "expected_revision", Type: "number", Required: true, Description: "Revision returned by the last get; a stale value conflicts", Source: SourceFlag, Flag: "expected-revision", Dest: DestBody, DestName: "expectedRevision"},
				{Name: "rules", Type: "array", Required: true, Description: `Complete rule list JSON array [{"providers":[...],"tier":"...","pattern":"...","versionGroups":[...]}]: --file <path> or --file -`, Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: "rules"},
			},
		},
		{
			Path:  []string{"system", "settings", "get"},
			Tool:  "system_settings_get",
			Short: "Get persisted model catalog and announcement settings (admin only)",
		},
		{
			Path:  []string{"system", "settings", "update"},
			Tool:  "system_settings_update",
			Short: "Update the catalog URL and announcement webhook from secret files (admin only); omitted sources are retained, an empty file clears",
			Args: []Arg{
				{Name: "catalog_url", Type: "string", Description: "Absolute HTTPS catalog URL: --catalog-url-file <path> or - (stdin); omit to retain", Source: SourceSecret, Flag: "catalog-url-file", Dest: DestBody, DestName: "catalogUrl"},
				{Name: "teams_webhook_url", Type: "string", Description: "Announcement webhook URL: --teams-webhook-url-file <path> or - (stdin); omit to retain, empty file to clear", Source: SourceSecret, Flag: "teams-webhook-url-file", Dest: DestBody, DestName: "teamsWebhookUrl"},
			},
		},
		{
			Path:  []string{"system", "config"},
			Tool:  "system_config",
			Short: "Get the current system configuration and queue status",
		},
		{
			Path:  []string{"system", "update-queue-config"},
			Tool:  "system_update_queue_config",
			Short: "Update the queue concurrency caps (admin only)",
			Args: []Arg{
				{Name: "globalCap", Type: TypeInteger, Required: true, Description: "Global concurrency cap, an integer (0 = unlimited)", Source: SourceFlag, Flag: "global-cap", Dest: DestBody, DestName: "globalCap"},
				{Name: "perUserCap", Type: TypeInteger, Required: true, Description: "Per-user concurrency cap, an integer (0 = unlimited)", Source: SourceFlag, Flag: "per-user-cap", Dest: DestBody, DestName: "perUserCap"},
			},
		},
		{
			Path:  []string{"system", "update-teams-config"},
			Tool:  "system_update_teams_config",
			Short: "Update the Teams notification webhook (from a secret file) and enable toggle (admin only)",
			Args: []Arg{
				{Name: "webhookUrl", Type: "string", Description: "Teams Workflows webhook URL: --webhook-url-file <path> or - (stdin); omit to leave unchanged, empty file clears", Source: SourceSecret, Flag: "webhook-url-file", Dest: DestBody, DestName: "webhookUrl"},
				{Name: "enabled", Type: "boolean", Description: "Enable/disable Teams forwarding (--enabled or --enabled=false; omit to leave unchanged)", Source: SourceFlag, Flag: "enabled", Dest: DestBody, DestName: "enabled"},
			},
		},
		{
			Path:  []string{"notification", "list"},
			Tool:  "notification_list",
			Short: "List notifications with an optional dismissed filter",
			Args: []Arg{
				{Name: "dismissed", Type: "boolean", Description: "Filter by dismissed state (--dismissed or --dismissed=false)", Source: SourceFlag, Flag: "dismissed", Dest: DestQuery, DestName: "dismissed"},
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"notification", "unread-count"},
			Tool:  "notification_unread_count",
			Short: "Get the count of unread notifications",
		},
		{
			Path:  []string{"notification", "mark-read"},
			Tool:  "notification_mark_read",
			Short: "Mark all notifications as read",
		},
		{
			Path:  []string{"notification", "dismiss"},
			Tool:  "notification_dismiss",
			Short: "Dismiss a notification by id",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Notification UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:  []string{"user", "list"},
			Tool:  "user_list",
			Short: "List users (admin only)",
			Args: []Arg{
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"user", "set-role"},
			Tool:  "user_set_role",
			Short: "Set a user's role (admin only)",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Target user id", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "role", Type: "string", Required: true, Description: "user or admin", Source: SourceFlag, Flag: "role", Dest: DestBody, DestName: "role"},
			},
		},
		{
			Path:  []string{"schedule", "list"},
			Tool:  "schedule_list",
			Short: "List schedules",
			Args: []Arg{
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"schedule", "get"},
			Tool:  "schedule_get",
			Short: "Get one schedule",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Schedule UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:       []string{"schedule", "create"},
			Tool:       "schedule_create",
			Short:      "Create a cron schedule for a workflow; --quiet prints only the schedule id",
			QuietField: "id",
			Args: []Arg{
				{Name: "workflowName", Type: "string", Required: true, Description: "Name of the workflow to schedule", Source: SourcePositional, Dest: DestBody, DestName: "workflowName"},
				{Name: "cronExpr", Type: "string", Required: true, Description: "Standard 5-field cron expression", Source: SourceFlag, Flag: "cron-expr", Dest: DestBody, DestName: "cronExpr"},
				{Name: "timezone", Type: "string", Description: "IANA timezone (default UTC)", Source: SourceFlag, Flag: "timezone", Dest: DestBody, DestName: "timezone"},
				{Name: "department", Type: "string", Description: "Stamp runs under one of your departments", Source: SourceFlag, Flag: "department", Dest: DestBody, DestName: "department"},
				{Name: "variables", Type: TypeObject, Description: "Inputs passed at fire time: --input key=value (string, repeatable, wins per key) and --inputs-json <json>|@file|- (typed)", Source: SourceInputs, Dest: DestBody, DestName: "variables", Conversion: ConvJSONString},
				{Name: "enabled", Type: "boolean", Description: "Whether the schedule is active (default true; --enabled=false to create it disabled)", Source: SourceFlag, Flag: "enabled", Dest: DestBody, DestName: "enabled"},
			},
		},
		{
			Path:  []string{"schedule", "update"},
			Tool:  "schedule_update",
			Short: "Update a schedule; omitted flags are unchanged",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Schedule UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "workflowName", Type: "string", Description: "New workflow name (re-checked against your trigger permission)", Source: SourceFlag, Flag: "workflow-name", Dest: DestBody, DestName: "workflowName"},
				{Name: "cronExpr", Type: "string", Description: "New cron expression", Source: SourceFlag, Flag: "cron-expr", Dest: DestBody, DestName: "cronExpr"},
				{Name: "timezone", Type: "string", Description: "New IANA timezone", Source: SourceFlag, Flag: "timezone", Dest: DestBody, DestName: "timezone"},
				{Name: "department", Type: "string", Description: "New department override", Source: SourceFlag, Flag: "department", Dest: DestBody, DestName: "department"},
				{Name: "variables", Type: TypeObject, Description: "Replacement inputs: --input key=value (string, repeatable, wins per key) and --inputs-json <json>|@file|- (typed)", Source: SourceInputs, Dest: DestBody, DestName: "variables", Conversion: ConvJSONString},
				{Name: "enabled", Type: "boolean", Description: "Enable/disable the schedule (--enabled or --enabled=false)", Source: SourceFlag, Flag: "enabled", Dest: DestBody, DestName: "enabled"},
			},
		},
		{
			Path:  []string{"schedule", "delete"},
			Tool:  "schedule_delete",
			Short: "Delete a schedule",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Schedule UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:                 []string{"schedule", "run-now"},
			Tool:                 "schedule_run_now",
			QuietField:           "instanceId",
			QuietAbsentWhenFalse: "fired",
			Short:                "Fire a schedule now; coalesces against an active run unless --force",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Schedule UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "force", Type: "boolean", Description: "Fire even when a prior run of this schedule's workflow is still active", Source: SourceFlag, Flag: "force", Dest: DestBody, DestName: "force"},
			},
		},
	}
}
