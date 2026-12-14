package main

import (
	"strings"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// These paths are authored from the retained serializers and REST projections,
// never inferred from captures. Generated values are deliberately NOT allowed
// differences: the producer-backed aliases must account for them instead.
func parityDifferenceExpectations(tool, label string, status int) []parityExpectedDifference {
	var out []parityExpectedDifference
	add := func(rule apiparity.CompatRule, source string) {
		out = append(out, parityExpectedDifference{Rule: rule, Source: source})
	}
	source := ""
	switch strings.Split(tool, "_")[0] {
	case "connection":
		source = "adapter/mcp/tools_connection.go serializes provider.Connection; adapter/apimap/connection.go:Connection,Connections and adapter/http/connection_handler.go"
	case "instance":
		source = "adapter/mcp/tools_instance.go serializes domain/instance/instance.go; adapter/apimap/instance.go and adapter/http/instance_handler.go control acknowledgements"
	case "trace", "variables":
		source = "adapter/mcp/tools_trace.go serializes domain/instance/instance.go; adapter/apimap/instance.go:NodeExecution,VariableSnapshot"
	case "interactive":
		source = "adapter/mcp/tools_interactive.go:interactiveGetHistoryHandler; adapter/apimap/interactive.go:InteractiveHistory"
	case "profile":
		source = "adapter/mcp/tools_profile.go:profileMetaOf,effectiveBodyOf,profileCreateWriteHandler; adapter/apimap/profile.go:Profile,ProfileMutation"
	case "notification":
		source = "adapter/mcp/tools_system.go notification handlers; adapter/apimap/notification.go and adapter/http/notification_handler.go acknowledgements"
	case "system":
		source = "adapter/mcp/tools_system.go system handlers; adapter/apimap/system.go and adapter/http/server.go:SystemHandler"
	case "user":
		source = "adapter/mcp/tools_user.go:userSetRoleHandler; adapter/apimap/identity.go and adapter/http/user_handler.go:SetRole"
	case "workflow":
		source = "adapter/mcp/tools_workflow.go:workflowCreateHandler,workflowUpdateHandler; adapter/apimap/workflow.go and adapter/http/workflow_handler.go:Create,Update"
	}
	renamed := func(prefix, pairs string) {
		for _, pair := range strings.Fields(pairs) {
			parts := strings.Split(pair, ":")
			add(apiparity.CompatRule{Tool: tool, Kind: apiparity.KindRenamedKey, Path: prefix + parts[0], Replacement: prefix + parts[1]}, source)
		}
	}
	removed := func(prefix, fields string) {
		for _, field := range strings.Fields(fields) {
			add(apiparity.CompatRule{Tool: tool, Kind: apiparity.KindRemovedKey, Path: prefix + field}, source)
		}
	}
	changed := func(path string) {
		add(apiparity.CompatRule{Tool: tool, Kind: apiparity.KindChangedValue, Path: path}, source)
	}
	if status >= 400 {
		add(requiredCompatRules[0], "adapter/mcp/tools_instance.go and other tool handlers use gomcp.NewToolResultError; adapter/http/errors.go:WriteError and adapter/http/api_errors.go:writeClassifiedError")
		return out
	}
	if label == "legacy-raw" || label == "legacy-json" || label == "legacy-no-content" {
		return out
	}
	switch tool {
	case "connection_create", "connection_update":
		renamed("$.connection.", "base_url:baseUrl")
		renamed("args.", "api_key:apiKey base_url:baseUrl")
	case "connection_get", "connection_list":
		prefix := "$."
		if tool == "connection_list" {
			prefix = "$[]."
		}
		renamed(prefix, "base_url:baseUrl")
		if label == "redacted-credentials" || label == "defaults" {
			changed(prefix + "base_url")
		}
	case "connection_models":
		source = "adapter/mcp/tools_connection_models.go:connectionModelsHandler serializes provider.DiscoveryView; adapter/apimap/connection.go:DiscoveryView"
		renamed("$.", "listing_supported:listingSupported")
		renamed("$.models[].", "context_tokens:contextTokens output_tokens:outputTokens request_settings:requestSettings")
	case "instance_get":
		renamed("$.", "CompletedAt:completedAt CreatedAt:createdAt CurrentNodeID:currentNodeId ID:id OriginalVariables:originalVariables OwnerID:ownerId Priority:priority QueuedAt:queuedAt State:state UpdatedAt:updatedAt Variables:variables Visibility:visibility WorkflowName:workflowName WorkflowSnapshot:workflowSnapshot")
		removed("$.", "Department FailedNodeID GroupRunID GroupTaskKey GroupTaskKind ModelPinRouteConnections ModelPinRoutes ModelPins ModelPinsVersion ParentInstanceID ParentNodeID ScheduleID SpawnDepth SpawnMode TriggerSource WaitingUntil WebhookReceivedAt WebhookSecretHash WebhookToken WorkflowID")
	case "instance_list":
		renamed("$[].", "RunName:runName FriendlyStep:friendlyStep RetryCount:retryCount NodeType:nodeType")
		removed("$[].", "Submitter FriendlyStep Model Effort Backend Provider NodeType GitRef QueuePosition FailedNodeID ChildCount")
	case "instance_trigger":
		removed("$.", "id queued")
	case "instance_pause", "instance_resume", "instance_cancel", "instance_retry":
		removed("$.", "id")
	case "instance_rerun":
		removed("$.", "newId status")
	case "instance_set_priority":
		removed("$.", "id priority")
		changed("$.status")
	case "trace_get", "trace_get_node":
		prefix := "$[]."
		if tool == "trace_get_node" {
			prefix = "$."
		}
		renamed(prefix, "Attempt:attempt CompletedAt:completedAt ID:id InstanceID:instanceId NodeID:nodeId ResolvedInputs:resolvedInputs StartedAt:startedAt Status:status Output:output")
		removed(prefix, "Error LLMConversation LLMModel LLMTokensIn LLMTokensOut Output ResolvedInputs ScriptExitCode ScriptStderr ScriptStdout CompletedAt")
	case "variables_history":
		renamed("$[].", "CapturedAt:capturedAt ID:id InstanceID:instanceId NodeID:nodeId Variables:variables")
	case "trace_interventions":
		source = "adapter/mcp/tools_trace.go:traceInterventionsHandler serializes domain/instance/intervention.go:Intervention; adapter/apimap/instance.go:Interventions"
		renamed("$[].", "Action:action ActorUserID:actorUserId CreatedAt:createdAt ID:id InstanceID:instanceId")
		removed("$[].", "Detail")
	case "interactive_get_history":
		removed("$.", "messages nonce sessionId")
	case "interactive_send_message":
		add(requiredCompatRules[2], "adapter/mcp/tools_interactive.go:interactiveSendMessageHandler; adapter/apimap/interactive.go:InteractiveTurnResult")
	case "model_catalog_list", "model_catalog_refresh":
		source = "adapter/mcp/tools_model_catalog.go serializes domain/modelcatalog.PublicCatalogView/PublicRefreshReport; adapter/apimap/catalog.go:CatalogView,RefreshReport allocate collections"
		prefix := "$."
		if tool == "model_catalog_list" {
			prefix = "$.reports[]."
			renamed("$.", "unmatched_targets:unmatchedTargets")
			changed("$.entries")
			changed("$.unmatched_targets")
		}
		renamed(prefix, "path_status:pathStatus publication_pending:publicationPending slice_status:sliceStatus")
		changed(prefix + "changes")
	case "model_identity_policy_get", "model_identity_policy_update":
		source = "adapter/mcp/tools_model_identity_policy.go serializes domain/modelidentity.IdentityPolicy; adapter/apimap/identity_policy.go:IdentityPolicy"
		renamed("$.rules[].", "version_groups:versionGroups")
		if tool == "model_identity_policy_update" {
			renamed("args.", "expected_revision:expectedRevision")
			renamed("args.rules[].", "version_groups:versionGroups")
		}
	case "profile_get", "profile_list", "profile_create", "profile_update":
		prefix := "$."
		if tool == "profile_list" {
			prefix = "$[]."
		}
		if tool == "profile_create" || tool == "profile_update" {
			prefix = "$.profile."
			renamed("$.effective.", "context_window:contextWindow")
			renamed("args.", "connection_ref:connectionRef")
		}
		renamed(prefix, "connection_ref:connectionRef context_window:contextWindow selection_mode:selectionMode")
	case "provider_capabilities":
		source = "adapter/mcp/tools_profile.go:providerCapabilitiesHandler; adapter/apimap/profile.go:CapabilityRules"
		for _, backend := range []string{"claude-cli", "claude-code", "codex", "opencode", "pi"} {
			renamed("$."+backend+".", "context_tiers:contextTiers effort_levels:effortLevels")
		}
		renamed("$.claude-code.", "model_overrides:modelOverrides")
		renamed("$.claude-code.model_overrides.sonnet-4.6.", "effort_floor:effortFloor effort_levels:effortLevels")
	case "notification_list":
		add(apiparity.CompatRule{Tool: tool, Kind: apiparity.KindChangedEnvelope, Path: "$"}, "adapter/mcp/tools_system.go:notificationListHandler returns array; adapter/apimap/notification.go:NotificationList returns items/hasMore")
	case "notification_unread_count":
		removed("$.", "unreadCount")
	case "notification_mark_read":
		changed("$.status")
	case "notification_dismiss":
		removed("$.", "id")
	case "system_settings_update":
		source = "adapter/mcp/tools_system.go:systemSettingsHandler; adapter/http/server.go:SystemHandler.UpdateSettings and adapter/apimap/system.go:SystemSettings"
		renamed("args.", "catalog_url:catalogUrl teams_webhook_url:teamsWebhookUrl")
	case "system_update_queue_config", "system_update_teams_config":
		removed("$.", "status")
	case "user_set_role":
		removed("$.", "id role")
	case "workflow_create", "workflow_update":
		removed("$.", "status")
	case "workflow_read_file":
		add(requiredCompatRules[5], "adapter/mcp/tools_workflow.go:workflowReadFileHandler returns raw text; adapter/http/workflow_handler.go:ReadFile returns content")
	}
	return out
}
