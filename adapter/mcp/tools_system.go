package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// Notification windows follow adapter/http/notification_handler.go:List.
const (
	notificationDefaultLimit = 20
	notificationMaxLimit     = 100
)

// legacySettingsArgs maps the pre-phase-5 snake_case argument names to their
// camelCase replacements so the rejection names the new argument.
var legacySettingsArgs = map[string]string{
	"catalog_url":       "catalogUrl",
	"teams_webhook_url": "teamsWebhookUrl",
}

// RegisterSystemTools registers the system, notification and stats tools. Each
// returns the JSON its canonical REST route returns and REST's error codes.
func RegisterSystemTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("system_settings_get",
			gomcp.WithDescription("Get persisted model catalog and announcement settings (admin only)"),
		),
		systemSettingsGetHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("system_settings_update",
			gomcp.WithDescription("Update model catalog and announcement settings (admin only)"),
			gomcp.WithString("catalogUrl", gomcp.Description("Absolute HTTPS catalog URL; omit to retain")),
			gomcp.WithString("teamsWebhookUrl", gomcp.Description("Replacement announcement webhook; omit to retain, empty to clear")),
		),
		systemSettingsUpdateHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("system_config",
			gomcp.WithDescription("Get the current system configuration and queue status"),
		),
		systemConfigHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("system_update_queue_config",
			gomcp.WithDescription("Update queue configuration caps (admin only)"),
			gomcp.WithString("globalCap", gomcp.Required(), gomcp.Description("Global concurrency cap (0 = unlimited)")),
			gomcp.WithString("perUserCap", gomcp.Required(), gomcp.Description("Per-user concurrency cap (0 = unlimited)")),
		),
		systemUpdateQueueConfigHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("system_update_teams_config",
			gomcp.WithDescription("Update the global Teams notification webhook URL and enable toggle (admin only)"),
			gomcp.WithString("webhookUrl", gomcp.Description("Teams Workflows webhook URL (omit to leave unchanged; empty string clears it)")),
			gomcp.WithBoolean("enabled", gomcp.Description("Enable/disable Teams forwarding (omit to leave unchanged)")),
		),
		systemUpdateTeamsConfigHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("notification_list",
			gomcp.WithDescription("List notifications, newest first, one page at a time"),
			gomcp.WithBoolean("dismissed", gomcp.Description("Filter by dismissed state")),
			gomcp.WithNumber("limit", gomcp.Description("Optional page size: an integer >= 1 (values above 100 are capped at 100). Omit for the default page of 20.")),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		notificationListHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("notification_unread_count",
			gomcp.WithDescription("Get the count of unread notifications"),
		),
		notificationUnreadCountHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("notification_mark_read",
			gomcp.WithDescription("Mark all notifications as read"),
		),
		notificationMarkReadHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("notification_dismiss",
			gomcp.WithDescription("Dismiss a notification by ID"),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Notification UUID")),
		),
		notificationDismissHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("workflow_stats",
			gomcp.WithDescription("Get execution statistics for a workflow"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("from", gomcp.Description("Start time in RFC3339 format")),
			gomcp.WithString("to", gomcp.Description("End time in RFC3339 format")),
		),
		workflowStatsHandler(srv),
	)
}

// requireAdmin refuses a server-wide write from anyone but an admin with REST's
// codes, or returns nil when the caller may proceed. Like the REST handlers it
// runs before any argument is read.
func requireAdmin(ctx context.Context) *gomcp.CallToolResult {
	id, ok := identity.FromContext(ctx)
	if !ok {
		return settingsToolError(identity.ErrUnauthenticated)
	}
	if !id.IsAdmin() {
		return settingsToolError(identity.ErrForbidden)
	}
	return nil
}

// settingsToolError mirrors adapter/http/server.go:writeSystemSettingsError.
// The default branch logs only a literal: a settings-store error can carry the
// stored webhook URL.
func settingsToolError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		return ToolErrorCode("UNAUTHENTICATED", "authentication required")
	case errors.Is(err, identity.ErrForbidden):
		return ToolErrorCode("FORBIDDEN", "admin only")
	case errors.Is(err, settings.ErrInvalid):
		return adminValidationError("INVALID_SETTINGS", err)
	default:
		return adminInternalError("INTERNAL", "system settings unavailable")
	}
}

