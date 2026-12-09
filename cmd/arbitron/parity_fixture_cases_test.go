package main

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parityCase is one MCP-versus-REST fixture. Build is called once on a shared
// world (read-only cases) or once on each of two fresh worlds (Mutates).
type parityCase struct {
	Expected *parityExpectation
	Name     string
	Tool     string
	Mutates  bool
	AsUser   bool
	Build    func(t *testing.T, w *parityWorld) caseInput
	NewWorld func(t *testing.T) *parityWorld // nil means bootParityWorld; specialized real-root fixtures only
}

// caseInput is the same logical request for both surfaces. Args are the MCP
// arguments. Path/Query/Body/RawBody are the REST request for the binding with
// Role whose path parameters are all in Path. Consumed lists MCP arguments
// carried by the REST path, query or raw body; JSONArgs / NumArgs are MCP
// arguments whose transport encoding is a JSON string / numeric string;
// WholeBody names an MCP argument that IS the REST body. Legacy calls the
// legacy route (the canonical binding without its ?result=json).
type caseInput struct {
	Args      map[string]any
	Role      string
	Path      map[string]string
	Query     url.Values
	Body      any
	RawBody   *string
	Legacy    bool
	Consumed  []string
	JSONArgs  []string
	NumArgs   []string
	WholeBody string
	Check     func(t *testing.T, cp parityCapture)
	Observe   func(t *testing.T, w *parityWorld) // required for every mutating fixture, including refusal
	Sink      func(*parityWorld) []string
}

type caseBuilder = func(t *testing.T, w *parityWorld) caseInput

func parityRead(tool, label string, b caseBuilder) parityCase {
	return parityCase{Name: tool + "/" + label, Tool: tool, Expected: parityExpected(tool, label), Build: b}
}

func parityMut(tool, label string, b caseBuilder) parityCase {
	return parityCase{Name: tool + "/" + label, Tool: tool, Expected: parityExpected(tool, label), Mutates: true, Build: func(t *testing.T, w *parityWorld) caseInput {
		in := b(t, w)
		if in.Sink == nil {
			in.Sink = paritySinkFor(t, tool, label, in, w)
		}
		if in.Sink != nil {
			in.Observe = func(t *testing.T, world *parityWorld) {
				t.Helper()
				require.Empty(t, in.Sink(world), "%s/%s durable sink", tool, label)
			}
		}
		return in
	}}
}

func parityAsUser(tool, label string, b caseBuilder) parityCase {
	c := parityCase{Name: tool + "/" + label, Tool: tool, Expected: parityExpected(tool, label), AsUser: true, Build: b}
	if tool == "system_settings_update" {
		c = parityMut(tool, label, b)
		c.AsUser = true
	}
	return c
}

func strp(s string) *string { return &s }

func window(limit, offset string) url.Values { return url.Values{"limit": {limit}, "offset": {offset}} }

func restHasNoSecrets(t *testing.T, cp parityCapture) {
	for _, secret := range []string{paritySyntheticKey, "SYNTHETIC-PW"} {
		assert.NotContains(t, string(cp.RESTBody), secret, "canonical REST output must be secret-safe")
	}
}

const (
	fxNewManifest     = `{"name":"fx-new","description":"created","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`
	fxUpdatedManifest = `{"name":"fx-basic","description":"updated","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`
	fxGroupDocument   = `{"nodeId":"fan","config":{"form":"workflows","tasks":[{"key":"a","workflow":"fx-basic"},{"key":"b","workflow":"fx-basic"}],"completionRule":"all_succeed","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},"successTarget":"done","failureTarget":"failed"}`
)

