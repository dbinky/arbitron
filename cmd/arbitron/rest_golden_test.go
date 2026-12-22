package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goldenDir holds one characterization file per REST case. Regenerate ONLY
// with ARB_UPDATE_GOLDEN=1 and review every diff: a changed golden is a REST
// wire change.
const goldenDir = "testdata/rest-golden"

// restCase is one request driven through the production router. Path and
// Body may reference fixture aliases as {alias}. Capture stores a value from
// the decoded response (dotted path) as a new alias for later cases.
type restCase struct {
	Name    string
	Actor   string // "admin" (local-mode auth) or "peer" (bearer, non-admin)
	Method  string
	Path    string
	Body    string
	Capture map[string]string
}

// restGoldenCases is ordered: reads first, then deterministic writes, then the
// writes that start background runs. Never reorder without regenerating.
var restGoldenCases = []restCase{
	// --- instances: reads ---
	{Name: "instances-list-admin", Actor: "admin", Method: "GET", Path: "/api/v1/instances"},
	{Name: "instances-list-state-failed", Actor: "admin", Method: "GET", Path: "/api/v1/instances?state=failed"},
	{Name: "instances-list-state-queued-empty", Actor: "admin", Method: "GET", Path: "/api/v1/instances?state=queued"},
	{Name: "instances-list-limit-offset", Actor: "admin", Method: "GET", Path: "/api/v1/instances?limit=2&offset=1"},
	{Name: "instances-list-bad-parent", Actor: "admin", Method: "GET", Path: "/api/v1/instances?parent=not-a-uuid"},
	{Name: "instances-list-bad-filter", Actor: "admin", Method: "GET", Path: "/api/v1/instances?activeDescendantAncestors=maybe"},
	{Name: "instances-list-peer", Actor: "peer", Method: "GET", Path: "/api/v1/instances"},
	{Name: "instance-get-completed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}"},
	{Name: "instance-get-failed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.failed}"},
	{Name: "instance-get-paused", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.paused}"},
	{Name: "instance-get-waiting", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.waiting}"},
	{Name: "instance-get-cancelled", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.cancelled}"},
	{Name: "instance-get-public-peer", Actor: "peer", Method: "GET", Path: "/api/v1/instances/{inst.public}"},
	{Name: "instance-get-private-peer-404", Actor: "peer", Method: "GET", Path: "/api/v1/instances/{inst.completed}"},
	{Name: "instance-get-missing", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.missing}"},
	{Name: "instance-get-bad-id", Actor: "admin", Method: "GET", Path: "/api/v1/instances/not-a-uuid"},
	{Name: "instance-trace-completed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}/trace"},
	{Name: "instance-trace-failed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.failed}/trace"},
	{Name: "instance-trace-paused-empty", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.paused}/trace"},
	{Name: "instance-trace-missing", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.missing}/trace"},
	{Name: "instance-node-trace-completed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}/trace/t1"},
	{Name: "instance-node-trace-missing-node", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}/trace/nope"},
	{Name: "instance-variables-completed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}/variables"},
	{Name: "instance-variables-cancelled-nil", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.cancelled}/variables"},
	{Name: "instance-variables-missing", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.missing}/variables"},
	{Name: "instance-variable-history-completed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}/variables/history"},
	{Name: "instance-variable-history-paused-empty", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.paused}/variables/history"},
	{Name: "instance-interventions-completed", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.completed}/interventions"},
	{Name: "instance-interventions-failed-empty", Actor: "admin", Method: "GET", Path: "/api/v1/instances/{inst.failed}/interventions"},
	{Name: "instance-interventions-peer-404", Actor: "peer", Method: "GET", Path: "/api/v1/instances/{inst.completed}/interventions"},
	// --- workflows: reads ---
	{Name: "workflows-list", Actor: "admin", Method: "GET", Path: "/api/v1/workflows"},
	{Name: "workflow-get", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/arb-golden"},
	{Name: "workflow-get-missing", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/nope"},
	{Name: "workflow-validate", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/arb-golden/validate"},
	{Name: "workflow-validate-missing", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/nope/validate"},
	{Name: "workflow-stats-window", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/arb-golden/stats?from=2000-01-01T00:00:00Z&to=2000-01-02T00:00:00Z"},
	{Name: "workflow-stats-bad-from", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/arb-golden/stats?from=yesterday"},
	{Name: "workflow-files-list", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/arb-golden/files"},
	{Name: "workflow-file-read", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/arb-golden/files/prompts/hello.md"},
	{Name: "workflow-file-read-missing", Actor: "admin", Method: "GET", Path: "/api/v1/workflows/arb-golden/files/prompts/nope.md"},
	// --- schedules, notifications, tokens, users, system: reads ---
	{Name: "schedules-list", Actor: "admin", Method: "GET", Path: "/api/v1/schedules"},
	{Name: "schedule-get", Actor: "admin", Method: "GET", Path: "/api/v1/schedules/{sched.seeded}"},
	{Name: "schedule-get-missing", Actor: "admin", Method: "GET", Path: "/api/v1/schedules/{inst.missing}"},
	{Name: "schedule-get-bad-id", Actor: "admin", Method: "GET", Path: "/api/v1/schedules/nope"},
	{Name: "notifications-list", Actor: "admin", Method: "GET", Path: "/api/v1/notifications"},
	{Name: "notifications-list-undismissed", Actor: "admin", Method: "GET", Path: "/api/v1/notifications?dismissed=false"},
	{Name: "notifications-list-limit1", Actor: "admin", Method: "GET", Path: "/api/v1/notifications?limit=1"},
	{Name: "notifications-list-bad-limit", Actor: "admin", Method: "GET", Path: "/api/v1/notifications?limit=0"},
	{Name: "notifications-list-peer-empty", Actor: "peer", Method: "GET", Path: "/api/v1/notifications"},
	{Name: "notifications-unread-count", Actor: "admin", Method: "GET", Path: "/api/v1/notifications/unread-count"},
	{Name: "tokens-list-admin-empty", Actor: "admin", Method: "GET", Path: "/api/v1/tokens"},
	{Name: "tokens-list-peer", Actor: "peer", Method: "GET", Path: "/api/v1/tokens"},
	{Name: "users-list", Actor: "admin", Method: "GET", Path: "/api/v1/users"},
	{Name: "users-list-peer-forbidden", Actor: "peer", Method: "GET", Path: "/api/v1/users"},
	{Name: "system-settings", Actor: "admin", Method: "GET", Path: "/api/v1/system/settings"},
	{Name: "system-settings-peer-forbidden", Actor: "peer", Method: "GET", Path: "/api/v1/system/settings"},
	{Name: "system-config", Actor: "admin", Method: "GET", Path: "/api/v1/system/config"},
	// --- layout retry and interactive: failure shapes ---
	{Name: "workflow-layout-retry-no-revision", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/arb-golden/layout/retry", Body: `{}`},
	{Name: "workflow-layout-retry-stale", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/arb-golden/layout/retry", Body: `{"expectedRevision":"stale"}`},
	{Name: "instance-layout-retry-stale", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/layout/retry", Body: `{"expectedRevision":"stale"}`},
	{Name: "instance-layout-retry-bad-id", Actor: "admin", Method: "POST", Path: "/api/v1/instances/not-a-uuid/layout/retry", Body: `{"expectedRevision":"stale"}`},
	{Name: "interactive-end-not-waiting", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/interact/end"},
	{Name: "interactive-abandon-not-resolution", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.waiting}/interactive/abandon"},
	// --- notifications, tokens, users, system: writes ---
	{Name: "notification-dismiss", Actor: "admin", Method: "POST", Path: "/api/v1/notifications/{notif.unread}/dismiss"},
	{Name: "notification-dismiss-missing", Actor: "admin", Method: "POST", Path: "/api/v1/notifications/{inst.missing}/dismiss"},
	{Name: "notification-dismiss-bad-id", Actor: "admin", Method: "POST", Path: "/api/v1/notifications/nope/dismiss"},
	{Name: "notifications-mark-read", Actor: "admin", Method: "POST", Path: "/api/v1/notifications/mark-read"},
	{Name: "notifications-unread-count-after", Actor: "admin", Method: "GET", Path: "/api/v1/notifications/unread-count"},
	{Name: "token-create", Actor: "admin", Method: "POST", Path: "/api/v1/tokens", Body: `{"label":"golden"}`, Capture: map[string]string{"token.created": "token.id"}},
	{Name: "token-create-empty-label", Actor: "admin", Method: "POST", Path: "/api/v1/tokens", Body: `{"label":""}`},
	{Name: "tokens-list-after-create", Actor: "admin", Method: "GET", Path: "/api/v1/tokens"},
	{Name: "token-revoke", Actor: "admin", Method: "DELETE", Path: "/api/v1/tokens/{token.created}"},
	{Name: "token-revoke-missing", Actor: "admin", Method: "DELETE", Path: "/api/v1/tokens/{inst.missing}"},
	{Name: "user-set-role-invalid", Actor: "admin", Method: "PUT", Path: "/api/v1/users/{user.peer}/role", Body: `{"role":"root"}`},
	{Name: "user-set-role-missing", Actor: "admin", Method: "PUT", Path: "/api/v1/users/{inst.missing}/role", Body: `{"role":"user"}`},
	{Name: "user-set-role-peer-forbidden", Actor: "peer", Method: "PUT", Path: "/api/v1/users/{user.peer}/role", Body: `{"role":"admin"}`},
	{Name: "user-set-role", Actor: "admin", Method: "PUT", Path: "/api/v1/users/{user.owner2}/role", Body: `{"role":"user"}`},
	{Name: "system-settings-update-invalid", Actor: "admin", Method: "PUT", Path: "/api/v1/system/settings", Body: `{"teamsWebhookUrl":"http://example.invalid/x"}`},
	{Name: "system-settings-update-unknown-field", Actor: "admin", Method: "PUT", Path: "/api/v1/system/settings", Body: `{"nope":"x"}`},
	{Name: "system-queue-config", Actor: "admin", Method: "PUT", Path: "/api/v1/system/config/queue", Body: `{"globalCap":5,"perUserCap":5}`},
	{Name: "system-queue-config-negative", Actor: "admin", Method: "PUT", Path: "/api/v1/system/config/queue", Body: `{"globalCap":-1}`},
	{Name: "system-queue-config-zero", Actor: "admin", Method: "PUT", Path: "/api/v1/system/config/queue", Body: `{"globalCap":0}`},
	{Name: "system-queue-config-peer-forbidden", Actor: "peer", Method: "PUT", Path: "/api/v1/system/config/queue", Body: `{"globalCap":5}`},
	{Name: "system-teams-config", Actor: "admin", Method: "PUT", Path: "/api/v1/system/config/teams", Body: `{"enabled":false}`},
	{Name: "system-teams-config-http", Actor: "admin", Method: "PUT", Path: "/api/v1/system/config/teams", Body: `{"webhookUrl":"http://example.invalid/x"}`},
	// --- schedules: writes ---
	{Name: "schedule-create", Actor: "admin", Method: "POST", Path: "/api/v1/schedules", Body: `{"workflowName":"arb-golden","cronExpr":"0 0 1 1 *","timezone":"UTC","enabled":false}`, Capture: map[string]string{"sched.created": "id"}},
	{Name: "schedule-create-bad-cron", Actor: "admin", Method: "POST", Path: "/api/v1/schedules", Body: `{"workflowName":"arb-golden","cronExpr":"nope","enabled":false}`},
	{Name: "schedule-update", Actor: "admin", Method: "PUT", Path: "/api/v1/schedules/{sched.created}", Body: `{"cronExpr":"0 0 2 1 *"}`},
	{Name: "schedule-disable", Actor: "admin", Method: "POST", Path: "/api/v1/schedules/{sched.created}/disable"},
	{Name: "schedule-run-missing", Actor: "admin", Method: "POST", Path: "/api/v1/schedules/{inst.missing}/run"},
	{Name: "schedule-delete", Actor: "admin", Method: "DELETE", Path: "/api/v1/schedules/{sched.created}"},
	{Name: "schedule-delete-missing", Actor: "admin", Method: "DELETE", Path: "/api/v1/schedules/{sched.created}"},
	// --- workflows: writes ---
	{Name: "workflow-create", Actor: "admin", Method: "POST", Path: "/api/v1/workflows", Body: `{"name":"arb-golden-new","description":"created by golden","inputs":[],"nodes":[{"id":"n1","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"x","operation":"set","value":1}]}}],"edges":[]}`},
	{Name: "workflow-create-conflict", Actor: "admin", Method: "POST", Path: "/api/v1/workflows", Body: `{"name":"arb-golden-new","description":"again","inputs":[],"nodes":[{"id":"n1","type":"transform","entrypoint":true,"config":{}}],"edges":[]}`},
	{Name: "workflow-create-bad-name", Actor: "admin", Method: "POST", Path: "/api/v1/workflows", Body: `{"name":"../escape","nodes":[],"edges":[]}`},
	{Name: "workflow-update", Actor: "admin", Method: "PUT", Path: "/api/v1/workflows/arb-golden-new", Body: `{"name":"ignored","description":"updated by golden","inputs":[],"nodes":[{"id":"n1","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"x","operation":"set","value":2}]}}],"edges":[]}`},
	{Name: "workflow-update-missing", Actor: "admin", Method: "PUT", Path: "/api/v1/workflows/nope", Body: `{"name":"nope","nodes":[],"edges":[]}`},
	{Name: "workflow-file-write", Actor: "admin", Method: "PUT", Path: "/api/v1/workflows/arb-golden-new/files/notes.md", Body: "note\n"},
	{Name: "workflow-file-delete", Actor: "admin", Method: "DELETE", Path: "/api/v1/workflows/arb-golden-new/files/notes.md"},
	{Name: "workflow-delete", Actor: "admin", Method: "DELETE", Path: "/api/v1/workflows/arb-golden-new"},
	{Name: "workflow-delete-missing", Actor: "admin", Method: "DELETE", Path: "/api/v1/workflows/arb-golden-new"},
	{Name: "workflow-publish-missing", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/nope/publish", Body: `{"publishedName":"nope-shared"}`},
	{Name: "workflow-copy-missing", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/nope/copy", Body: `{"newName":"nope-copy"}`},
	{Name: "workflow-visibility-missing", Actor: "admin", Method: "PUT", Path: "/api/v1/workflows/nope/visibility", Body: `{"visibility":"public"}`},
	{Name: "workflow-trigger-missing", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/nope/trigger"},
	// --- instances: deterministic writes ---
	{Name: "instance-pause-completed-conflict", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/pause"},
	{Name: "instance-pause-public-peer-forbidden", Actor: "peer", Method: "POST", Path: "/api/v1/instances/{inst.public}/pause"},
	{Name: "instance-pause-private-peer-404", Actor: "peer", Method: "POST", Path: "/api/v1/instances/{inst.completed}/pause"},
	{Name: "instance-pause-bad-id", Actor: "admin", Method: "POST", Path: "/api/v1/instances/not-a-uuid/pause"},
	{Name: "instance-resume-completed-conflict", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/resume"},
	{Name: "instance-retry-completed-conflict", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/retry"},
	{Name: "instance-retry-bad-body", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.failed}/retry", Body: `{"variables":`},
	{Name: "instance-rerun-missing", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.missing}/rerun"},
	{Name: "instance-priority-waiting", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.waiting}/priority", Body: `{"priority":"high"}`},
	{Name: "instance-priority-invalid", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.waiting}/priority", Body: `{"priority":"urgent"}`},
	{Name: "instance-priority-no-body", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.waiting}/priority"},
	{Name: "instance-priority-completed-conflict", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/priority", Body: `{"priority":"low"}`},
	{Name: "instance-dismiss-completed", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/dismiss"},
	{Name: "instances-list-completed-include-dismissed", Actor: "admin", Method: "GET", Path: "/api/v1/instances?state=completed&includeDismissed=true"},
	{Name: "instances-list-completed-after-dismiss", Actor: "admin", Method: "GET", Path: "/api/v1/instances?state=completed"},
	{Name: "instance-restore-completed", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/restore"},
	{Name: "instance-dismiss-paused-conflict", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.paused}/dismiss"},
	{Name: "instances-dismiss-all-bad-state", Actor: "admin", Method: "POST", Path: "/api/v1/instances/dismiss-all?state=paused"},
	{Name: "instance-cancel-canceltarget", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.canceltarget}/cancel"},
	{Name: "instance-cancel-missing", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.missing}/cancel"},
	// --- writes that start background runs: always last ---
	{Name: "workflow-trigger", Actor: "admin", Method: "POST", Path: "/api/v1/workflows/arb-golden/trigger", Body: `{"variables":{"topic":"triggered"}}`},
	{Name: "instance-rerun-completed", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.completed}/rerun"},
	{Name: "instance-resume-resumetarget", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.resumetarget}/resume"},
	{Name: "instance-retry-failed", Actor: "admin", Method: "POST", Path: "/api/v1/instances/{inst.failed}/retry"},
}

// goldenRecord is the on-disk characterization of one response.
type goldenRecord struct {
	Request struct {
		Actor  string `json:"actor"`
		Method string `json:"method"`
		Path   string `json:"path"`
		Body   string `json:"body,omitempty"`
	} `json:"request"`
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	// Empty is true for a response with no body (e.g. 204).
	Empty bool `json:"empty,omitempty"`
	// Body is the normalized JSON response, or the raw text for non-JSON.
	Body any `json:"body"`
}

var (
	goldenUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	goldenTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	// Only nonempty string metadata is normalized; type and empty values stay.
	goldenVolatileKeys = map[string]string{
		"prefix": "<token-prefix>", "plaintext": "<token-plaintext>",
		"revision": "<revision>", "savedRevision": "<revision>", "fromRevision": "<revision>",
	}
)

// expandAliases substitutes {alias} placeholders.
func expandAliases(s string, aliases map[string]string) string {
	for k, v := range aliases {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// Payload containers and prose are never transport metadata, even if they
// contain UUIDs, dates, local paths or keys named revision/prefix/id.
var goldenPayloadKeys = map[string]bool{
	"variables": true, "originalVariables": true, "output": true,
	"resolvedInputs": true, "workflowSnapshot": true, "conversation": true,
	"llmConversation": true, "config": true, "inputs": true, "nodes": true,
	"edges": true, "description": true, "content": true,
	"scriptStdout": true, "scriptStderr": true, "llmThinking": true,
	"positions": true,
}

// Strings outside these transport metadata fields are authored values. In
// particular, node IDs and prose are not server-generated UUIDs or timestamps.
var goldenMetadataKeys = map[string]bool{
	"id": true, "instanceId": true, "ownerId": true, "creatorId": true,
	"actorUserId": true, "workflowId": true, "parentInstanceId": true,
	"createdAt": true, "updatedAt": true, "startedAt": true,
	"completedAt": true, "capturedAt": true, "savedAt": true,
	"lastFiredAt": true, "created_at": true, "last_used_at": true,
	"revoked_at": true,
	// Server-generated errors can embed fixture IDs; system config exposes
	// the stack's generated logging file and workspace path.
	"error": true, "file": true, "path": true,
}

// normalizeRESTGolden knows whether the ENTIRE body is user-controlled.
// In particular, a variables response is not an instance metadata object.
func normalizeRESTGolden(c restCase, status int, v any, aliases map[string]string) any {
	if status >= 200 && status < 300 && strings.HasSuffix(c.Path, "/variables") {
		return v
	}
	return normalizeGolden(v, "", aliases)
}

// normalizeGolden rewrites run-specific values: known fixture values become
// <alias>, other UUIDs <uuid>, timestamps <time>, the temp root <root>.
func normalizeGolden(v any, key string, aliases map[string]string) any {
	if repl, ok := goldenVolatileKeys[key]; ok {
		if s, isStr := v.(string); isStr && s != "" {
			return repl
		}
	}
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			// These are caller data, not response metadata. They may legitimately
			// contain keys such as revision/prefix and UUID- or time-like text.
			if goldenPayloadKeys[k] {
				continue
			}
			x[k] = normalizeGolden(child, k, aliases)
		}
		return x
	case []any:
		for i, child := range x {
			x[i] = normalizeGolden(child, "", aliases)
		}
		return x
	case string:
		if goldenMetadataKeys[key] {
			return normalizeGoldenString(x, aliases)
		}
		return x
	default:
		return v
	}
}

func normalizeGoldenString(s string, aliases map[string]string) string {
	names := make([]string, 0, len(aliases))
	for k := range aliases {
		names = append(names, k)
	}
	// Longest value first so a value that contains another wins.
	sort.Slice(names, func(i, j int) bool { return len(aliases[names[i]]) > len(aliases[names[j]]) })
	for _, k := range names {
		if aliases[k] != "" {
			s = strings.ReplaceAll(s, aliases[k], "<"+k+">")
		}
	}
	s = goldenUUID.ReplaceAllString(s, "<uuid>")
	return goldenTime.ReplaceAllString(s, "<time>")
}

// lookupPath reads a dotted path from a decoded JSON object.
func lookupPath(v any, path string) (string, bool) {
	for _, part := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return "", false
		}
		v = m[part]
	}
	s, ok := v.(string)
	return s, ok
}

// restResponse is one captured live response, kept for the invariant checks.
type restResponse struct {
	status int
	raw    []byte
	body   any // decoded JSON before normalization; nil for non-JSON
}

// runRESTGoldens drives every case through the production routers.
func runRESTGoldens(t *testing.T) (map[string]restResponse, *arbStack) {
	t.Helper()
	s := bootArbStack(t)
	routers := map[string]http.Handler{"admin": s.adminRouter(), "peer": s.peerRouter(t)}
	out := map[string]restResponse{}
	update := os.Getenv("ARB_UPDATE_GOLDEN") == "1"
	if update {
		require.NoError(t, os.MkdirAll(goldenDir, 0o755))
	}
	for _, c := range restGoldenCases {
		router := routers[c.Actor]
		require.NotNil(t, router, "case %s: unknown actor %q", c.Name, c.Actor)
		req := httptest.NewRequest(c.Method, expandAliases(c.Path, s.aliases), strings.NewReader(expandAliases(c.Body, s.aliases)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var rr restResponse
		rr.status = rec.Code
		rr.raw = rec.Body.Bytes()
		var rec0 goldenRecord
		rec0.Request.Actor, rec0.Request.Method, rec0.Request.Path, rec0.Request.Body = c.Actor, c.Method, c.Path, c.Body
		rec0.Status = rec.Code
		rec0.ContentType = rec.Header().Get("Content-Type")
		switch {
		case len(bytes.TrimSpace(rr.raw)) == 0:
			rec0.Empty = true
		case strings.HasPrefix(rec0.ContentType, "application/json"):
			dec := json.NewDecoder(bytes.NewReader(rr.raw))
			dec.UseNumber()
			var decoded any
			require.NoError(t, dec.Decode(&decoded), "case %s: invalid JSON %q", c.Name, rr.raw)
			rr.body = decoded
			for alias, path := range c.Capture {
				v, ok := lookupPath(decoded, path)
				require.True(t, ok, "case %s: capture %s at %s missing in %s", c.Name, alias, path, rr.raw)
				s.aliases[alias] = v
			}
			// Normalize a fresh decode so rr.body keeps the live values.
			var forGolden any
			dec2 := json.NewDecoder(bytes.NewReader(rr.raw))
			dec2.UseNumber()
			require.NoError(t, dec2.Decode(&forGolden))
			rec0.Body = normalizeRESTGolden(c, rec.Code, forGolden, s.aliases)
		default:
			rec0.Body = string(rr.raw) // raw workflow files are caller content, not metadata
		}
		out[c.Name] = rr

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false) // keep <alias> markers readable
		enc.SetIndent("", "  ")
		require.NoError(t, enc.Encode(rec0))
		got := buf.Bytes()
		file := filepath.Join(goldenDir, c.Name+".json")
		if update {
			require.NoError(t, os.WriteFile(file, got, 0o644))
			continue
		}
		want, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			t.Errorf("case %s: missing golden %s; capture it with ARB_UPDATE_GOLDEN=1 go test ./cmd/arbitron -run TestRESTGoldens", c.Name, file)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "case %s: REST response changed (golden %s)", c.Name, file)
	}
	return out, s
}

// TestRESTGoldens characterizes every parity-relevant REST response through
// the production router, then pins the redaction and visibility invariants on
// the LIVE responses so a regenerated golden can never hide a leak.
func TestRESTGoldens(t *testing.T) {
	got, s := runRESTGoldens(t)
	counts := map[int]int{}
	for _, response := range got {
		counts[response.status]++
	}
	require.Equal(t, map[int]int{200: 58, 201: 5, 204: 4, 400: 23, 403: 5, 404: 24, 409: 10}, counts, "baseline fixture outcomes must not be recaptured as errors")
	t.Run("backend readiness reaches response", func(t *testing.T) {
		cfg := got["system-config"].body.(map[string]any)
		assert.Equal(t, []any{map[string]any{"name": "codex", "state": "ready"}}, cfg["backends"])
	})

	t.Run("caller payload remains exact", func(t *testing.T) {
		assert.Equal(t, arbPromptBody, string(got["workflow-file-read"].raw), "raw file content must remain byte-exact")
		vars := got["instance-variables-completed"].body.(map[string]any)
		assert.Equal(t, "user-revision", vars["revision"])
		assert.Equal(t, "user-prefix", vars["prefix"])
		assert.Equal(t, "00000000-0000-0000-0000-000000000123", vars["id"])
		assert.Equal(t, "2026-01-02T03:04:05Z", vars["when"])
		// Full goldens pin these exact bytes too: no placeholder may hide a
		// dropped, emptied or substituted production payload value.
	})

	t.Run("no secret ever leaves the server", func(t *testing.T) {
		for name, r := range got {
			assert.NotContains(t, string(r.raw), arbWebhookSecretHash, "case %s leaks the webhook secret hash", name)
			assert.NotContains(t, string(r.raw), "SYNTHETIC-PW", "case %s leaks the Teams webhook credential", name)
			assert.NotContains(t, string(r.raw), s.peerToken, "case %s echoes the peer bearer token", name)
		}
	})

	t.Run("submitter identity only for owner or admin", func(t *testing.T) {
		row := func(caseName, id string) map[string]any {
			list, ok := got[caseName].body.([]any)
			require.True(t, ok, "case %s is not a JSON array: %s", caseName, got[caseName].raw)
			for _, item := range list {
				m := item.(map[string]any)
				if m["id"] == id {
					return m
				}
			}
			t.Fatalf("case %s has no row %s: %s", caseName, id, got[caseName].raw)
			return nil
		}
		peerView := row("instances-list-peer", arbInstPublic.String())
		assert.Equal(t, "owner2", peerView["submitterName"])
		assert.NotContains(t, peerView, "submitterIdentity", "a non-owner non-admin must not see the submitter email")
		assert.Equal(t, arbOwner2Email, row("instances-list-admin", arbInstPublic.String())["submitterIdentity"], "admins see the submitter email")
		assert.Equal(t, arbPeerEmail, row("instances-list-peer", arbInstPeer.String())["submitterIdentity"], "owners see their own email")
	})

	t.Run("teams webhook redacted, inbound webhook projection preserved", func(t *testing.T) {
		cfg := got["system-config"].body.(map[string]any)
		assert.Equal(t, "**REDACTED**", cfg["teams"].(map[string]any)["webhookUrl"])
		assert.Equal(t, "**REDACTED**", got["system-settings"].body.(map[string]any)["teamsWebhookUrl"])
		assert.Equal(t, "**REDACTED**", got["system-teams-config"].body.(map[string]any)["webhookUrl"])
		inst := got["instance-get-completed"].body.(map[string]any)
		assert.Equal(t, "/api/v1/webhooks/wait/"+arbWebhookWaitToken, inst["webhookUrl"])
		assert.Equal(t, true, inst["webhookReceived"])
	})

	t.Run("empty lists are [] not null", func(t *testing.T) {
		for _, name := range []string{"instances-list-state-queued-empty", "instance-trace-paused-empty", "instance-variable-history-paused-empty", "instance-interventions-failed-empty", "tokens-list-admin-empty"} {
			assert.Equal(t, "[]", strings.TrimSpace(string(got[name].raw)), "case %s", name)
		}
		assert.Equal(t, []any{}, got["notifications-list-peer-empty"].body.(map[string]any)["items"])
	})
}

// TestRESTGoldens_NoOrphans keeps the golden directory exactly in step with
// the case table.
func TestRESTGoldens_NoOrphans(t *testing.T) {
	t.Parallel()
	want := map[string]bool{}
	for _, c := range restGoldenCases {
		require.False(t, want[c.Name+".json"], "duplicate case name %s", c.Name)
		want[c.Name+".json"] = true
	}
	entries, err := os.ReadDir(goldenDir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.True(t, want[e.Name()], "orphan golden %s: delete it or add its case", e.Name())
	}
	assert.Equal(t, len(want), len(entries), fmt.Sprintf("expected %d goldens", len(want)))
}

func TestNormalizeGolden_PreservesTypesAndPayloads(t *testing.T) {
	t.Parallel()
	for _, value := range []any{nil, "", false, json.Number("7"), []any{}, map[string]any{}} {
		assert.Equal(t, value, normalizeGolden(value, "revision", nil))
	}
	payload := map[string]any{"revision": "user-revision", "prefix": "keep", "when": "2026-01-02T03:04:05Z", "id": "00000000-0000-0000-0000-000000000001"}
	want, err := json.Marshal(payload)
	require.NoError(t, err)
	for key := range goldenPayloadKeys {
		got := normalizeGolden(map[string]any{key: payload}, "", nil).(map[string]any)
		encoded, err := json.Marshal(got[key])
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(encoded), key)
	}
	// The same reserved-looking keys at the variables response root survive.
	got := normalizeRESTGolden(restCase{Path: "/api/v1/instances/x/variables"}, 200, payload, nil)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(encoded))
	for _, text := range []string{"2026-01-02T03:04:05Z", "00000000-0000-0000-0000-000000000001"} {
		for _, key := range []string{"description", "content", "scriptStdout", "scriptStderr"} {
			assert.Equal(t, map[string]any{key: text}, normalizeGolden(map[string]any{key: text}, "", nil))
		}
	}
	// Only transport-owned metadata may normalize, never arbitrary prose or
	// authored position keys/values that happen to resemble metadata.
	for _, key := range []string{"name", "label", "detail", "message", "nodeId"} {
		for _, text := range []string{"2026-01-02T03:04:05Z", "00000000-0000-0000-0000-000000000001", "/fixture/root/user text"} {
			aliases := map[string]string{"root": "/fixture/root"}
			assert.Equal(t, map[string]any{key: text}, normalizeGolden(map[string]any{key: text}, "", aliases), key)
		}
	}
	authoredPositions := map[string]any{"id": "00000000-0000-0000-0000-000000000001", "revision": "authored-value"}
	assert.Equal(t, map[string]any{"positions": map[string]any{"id": "00000000-0000-0000-0000-000000000001", "revision": "authored-value"}}, normalizeGolden(map[string]any{"positions": authoredPositions}, "", nil))
	// Presentation is server-issued: its revision/time/owner normalize, while
	// retained positions and their authored node keys must remain exact.
	positions := map[string]any{"00000000-0000-0000-0000-000000000123": map[string]any{"x": json.Number("1.5"), "y": json.Number("2")}}
	wantPositions, err := json.Marshal(positions)
	require.NoError(t, err)
	presentation := map[string]any{"revision": "server-issued-revision", "savedAt": "2026-01-02T03:04:05Z", "ownerId": "00000000-0000-0000-0000-000000000001", "reason": "create", "retained": map[string]any{"source": "manifest", "positions": positions}}
	normalized := normalizeGolden(map[string]any{"presentation": presentation}, "", nil).(map[string]any)["presentation"].(map[string]any)
	assert.Equal(t, "<revision>", normalized["revision"])
	assert.Equal(t, "<time>", normalized["savedAt"])
	assert.Equal(t, "<uuid>", normalized["ownerId"])
	assert.Equal(t, "create", normalized["reason"])
	gotPositions, err := json.Marshal(normalized["retained"].(map[string]any)["positions"])
	require.NoError(t, err)
	assert.JSONEq(t, string(wantPositions), string(gotPositions))
	backends := []any{map[string]any{"name": "codex", "state": "ready"}}
	assert.Equal(t, backends, normalizeGolden(backends, "backends", nil))
	assert.NotEqual(t, normalizeGolden(backends, "backends", nil), normalizeGolden(nil, "backends", nil))
}