// systemAdminToolError mirrors adapter/http/server.go:writeSystemAdminError
// (phase 2 task 9): a missing queue manager or Teams store is 503 UNAVAILABLE,
// sanitized like every REST 5xx; everything else uses the settings mapping.
func systemAdminToolError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, settings.ErrQueueUnavailable):
		return adminInternalError("UNAVAILABLE", "queue manager not available")
	case errors.Is(err, settings.ErrTeamsUnavailable):
		return adminInternalError("UNAVAILABLE", "teams settings not available")
	default:
		return settingsToolError(err)
	}
}

// publicSettings delegates to the exact shared canonical projection, which
// redacts catalogUrl (DEP-SECRET-OUTPUT decision, phase 2 task 3). An MCP-only
// redaction is not parity.
func publicSettings(v settings.PublicValues) apidto.SystemSettings {
	return apimap.SystemSettings(v)
}

// settingsPatchArgs builds the partial update from camelCase string arguments
// (the REST body field names). Keys are checked in sorted order so the first
// reported problem is deterministic.
func settingsPatchArgs(args map[string]any) (settings.Patch, *gomcp.CallToolResult) {
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var patch settings.Patch
	for _, key := range keys {
		if replacement, ok := legacySettingsArgs[key]; ok {
			return settings.Patch{}, badRequest(fmt.Sprintf("unknown settings field %q: use %q", key, replacement))
		}
		value, ok := args[key].(string)
		if !ok {
			return settings.Patch{}, badRequest("settings fields must be strings")
		}
		switch key {
		case "catalogUrl":
			patch.CatalogURL = &value
		case "teamsWebhookUrl":
			patch.TeamsWebhookURL = &value
		default:
			return settings.Patch{}, badRequest("unknown settings field")
		}
	}
	return patch, nil
}

func systemSettingsGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, _ gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.SystemSettings == nil {
			return unavailable("system settings"), nil
		}
		values, err := srv.deps.SystemSettings.Get(ctx)
		if err != nil {
			return settingsToolError(err), nil
		}
		return MarshalResult(publicSettings(values))
	}
}

func systemSettingsUpdateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.SystemSettings == nil {
			return unavailable("system settings"), nil
		}
		if refused := requireAdmin(ctx); refused != nil {
			return refused, nil
		}
		patch, bad := settingsPatchArgs(request.GetArguments())
		if bad != nil {
			return bad, nil
		}
		values, err := srv.deps.SystemSettings.Update(ctx, patch)
		if err != nil {
			return settingsToolError(err), nil
		}
		return MarshalResult(publicSettings(values))
	}
}

// systemConfigHandler mirrors REST GET /system/config: the shared redacted
// allow-list, live queue counts (a failed count reports 0, as REST), and the
// shared TTL-cached backend health.
func systemConfigHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, _ gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Config == nil || srv.deps.Settings == nil {
			return unavailable("system configuration"), nil
		}
		var running, queued, waiting int
		if srv.deps.QueueRepo != nil {
			running, _ = srv.deps.QueueRepo.CountRunning(ctx)
			queued, _ = srv.deps.QueueRepo.CountQueued(ctx)
			waiting, _ = srv.deps.QueueRepo.CountWaiting(ctx)
		}
		teams := srv.deps.Settings.GetTeams()
		var redacted config.RedactedConfig
		srv.deps.QueueCaps.ReadLocked(func() { redacted = config.Redact(srv.deps.Config, teams) })
		redacted.Queue.RunningCount = running
		redacted.Queue.QueuedCount = queued
		redacted.Queue.WaitingCount = waiting
		if srv.deps.BackendHealth != nil {
			redacted.Backends = srv.deps.BackendHealth.Backends(ctx)
		}
		return MarshalResult(apimap.SystemConfig(redacted))
	}
}