// parityCases lists every fixture. Labels name the design §3.7 categories:
// defaults, window, as-user, redacted, empty, legacy-raw, legacy-no-content,
// stale-revision (both layout retries), accept-completion.
func parityCases() []parityCase {
	return append(append(paritySuccessCases(), parityWindowCases()...), []parityCase{
		// --- connections ---------------------------------------------------
		parityMut("connection_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args:  map[string]any{"name": "fx-new", "provider": "openrouter", "base_url": parityCloudURL, "api_key": paritySyntheticKey},
				Body:  map[string]any{"name": "fx-new", "provider": "openrouter", "baseUrl": parityCloudURL, "apiKey": paritySyntheticKey},
				Check: restHasNoSecrets,
			}
		}),
		parityMut("connection_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.cloudConnection()
			return caseInput{
				Args:     map[string]any{"name": name, "provider": "openrouter", "base_url": "https://api2.example.invalid/v1", "api_key": paritySyntheticKey},
				Path:     map[string]string{"name": name},
				Body:     map[string]any{"provider": "openrouter", "baseUrl": "https://api2.example.invalid/v1", "apiKey": paritySyntheticKey},
				Consumed: []string{"name"},
				Check:    restHasNoSecrets,
			}
		}),
		parityMut("connection_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.cloudConnection()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),
		parityRead("connection_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.cloudConnection()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}, Check: restHasNoSecrets}
		}),
		parityRead("connection_get", "redacted-credentials", func(t *testing.T, w *parityWorld) caseInput {
			name := w.localConnection("fx-cred", parityCredURL)
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}, Check: restHasNoSecrets}
		}),
		parityRead("connection_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-missing"}, Path: map[string]string{"name": "fx-missing"}, Consumed: []string{"name"}}
		}),
		parityRead("connection_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.cloudConnection()
			w.localConnection("fx-cred", parityCredURL)
			return caseInput{Args: map[string]any{}, Check: restHasNoSecrets}
		}),
		parityRead("connection_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			w.cloudConnection()
			return caseInput{Args: map[string]any{"limit": 1, "offset": 0}, Query: window("1", "0"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("connection_models", "listing", func(t *testing.T, w *parityWorld) caseInput {
			name := w.upstreamConnection()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),

		// --- instances -----------------------------------------------------
		parityRead("instance_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("instance_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			id := "00000000-0000-0000-0000-00000000dead"
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("instance_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			w.instance("waiting")
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("instance_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			w.instance("waiting")
			return caseInput{Args: map[string]any{"limit": 1, "offset": 1}, Query: window("1", "1"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("instance_list", "state-filter", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			return caseInput{Args: map[string]any{"state": "completed"}, Query: url.Values{"state": {"completed"}}, Consumed: []string{"state"}}
		}),
		parityAsUser("instance_list", "as-user-empty", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("instance_trigger", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args:     map[string]any{"workflowName": "fx-basic", "variables": "{}", "priority": "normal"},
				Path:     map[string]string{"name": "fx-basic"},
				Body:     map[string]any{"variables": map[string]any{}, "priority": "normal"},
				Consumed: []string{"workflowName"}, JSONArgs: []string{"variables"},
			}
		}),
		parityMut("instance_pause", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("waiting")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_resume", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("paused")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_cancel", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("waiting")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_retry", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("failed")
			return caseInput{
				Args: map[string]any{"id": id, "variables": "{}"}, Path: map[string]string{"id": id},
				Body: map[string]any{"variables": map[string]any{}}, Consumed: []string{"id"}, JSONArgs: []string{"variables"},
			}
		}),
		parityMut("instance_rerun", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_set_priority", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("waiting")
			return caseInput{Args: map[string]any{"id": id, "priority": "high"}, Path: map[string]string{"id": id}, Body: map[string]any{"priority": "high"}, Consumed: []string{"id"}}
		}),
		parityMut("instance_layout_retry", "stale-revision", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id, "expectedRevision": "stale-revision"}, Path: map[string]string{"id": id},
				Body: map[string]any{"expectedRevision": "stale-revision"}, Consumed: []string{"id"}}
		}),

		// --- traces and variables ------------------------------------------
		parityRead("trace_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("trace_get_node", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"instanceId": id, "nodeId": "start"}, Path: map[string]string{"id": id, "nodeId": "start"}, Consumed: []string{"instanceId", "nodeId"}}
		}),
		parityRead("trace_interventions", "empty", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("variables_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("variables_history", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),

		// --- interactive ---------------------------------------------------
		parityMut("interactive_send_message", "accept-completion", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id, "content": "hello"}, Role: "accept",
				Path: map[string]string{"id": id}, Body: map[string]any{"content": "hello"}, Consumed: []string{"instanceId"}}
		}),
		parityMut("interactive_end_session", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),
		parityMut("interactive_abandon_session", "not-resolution-session", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),
		parityRead("interactive_get_history", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),
		parityRead("interactive_get_history", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			id := "00000000-0000-0000-0000-00000000beef"
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),

		// --- model catalog, identity policy, profiles, capabilities -------
		parityRead("model_catalog_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("model_catalog_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"limit": 1, "offset": 0}, Query: window("1", "0"), Consumed: []string{"limit", "offset"}}
		}),
		parityMut("model_catalog_refresh", "offline", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("model_identity_policy_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("model_identity_policy_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			rev := w.policyRevision()
			return caseInput{Args: map[string]any{"expected_revision": rev, "rules": []any{map[string]any{"providers": []string{"openrouter"}, "tier": "deepseek-flash", "pattern": `deepseek-v([0-9]+)-flash`, "version_groups": []int{1}}}},
				Body: map[string]any{"expectedRevision": rev, "rules": []any{map[string]any{"providers": []string{"openrouter"}, "tier": "deepseek-flash", "pattern": `deepseek-v([0-9]+)-flash`, "versionGroups": []int{1}}}}}
		}),
		parityMut("profile_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			conn := w.upstreamConnection()
			return caseInput{
				Args: map[string]any{"alias": "fx-new", "kind": "chat", "connection_ref": conn, "model": parityChatModel},
				Body: map[string]any{"alias": "fx-new", "kind": "chat", "connectionRef": conn, "model": parityChatModel},
			}
		}),
		parityMut("profile_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			alias := w.chatProfile()
			return caseInput{
				Args: map[string]any{"alias": alias, "kind": "chat", "connection_ref": "fx-conn", "model": parityChatModel},
				Path: map[string]string{"alias": alias},
				Body: map[string]any{"kind": "chat", "connectionRef": "fx-conn", "model": parityChatModel}, Consumed: []string{"alias"},
			}
		}),
		parityMut("profile_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			alias := w.chatProfile()
			return caseInput{Args: map[string]any{"alias": alias}, Path: map[string]string{"alias": alias}, Consumed: []string{"alias"}}
		}),
		parityRead("profile_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			alias := w.chatProfile()
			return caseInput{Args: map[string]any{"alias": alias}, Path: map[string]string{"alias": alias}, Consumed: []string{"alias"}}
		}),
		parityRead("profile_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"alias": "fx-missing"}, Path: map[string]string{"alias": "fx-missing"}, Consumed: []string{"alias"}}
		}),
		parityRead("profile_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.chatProfile()
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("profile_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			w.chatProfile()
			return caseInput{Args: map[string]any{"limit": 1, "offset": 0}, Query: window("1", "0"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("provider_capabilities", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),

		// --- notifications -------------------------------------------------
		parityRead("notification_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("notification_list", "dismissed-empty", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{"dismissed": true}, Query: url.Values{"dismissed": {"true"}}, Consumed: []string{"dismissed"}}
		}),
		parityRead("notification_unread_count", "success", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("notification_mark_read", "success", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("notification_dismiss", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.notification()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),

		// --- schedules -----------------------------------------------------
		parityMut("schedule_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			args := map[string]any{"workflowName": "fx-basic", "cronExpr": "0 3 * * *", "timezone": "UTC", "enabled": false}
			return caseInput{Args: args, Body: map[string]any{"workflowName": "fx-basic", "cronExpr": "0 3 * * *", "timezone": "UTC", "enabled": false}}
		}),
		parityRead("schedule_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("schedule_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			id := "00000000-0000-0000-0000-00000000f00d"
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("schedule_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.schedule()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("schedule_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			fields := map[string]any{"workflowName": "fx-basic", "cronExpr": "0 4 * * *", "timezone": "UTC", "enabled": false}
			args := map[string]any{"id": id}
			for k, v := range fields {
				args[k] = v
			}
			return caseInput{Args: args, Path: map[string]string{"id": id}, Body: fields, Consumed: []string{"id"}}
		}),
		parityMut("schedule_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("schedule_delete", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}, Legacy: true}
		}),
		parityMut("schedule_run_now", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id, "force": true}, Path: map[string]string{"id": id}, Body: map[string]any{"force": true}, Consumed: []string{"id"}}
		}),

		// --- system --------------------------------------------------------
		parityRead("system_config", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("system_settings_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("system_settings_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args: map[string]any{"catalog_url": "https://catalog.example.invalid/models.json", "teams_webhook_url": "https://example.invalid/webhook/SYNTHETIC"},
				Body: map[string]any{"catalogUrl": "https://catalog.example.invalid/models.json", "teamsWebhookUrl": "https://example.invalid/webhook/SYNTHETIC"},
			}
		}),
		parityAsUser("system_settings_update", "as-user-forbidden", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args: map[string]any{"catalog_url": "https://catalog.example.invalid/models.json"},
				Body: map[string]any{"catalogUrl": "https://catalog.example.invalid/models.json"},
			}
		}),
		parityMut("system_update_queue_config", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"globalCap": "4", "perUserCap": "2"}, Body: map[string]any{"globalCap": 4, "perUserCap": 2}, NumArgs: []string{"globalCap", "perUserCap"}}
		}),
		parityMut("system_update_teams_config", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"webhookUrl": "https://example.invalid/webhook/SYNTHETIC", "enabled": true},
				Body: map[string]any{"webhookUrl": "https://example.invalid/webhook/SYNTHETIC", "enabled": true}}
		}),

		// --- tokens (CLI-excluded by DEP-TOKEN-POLICY; MCP/REST still compared) ---
		parityMut("token_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"label": "fx-new"}, Body: map[string]any{"label": "fx-new"}}
		}),
		parityRead("token_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.token()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("token_revoke", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.token()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("token_revoke", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			id := w.token()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}, Legacy: true}
		}),

		// --- users ---------------------------------------------------------
		parityRead("user_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("user_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"limit": 1, "offset": 1}, Query: window("1", "1"), Consumed: []string{"limit", "offset"}}
		}),
		parityAsUser("user_list", "as-user-forbidden", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("user_set_role", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.userID.String()
			return caseInput{Args: map[string]any{"id": id, "role": "admin"}, Path: map[string]string{"id": id}, Body: map[string]any{"role": "admin"}, Consumed: []string{"id"}}
		}),

		// --- workflows -----------------------------------------------------
		parityRead("workflow_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("workflow_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"limit": 2, "offset": 1}, Query: window("2", "1"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("workflow_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-missing"}, Path: map[string]string{"name": "fx-missing"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"manifest": fxNewManifest}, Body: json.RawMessage(fxNewManifest), WholeBody: "manifest"}
		}),
		parityMut("workflow_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "manifest": fxUpdatedManifest}, Path: map[string]string{"name": "fx-basic"},
				Body: json.RawMessage(fxUpdatedManifest), Consumed: []string{"name"}, WholeBody: "manifest"}
		}),
		parityMut("workflow_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_delete", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}, Legacy: true}
		}),
		parityRead("workflow_validate", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_list_files", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_list_files", "lib", func(t *testing.T, w *parityWorld) caseInput {
			w.libFile()
			return caseInput{Args: map[string]any{"name": "@lib"}, Path: map[string]string{"name": "@lib"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_read_file", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/p.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/p.md"}, Consumed: []string{"name", "path"}}
		}),
		parityRead("workflow_read_file", "legacy-raw", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/p.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/p.md"}, Consumed: []string{"name", "path"}, Legacy: true}
		}),
		parityRead("workflow_read_file", "lib-private", func(t *testing.T, w *parityWorld) caseInput {
			file := w.libFile()
			return caseInput{Args: map[string]any{"name": "@lib", "path": file, "scope": "private"},
				Path: map[string]string{"name": "@lib", "*": file}, Query: url.Values{"scope": {"private"}}, Consumed: []string{"name", "path", "scope"}}
		}),
		parityMut("workflow_write_file", "legacy-json", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "notes.md", "content": "hello notes"},
				Path: map[string]string{"name": "fx-basic", "*": "notes.md"}, RawBody: strp("hello notes"),
				Consumed: []string{"name", "path", "content"}, Legacy: true,
				Check: func(t *testing.T, cp parityCapture) { assert.JSONEq(t, `{"status":"written"}`, string(cp.RESTBody)) }}
		}),
		parityRead("workflow_get", "legacy-json", func(t *testing.T, w *parityWorld) caseInput {
			wf, err := w.ds.workflowSvc.Load(w.admin, "fx-basic")
			if err != nil {
				t.Fatal(err)
			}
			expected, err := json.Marshal(wf)
			if err != nil {
				t.Fatal(err)
			}
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"},
				Consumed: []string{"name"}, Legacy: true,
				Check: func(t *testing.T, cp parityCapture) { assert.JSONEq(t, string(expected), string(cp.RESTBody)) }}
		}),
		parityMut("workflow_write_file", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "notes.md", "content": "hello notes"},
				Path: map[string]string{"name": "fx-basic", "*": "notes.md"}, RawBody: strp("hello notes"), Consumed: []string{"name", "path", "content"}}
		}),
		parityMut("workflow_write_file", "lib-private", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "@lib", "path": "fx-new-lib.md", "content": "lib text", "scope": "private"},
				Path: map[string]string{"name": "@lib", "*": "fx-new-lib.md"}, Query: url.Values{"scope": {"private"}},
				RawBody: strp("lib text"), Consumed: []string{"name", "path", "content", "scope"}}
		}),
		parityMut("workflow_delete_file", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/o.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/o.md"}, Consumed: []string{"name", "path"}}
		}),
		parityMut("workflow_delete_file", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/o.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/o.md"}, Consumed: []string{"name", "path"}, Legacy: true}
		}),
		parityMut("workflow_publish", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "publishedName": "fx-shared", "visibility": "public"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"publishedName": "fx-shared", "visibility": "public"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_set_visibility", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.published()
			return caseInput{Args: map[string]any{"name": name, "visibility": "department", "department": "default"}, Path: map[string]string{"name": name},
				Body: map[string]any{"visibility": "department", "department": "default"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_unpublish", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.published()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_copy", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.published()
			return caseInput{Args: map[string]any{"name": name, "newName": "fx-copy"}, Path: map[string]string{"name": name},
				Body: map[string]any{"newName": "fx-copy"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_rename", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "newName": "fx-renamed"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"newName": "fx-renamed"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_duplicate", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "newName": "fx-dup"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"newName": "fx-dup"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_archive", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_unarchive", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.archived()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_transfer_ownership", "success", func(t *testing.T, w *parityWorld) caseInput {
			owner := w.userID.String()
			return caseInput{Args: map[string]any{"name": "fx-basic", "newOwner": owner}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"newOwner": owner}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_audit", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityAsUser("workflow_audit", "as-user-forbidden", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_stats", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_group_get", "one-group", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group", "nodeId": "fan"}, Path: map[string]string{"name": "fx-group", "nodeId": "fan"}, Consumed: []string{"name", "nodeId"}}
		}),
		parityRead("workflow_group_get", "all-groups", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group"}, Path: map[string]string{"name": "fx-group"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_group_upsert", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group", "group": fxGroupDocument}, Path: map[string]string{"name": "fx-group", "nodeId": "fan"},
				Body: json.RawMessage(fxGroupDocument), Consumed: []string{"name"}, WholeBody: "group"}
		}),
		parityMut("workflow_group_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group", "nodeId": "fan"}, Path: map[string]string{"name": "fx-group", "nodeId": "fan"}, Consumed: []string{"name", "nodeId"}}
		}),
		parityMut("workflow_layout_retry", "stale-revision", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "expectedRevision": "stale-revision"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"expectedRevision": "stale-revision"}, Consumed: []string{"name"}}
		}),
	}...)
}