// queueCapArg parses a required queue cap. The schema keeps the pre-phase-5
// string type; an integral JSON number is accepted too. Both representations
// apply the service's single checked range (settings.QueueCapProblem, G-26),
// so a cap REST refuses is refused here whatever its JSON type.
func queueCapArg(args map[string]any, key string) (int, *gomcp.CallToolResult) {
	var n int64
	switch v := args[key].(type) {
	case nil:
		return 0, badRequest(key + " is required")
	case string:
		parsed, err := strconv.ParseInt(v, 10, 64)
		switch {
		case errors.Is(err, strconv.ErrRange):
			// Out of int64 range is out of the cap range; keep the sign.
			parsed = math.MaxInt64
			if strings.HasPrefix(v, "-") {
				parsed = math.MinInt64
			}
		case err != nil:
			return 0, badRequest("invalid " + key + ": " + v + " is not an integer")
		}
		n = parsed
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) {
			return 0, badRequest("invalid " + key + ": must be an integer")
		}
		// Clamp before converting: anything past the cap range is refused by
		// the shared check below, and the conversion stays defined.
		n = int64(math.Max(-1, math.Min(v, settings.MaxQueueCap+1)))
	case int:
		n = int64(v)
	default:
		return 0, badRequest("invalid " + key + ": must be an integer")
	}
	if problem := settings.QueueCapProblem(key, n); problem != "" {
		return 0, badRequest(problem)
	}
	return int(n), nil
}

func systemUpdateQueueConfigHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if refused := requireAdmin(ctx); refused != nil {
			return refused, nil
		}
		args := request.GetArguments()
		globalCap, bad := queueCapArg(args, "globalCap")
		if bad != nil {
			return bad, nil
		}
		perUserCap, bad := queueCapArg(args, "perUserCap")
		if bad != nil {
			return bad, nil
		}
		if srv.deps.SystemAdmin == nil {
			return unavailable("system administration"), nil
		}
		res, err := srv.deps.SystemAdmin.UpdateQueueConfig(ctx, globalCap, perUserCap)
		if err != nil {
			return systemAdminToolError(err), nil
		}
		return MarshalResult(apimap.QueueConfig(res))
	}
}

func systemUpdateTeamsConfigHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if refused := requireAdmin(ctx); refused != nil {
			return refused, nil
		}
		args := request.GetArguments()
		// Validate before any mutation so a bad input leaves the stored config
		// unchanged.
		var upd settings.TeamsUpdate
		if raw, ok := args["webhookUrl"]; ok {
			webhookURL, ok := raw.(string)
			if !ok {
				return badRequest("webhookUrl must be a string"), nil
			}
			if err := config.ValidateTeamsWebhookURL(webhookURL); err != nil {
				return badRequest(err.Error()), nil
			}
			upd.WebhookURL = &webhookURL
		}
		if raw, ok := args["enabled"]; ok {
			enabled, ok := raw.(bool)
			if !ok {
				return badRequest("enabled must be a boolean"), nil
			}
			upd.Enabled = &enabled
		}
		if srv.deps.SystemAdmin == nil {
			return unavailable("system administration"), nil
		}
		teams, err := srv.deps.SystemAdmin.UpdateTeamsConfig(ctx, upd)
		if err != nil {
			return systemAdminToolError(err), nil
		}
		return MarshalResult(apimap.TeamsConfig(teams))
	}
}

// mcpNotifOwnerID returns the owner restriction for the calling MCP identity.
// It delegates to the shared domain rule (phase 2 task 15, owner decision
// DEP-NOTIF-NO-IDENTITY): nil for admins (see all), &userID for non-admins, and
// a MISSING identity fails CLOSED (&uuid.Nil), exactly as REST notifOwnerID.
func mcpNotifOwnerID(ctx context.Context) *uuid.UUID {
	return notification.OwnerScope(ctx)
}

// notificationNumberArg accepts an integral JSON number (MCP clients send
// float64) or a Go int (in-process callers).
func notificationNumberArg(raw any) (int, bool) {
	switch v := raw.(type) {
	case float64:
		if v != math.Trunc(v) || math.Abs(v) > math.MaxInt32 {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	default:
		return 0, false
	}
}

// publishNotificationEvent publishes an event built by the shared apimap
// constructors (the same ones adapter/http/notification_handler.go uses) on the
// system scope (uuid.Nil), which tells open dashboards the badge changed.
func publishNotificationEvent(srv *Server, event engine.Event) {
	if srv.deps.EventBus == nil {
		return
	}
	srv.deps.EventBus.Publish(uuid.Nil, event)
}

func notificationListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		_, explicitLimit := args["limit"]
		_, explicitOffset := args["offset"]
		filters := notification.ListFilters{OwnerID: mcpNotifOwnerID(ctx), StableOrder: explicitLimit || explicitOffset}
		if raw, ok := args["dismissed"]; ok {
			dismissed, ok := raw.(bool)
			if !ok {
				return badRequest("invalid dismissed parameter"), nil
			}
			filters.Dismissed = &dismissed
		}
		limit := notificationDefaultLimit
		if raw, ok := args["limit"]; ok {
			l, ok := notificationNumberArg(raw)
			if !ok || l < 1 {
				return badRequest("invalid limit parameter"), nil
			}
			limit = min(l, notificationMaxLimit)
		}
		if raw, ok := args["offset"]; ok {
			o, ok := notificationNumberArg(raw)
			if !ok || o < 0 {
				return badRequest("invalid offset parameter"), nil
			}
			filters.Offset = o
		}
		if srv.deps.Notifications == nil {
			return unavailable("notifications"), nil
		}
		// Fetch one extra row to learn whether another page exists.
		filters.Limit = limit + 1
		items, err := srv.deps.Notifications.List(ctx, filters)
		if err != nil {
			return adminInternalError("INTERNAL_ERROR", "failed to list notifications: "+err.Error()), nil
		}
		hasMore := len(items) > limit
		if hasMore {
			items = items[:limit]
		}
		return MarshalResult(apimap.NotificationList(items, hasMore))
	}
}

func notificationUnreadCountHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, _ gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Notifications == nil {
			return unavailable("notifications"), nil
		}
		count, err := srv.deps.Notifications.CountUnread(ctx, mcpNotifOwnerID(ctx))
		if err != nil {
			return adminInternalError("INTERNAL_ERROR", "failed to count unread notifications: "+err.Error()), nil
		}
		return MarshalResult(apidto.UnreadCount{Count: count})
	}
}

func notificationMarkReadHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, _ gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Notifications == nil {
			return unavailable("notifications"), nil
		}
		if err := srv.deps.Notifications.MarkAllRead(ctx, mcpNotifOwnerID(ctx)); err != nil {
			return adminInternalError("INTERNAL_ERROR", "failed to mark notifications read: "+err.Error()), nil
		}
		publishNotificationEvent(srv, apimap.NotificationReadEvent(time.Now()))
		return MarshalResult(apidto.StatusResult{Status: "ok"})
	}
}

func notificationDismissHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		if srv.deps.Notifications == nil {
			return unavailable("notifications"), nil
		}
		if err := srv.deps.Notifications.Dismiss(ctx, id, mcpNotifOwnerID(ctx)); err != nil {
			if errors.Is(err, notification.ErrNotFound) {
				return ToolErrorCode("NOT_FOUND", "notification not found"), nil
			}
			return adminInternalError("INTERNAL_ERROR", "failed to dismiss notification: "+err.Error()), nil
		}
		publishNotificationEvent(srv, apimap.NotificationDismissedEvent(id, time.Now()))
		return MarshalResult(apidto.StatusResult{Status: "dismissed"})
	}
}

func workflowStatsHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		// Default window: the last 30 days, matching the REST endpoint. The
		// service rejects a window wider than its maximum.
		now := time.Now().UTC()
		from, to := now.AddDate(0, 0, -30), now
		if raw, _ := args["from"].(string); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return badRequest("invalid from time: " + err.Error()), nil
			}
			from = parsed
		}
		if raw, _ := args["to"].(string); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return badRequest("invalid to time: " + err.Error()), nil
			}
			to = parsed
		}
		// Through the workflow Service, the authorization boundary: a name the
		// caller cannot see is "not found" and never reaches the stats reader.
		stats, err := workflowSvc(srv).Stats(ctx, name, from, to)
		if err != nil {
			switch {
			case errors.Is(err, workflow.ErrNotFound):
				return ToolErrorCode("NOT_FOUND", "workflow not found: "+name), nil
			case errors.Is(err, workflow.ErrInvalidStatsRange):
				return adminValidationError("BAD_REQUEST", err), nil
			default:
				return adminInternalError("INTERNAL_ERROR", "failed to fetch stats: "+err.Error()), nil
			}
		}
		return MarshalResult(apimap.WorkflowStats(stats))
	}
}
