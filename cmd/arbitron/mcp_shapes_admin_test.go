package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/settings"
)

// Fixed identifiers so Seed is deterministic across the two stacks of a
// mutating case.
var (
	admInstanceID = uuid.MustParse("00000000-0000-0000-0000-00000000ad01")
	admNotifA     = uuid.MustParse("00000000-0000-0000-0000-00000000ad11")
	admNotifB     = uuid.MustParse("00000000-0000-0000-0000-00000000ad12")
	admNotifC     = uuid.MustParse("00000000-0000-0000-0000-00000000ad13")
	admTokenA     = uuid.MustParse("00000000-0000-0000-0000-00000000ad21")
	admTokenB     = uuid.MustParse("00000000-0000-0000-0000-00000000ad22")
	admScheduleA  = uuid.MustParse("00000000-0000-0000-0000-00000000ad31")
	admScheduleB  = uuid.MustParse("00000000-0000-0000-0000-00000000ad32")
	admMemberID   = uuid.MustParse("00000000-0000-0000-0000-00000000ad41")
	admMissingID  = uuid.MustParse("00000000-0000-0000-0000-00000000adff")
)

const (
	admCatalogURL    = "https://catalog.example.invalid/models.json"
	admTeamsHook     = "https://teams.example.invalid/hooks/SYNTHETIC"
	admStatsWorkflow = "shape-seeded" // seedCompletedInstance's WorkflowName
	admSchedWorkflow = "shape-sched"
	admStatsFrom     = "2026-11-30T00:00:00Z"
	admStatsTo       = "2026-12-02T00:00:00Z"
)

func admUserCtx(*testing.T, *domainStack) context.Context    { return shapeUserCtx() }
func admNoIdentity(*testing.T, *domainStack) context.Context { return context.Background() }

func admTieCreatedAt(t *testing.T, ds *domainStack, table string) {
	t.Helper()
	// Table names are test-owned constants; all records tie so UUID order decides pages.
	_, err := ds.db.Exec("UPDATE " + table + " SET created_at = '2026-12-01T10:00:00Z'")
	require.NoError(t, err)
}

func admIDs(t *testing.T, rows any) []string {
	t.Helper()
	var ids []string
	for _, row := range rows.([]any) {
		ids = append(ids, admBody(t, row)["id"].(string))
	}
	return ids
}

func admArgs(args map[string]any) func(shapeState) map[string]any {
	return func(shapeState) map[string]any { return args }
}

func admCall(method, target string, body any) func(shapeState) shapeREST {
	return func(shapeState) shapeREST { return shapeREST{Method: method, Target: target, Body: body} }
}

func admBody(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	require.True(t, ok, "expected a JSON object, got %T", v)
	return m
}

func admSeedSettings(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	catalog, hook := admCatalogURL, admTeamsHook
	_, err := ds.SystemSettings.Update(adminCtxForLocalUser(t, ds), settings.Patch{CatalogURL: &catalog, TeamsWebhookURL: &hook})
	require.NoError(t, err)
	return shapeState{}
}

// admSeedSettingsFault makes every settings write fail inside SQLite with a
// message that must never reach either client.
func admSeedSettingsFault(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	_, err := ds.db.Exec(`CREATE TRIGGER shape_settings_fault BEFORE UPDATE ON system_settings BEGIN SELECT RAISE(ABORT, 'SYNTHETIC settings store fault ` + admTeamsHook + `'); END;`)
	require.NoError(t, err)
	return shapeState{}
}

func admSeedTeams(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	hook, enabled := admTeamsHook, true
	ds.settings.SetTeams(&hook, &enabled)
	return shapeState{}
}

func admSeedSystemConfig(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	_, err := ds.systemAdmin.UpdateQueueConfig(adminCtxForLocalUser(t, ds), 7, 3)
	require.NoError(t, err)
	return admSeedTeams(t, ds)
}

// admSeedNotifications: one completed run owned by the local admin with three
// notifications; C is dismissed.
func admSeedNotifications(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	ctx := context.Background()
	seedCompletedInstance(t, ds, admInstanceID, localDefaultUser)
	for _, id := range []uuid.UUID{admNotifA, admNotifB, admNotifC} {
		require.NoError(t, ds.notifRepo.Create(ctx, &notification.Notification{
			ID: id, InstanceID: admInstanceID, WorkflowName: admStatsWorkflow, Type: notification.TypeCompleted,
		}))
	}
	require.NoError(t, ds.notifRepo.Dismiss(ctx, admNotifC, nil))
	admTieCreatedAt(t, ds, "notifications")
	return shapeState{}
}

// admSeedWorkflow creates a one-node workflow through the real REST route so
// the service owns visibility, the registry and layout exactly as in production.
func admSeedWorkflow(t *testing.T, ds *domainStack, name string) {
	t.Helper()
	status, raw := restDo(t, shapeRouter(ds), adminCtxForLocalUser(t, ds), shapeREST{Method: http.MethodPost, Target: "/workflows", Body: map[string]any{
		"name":        name,
		"description": "x",
		"inputs":      []any{},
		"nodes": []any{map[string]any{
			"id": "t", "type": "transform", "entrypoint": true,
			"config": map[string]any{"operations": []any{map[string]any{"variable": "done", "operation": "set", "value": true}}},
		}},
		"edges": []any{},
	}})
	require.True(t, status >= 200 && status < 300, "seed workflow %s: status %d body %s", name, status, raw)
}

func admSeedStats(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	admSeedWorkflow(t, ds, admStatsWorkflow)
	seedCompletedInstance(t, ds, admInstanceID, localDefaultUser)
	// InstanceRepo.Create stamps its own times; pin the persisted stats window explicitly.
	_, err := ds.db.Exec(`UPDATE instances SET created_at = ?, updated_at = ?, completed_at = ? WHERE id = ?`, "2026-12-01T10:00:00.000Z", "2026-12-01T10:01:00.000Z", "2026-12-01T10:01:00.000Z", admInstanceID.String())
	require.NoError(t, err)
	return shapeState{}
}

func admSeedTokens(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	for i, id := range []uuid.UUID{admTokenA, admTokenB} {
		require.NoError(t, ds.tokenRepo.Create(context.Background(), &identity.Token{
			ID: id, UserID: localDefaultUser, Label: fmt.Sprintf("shape-%d", i+1),
			Prefix: fmt.Sprintf("arb_shape%d", i+1), TokenHash: fmt.Sprintf("%064x", i+1),
		}))
	}
	admTieCreatedAt(t, ds, "api_tokens")
	return shapeState{}
}

// admSeedForeignToken: a token owned by the non-admin shape user.
func admSeedForeignToken(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, ds.userRepo.Create(ctx, &instance.User{ID: shapeUserID, Username: "shape-user", Role: identity.RoleUser}))
	require.NoError(t, ds.tokenRepo.Create(ctx, &identity.Token{
		ID: admTokenB, UserID: shapeUserID, Label: "foreign", Prefix: "arb_foreign", TokenHash: fmt.Sprintf("%064x", 99),
	}))
	return shapeState{}
}

func admSeedMember(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	require.NoError(t, ds.userRepo.Create(context.Background(), &instance.User{ID: admMemberID, Username: "shape-member", Role: identity.RoleUser}))
	admTieCreatedAt(t, ds, "users")
	return shapeState{}
}

func admSeedScheduleWorkflow(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	admSeedWorkflow(t, ds, admSchedWorkflow)
	return shapeState{}
}

// admSeedSchedules: two schedules owned by the local admin on shape-sched;
// A is enabled with a yearly cron so it never fires during the test.
func admSeedSchedules(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	admSeedWorkflow(t, ds, admSchedWorkflow)
	repo := adaptsqlite.NewScheduleRepo(ds.db)
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, &schedule.Schedule{
		ID: admScheduleA, WorkflowName: admSchedWorkflow, CronExpr: "0 3 1 1 *", Timezone: "UTC",
		CreatorID: localDefaultUser, Enabled: true, Variables: map[string]any{"k": "v"},
	}))
	require.NoError(t, repo.Create(ctx, &schedule.Schedule{
		ID: admScheduleB, WorkflowName: admSchedWorkflow, CronExpr: "30 4 * * 1", Timezone: "UTC",
		CreatorID: localDefaultUser, Enabled: false, Variables: map[string]any{},
	}))
	admTieCreatedAt(t, ds, "schedules")
	return shapeState{"created": "seeded"}
}

// admTimedSeed captures one invocation bound shared by the two seeded stacks.
func admTimedSeed(seed func(*testing.T, *domainStack) shapeState) func(*testing.T, *domainStack) shapeState {
	var before time.Time
	return func(t *testing.T, ds *domainStack) shapeState {
		if before.IsZero() {
			before = time.Now().UTC()
			t.Cleanup(func() { before = time.Time{} })
		}
		state := seed(t, ds)
		state["before"] = before.Format(time.RFC3339Nano)
		return state
	}
}

// admCheckMintRaw validates every masked generated scalar against this
// observation's persisted token. Plaintext is deliberately present only here.
func admCheckMintRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		body := admBody(t, o.Value)
		plaintext, ok := body["plaintext"].(string)
		require.True(t, ok)
		prefix, valid := identity.ParsePrefix(plaintext)
		require.True(t, valid, "must be the actual arb_<prefix>_<secret> producer format")
		saved, err := o.Stack.tokenRepo.GetByHash(o.Context, identity.HashToken(plaintext))
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, saved.ID)
		require.Equal(t, localDefaultUser, saved.UserID)
		require.Equal(t, "shape-ci", saved.Label)
		require.Equal(t, prefix, saved.Prefix)
		require.NotEqual(t, plaintext, saved.TokenHash)
		require.NotZero(t, saved.CreatedAt)
		// Mint returns its input record; SQLite's default created_at is populated
		// only on a later read. The REST response therefore retains the zero time.
		// Keep this non-generated field in full equality, not behind a volatile mask.
		token := admBody(t, body["token"])
		require.Equal(t, time.Time{}.UTC().Format(time.RFC3339Nano), token["created_at"])
		listed, err := o.Stack.tokenRepo.ListByUser(o.Context, localDefaultUser)
		require.NoError(t, err)
		for _, tok := range listed {
			require.NotEqual(t, plaintext, tok.TokenHash)
		}
		expected := *saved
		expected.CreatedAt = time.Time{}
		raw, err := json.Marshal(apimap.TokenCreated(expected, plaintext))
		require.NoError(t, err)
		requireSameJSON(t, decodeShapeJSON(t, raw), o.Value)
	}
}

func admCheckScheduleRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		body := admBody(t, o.Value)
		id, err := uuid.Parse(body["id"].(string))
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, id)
		saved, err := o.Stack.scheduleSvc.Get(o.Context, id)
		require.NoError(t, err)
		require.Equal(t, admSchedWorkflow, saved.WorkflowName)
		require.Equal(t, localDefaultUser, saved.CreatorID)
		require.NotZero(t, saved.CreatedAt)
		require.NotZero(t, saved.UpdatedAt)
		require.False(t, saved.UpdatedAt.Before(saved.CreatedAt))
		wf, err := o.Stack.workflowSvc.Load(o.Context, admSchedWorkflow)
		require.NoError(t, err)
		if o.State["created"] != "seeded" {
			require.NotEqual(t, uuid.Nil, saved.WorkflowID, "new schedules bind the real workflow")
			require.Equal(t, wf.ID, saved.WorkflowID)
		} else {
			require.Equal(t, uuid.Nil, saved.WorkflowID, "legacy seeded schedules remain name-bound")
		}
		before, err := time.Parse(time.RFC3339Nano, o.State["before"])
		require.NoError(t, err)
		after := time.Now().UTC()
		created, err := time.Parse(time.RFC3339Nano, body["createdAt"].(string))
		require.NoError(t, err)
		updated, err := time.Parse(time.RFC3339Nano, body["updatedAt"].(string))
		require.NoError(t, err)
		require.False(t, created.IsZero())
		require.False(t, updated.IsZero())
		require.False(t, updated.Before(created))
		require.False(t, updated.Before(before))
		require.False(t, updated.After(after))
		if o.State["created"] == "seeded" {
			require.Equal(t, saved.CreatedAt, created, "updates retain the persisted creation time")
		} else {
			require.False(t, created.Before(before))
			require.False(t, created.After(after))
			require.False(t, saved.CreatedAt.Before(before.Truncate(time.Second)))
			require.False(t, saved.CreatedAt.After(after))
		}
		// SQLite writes second-resolution timestamps independently from Service.now.
		require.False(t, saved.UpdatedAt.Before(before.Truncate(time.Second)))
		require.False(t, saved.UpdatedAt.After(after))
		saved.CreatedAt, saved.UpdatedAt = created, updated
		raw, err := json.Marshal(apimap.Schedule(&saved))
		require.NoError(t, err)
		requireSameJSON(t, decodeShapeJSON(t, raw), o.Value)
	}
}

func admCheckScheduleRunRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		body := admBody(t, o.Value)
		require.Equal(t, true, body["fired"])
		id, err := uuid.Parse(body["instanceId"].(string))
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, id)
		saved, err := o.Stack.instanceRepo.Get(o.Context, id)
		require.NoError(t, err)
		require.Equal(t, admSchedWorkflow, saved.WorkflowName)
		require.Equal(t, localDefaultUser, saved.OwnerID)
		require.NotZero(t, saved.CreatedAt)
	}
}

func init() {
	get, put, post, del := http.MethodGet, http.MethodPut, http.MethodPost, http.MethodDelete
	a, missing := admScheduleA.String(), admMissingID.String()

	registerShapeCases(
		shapeCase{Tool: "notification_list", Name: "no identity", Seed: admSeedNotifications, Ctx: admNoIdentity,
			MCPArgs: admArgs(nil), REST: admCall(get, "/notifications", nil), Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, map[string]any{"items": []any{}, "hasMore": false}, admBody(t, mcp))
			}},
		shapeCase{Tool: "notification_unread_count", Name: "no identity", Seed: admSeedNotifications, Ctx: admNoIdentity,
			MCPArgs: admArgs(nil), REST: admCall(get, "/notifications/unread-count", nil), Check: func(t *testing.T, mcp, _ any) { requireSameJSON(t, map[string]any{"count": 0}, mcp) }},
		shapeCase{Tool: "schedule_list", Name: "window", Seed: admSeedSchedules,
			MCPArgs: admArgs(map[string]any{"limit": 1, "offset": 1}), REST: admCall(get, "/schedules?limit=1&offset=1", nil), Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, []string{admScheduleB.String()}, admIDs(t, admBody(t, mcp)["schedules"]))
			}},
		// --- system_settings_get ---
		shapeCase{Tool: "system_settings_get", Name: "seeded values are redacted", Seed: admSeedSettings,
			MCPArgs: admArgs(nil), REST: admCall(get, "/system/settings", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, map[string]any{"catalogUrl": admCatalogURL, "teamsWebhookUrl": config.RedactedSecret, "teamsConfigured": true}, admBody(t, mcp))
			}},
		shapeCase{Tool: "system_settings_get", Name: "defaults",
			MCPArgs: admArgs(nil), REST: admCall(get, "/system/settings", nil)},
		shapeCase{Tool: "system_settings_get", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(nil), REST: admCall(get, "/system/settings", nil)},

		// --- system_settings_update ---
		shapeCase{Tool: "system_settings_update", Name: "set both", Mutates: true,
			MCPArgs: admArgs(map[string]any{"catalogUrl": admCatalogURL, "teamsWebhookUrl": admTeamsHook}),
			REST:    admCall(put, "/system/settings", map[string]any{"catalogUrl": admCatalogURL, "teamsWebhookUrl": admTeamsHook}),
			Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, config.RedactedSecret, admBody(t, mcp)["teamsWebhookUrl"])
			}},
		shapeCase{Tool: "system_settings_update", Name: "clear webhook", Mutates: true, Seed: admSeedSettings,
			MCPArgs: admArgs(map[string]any{"teamsWebhookUrl": ""}),
			REST:    admCall(put, "/system/settings", map[string]any{"teamsWebhookUrl": ""}),
			Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, false, admBody(t, mcp)["teamsConfigured"])
			}},
		shapeCase{Tool: "system_settings_update", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"catalogUrl": admCatalogURL}),
			REST:    admCall(put, "/system/settings", map[string]any{"catalogUrl": admCatalogURL})},
		shapeCase{Tool: "system_settings_update", Name: "http catalog is invalid", Failure: true,
			MCPArgs: admArgs(map[string]any{"catalogUrl": "http://catalog.example.invalid/models.json"}),
			REST:    admCall(put, "/system/settings", map[string]any{"catalogUrl": "http://catalog.example.invalid/models.json"})},
		shapeCase{Tool: "system_settings_update", Name: "redacted placeholder is invalid", Failure: true,
			MCPArgs: admArgs(map[string]any{"teamsWebhookUrl": config.RedactedSecret}),
			REST:    admCall(put, "/system/settings", map[string]any{"teamsWebhookUrl": config.RedactedSecret})},
		shapeCase{Tool: "system_settings_update", Name: "legacy snake_case key is rejected", Failure: true,
			MCPArgs: admArgs(map[string]any{"catalog_url": admCatalogURL}),
			REST:    admCall(put, "/system/settings", map[string]any{"catalog_url": admCatalogURL})},
		shapeCase{Tool: "system_settings_update", Name: "store fault is sanitized", Failure: true, Seed: admSeedSettingsFault,
			MCPArgs: admArgs(map[string]any{"catalogUrl": admCatalogURL}),
			REST:    admCall(put, "/system/settings", map[string]any{"catalogUrl": admCatalogURL})},

		// --- system_config ---
		shapeCase{Tool: "system_config", Name: "defaults",
			MCPArgs: admArgs(nil), REST: admCall(get, "/system/config", nil)},
		shapeCase{Tool: "system_config", Name: "after admin updates", Seed: admSeedSystemConfig,
			MCPArgs: admArgs(nil), REST: admCall(get, "/system/config", nil),
			Check: func(t *testing.T, mcp, _ any) {
				body := admBody(t, mcp)
				requireSameJSON(t, 7, admBody(t, body["queue"])["globalCap"])
				require.Equal(t, config.RedactedSecret, admBody(t, body["teams"])["webhookUrl"])
			}},

		// --- system_update_queue_config ---
		shapeCase{Tool: "system_update_queue_config", Name: "raise caps", Mutates: true,
			MCPArgs: admArgs(map[string]any{"globalCap": "9", "perUserCap": "4"}),
			REST:    admCall(put, "/system/config/queue", map[string]any{"globalCap": 9, "perUserCap": 4})},
		shapeCase{Tool: "system_update_queue_config", Name: "range bounds 1 and 256", Mutates: true,
			MCPArgs: admArgs(map[string]any{"globalCap": "256", "perUserCap": "1"}),
			REST:    admCall(put, "/system/config/queue", map[string]any{"globalCap": 256, "perUserCap": 1})},
		// G-26 (owner decision 2026-12-09): 0 is no longer "unlimited".
		shapeCase{Tool: "system_update_queue_config", Name: "zero cap", Failure: true,
			MCPArgs: admArgs(map[string]any{"globalCap": "0", "perUserCap": "0"}),
			REST:    admCall(put, "/system/config/queue", map[string]any{"globalCap": 0, "perUserCap": 0})},
		shapeCase{Tool: "system_update_queue_config", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"globalCap": "9", "perUserCap": "4"}),
			REST:    admCall(put, "/system/config/queue", map[string]any{"globalCap": 9, "perUserCap": 4})},
		shapeCase{Tool: "system_update_queue_config", Name: "negative cap", Failure: true,
			MCPArgs: admArgs(map[string]any{"globalCap": "-1", "perUserCap": "2"}),
			REST:    admCall(put, "/system/config/queue", map[string]any{"globalCap": -1, "perUserCap": 2})},

		// --- system_update_teams_config ---
		shapeCase{Tool: "system_update_teams_config", Name: "set webhook", Mutates: true,
			MCPArgs: admArgs(map[string]any{"webhookUrl": admTeamsHook, "enabled": true}),
			REST:    admCall(put, "/system/config/teams", map[string]any{"webhookUrl": admTeamsHook, "enabled": true})},
		shapeCase{Tool: "system_update_teams_config", Name: "clear webhook", Mutates: true, Seed: admSeedTeams,
			MCPArgs: admArgs(map[string]any{"webhookUrl": ""}),
			REST:    admCall(put, "/system/config/teams", map[string]any{"webhookUrl": ""})},
		shapeCase{Tool: "system_update_teams_config", Name: "toggle only keeps the url", Mutates: true, Seed: admSeedTeams,
			MCPArgs: admArgs(map[string]any{"enabled": false}),
			REST:    admCall(put, "/system/config/teams", map[string]any{"enabled": false}),
			Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, config.RedactedSecret, admBody(t, mcp)["webhookUrl"])
			}},
		shapeCase{Tool: "system_update_teams_config", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"enabled": true}),
			REST:    admCall(put, "/system/config/teams", map[string]any{"enabled": true})},
		shapeCase{Tool: "system_update_teams_config", Name: "non-https webhook is rejected", Failure: true,
			MCPArgs: admArgs(map[string]any{"webhookUrl": "http://teams.example.invalid/hooks/plain"}),
			REST:    admCall(put, "/system/config/teams", map[string]any{"webhookUrl": "http://teams.example.invalid/hooks/plain"})},

		// --- notification_list ---
		shapeCase{Tool: "notification_list", Name: "first page", Seed: admSeedNotifications,
			MCPArgs: admArgs(map[string]any{"limit": 2}), REST: admCall(get, "/notifications?limit=2", nil),
			Check: func(t *testing.T, mcp, _ any) {
				body := admBody(t, mcp)
				require.Equal(t, []string{admNotifA.String(), admNotifB.String()}, admIDs(t, body["items"]))
				require.Equal(t, true, body["hasMore"])
			}},
		shapeCase{Tool: "notification_list", Name: "second page", Seed: admSeedNotifications,
			MCPArgs: admArgs(map[string]any{"limit": 2, "offset": 2}), REST: admCall(get, "/notifications?limit=2&offset=2", nil),
			Check: func(t *testing.T, mcp, _ any) {
				body := admBody(t, mcp)
				require.Equal(t, []string{admNotifC.String()}, admIDs(t, body["items"]))
				require.Equal(t, false, body["hasMore"])
			}},
		shapeCase{Tool: "notification_list", Name: "undismissed only", Seed: admSeedNotifications,
			MCPArgs: admArgs(map[string]any{"dismissed": false}), REST: admCall(get, "/notifications?dismissed=false", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.Len(t, admBody(t, mcp)["items"], 2)
			}},
		shapeCase{Tool: "notification_list", Name: "empty",
			MCPArgs: admArgs(nil), REST: admCall(get, "/notifications", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, map[string]any{"items": []any{}, "hasMore": false}, admBody(t, mcp))
			}},
		shapeCase{Tool: "notification_list", Name: "non-owner sees none", Seed: admSeedNotifications, Ctx: admUserCtx,
			MCPArgs: admArgs(nil), REST: admCall(get, "/notifications", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.Len(t, admBody(t, mcp)["items"], 0)
			}},
		shapeCase{Tool: "notification_list", Name: "zero limit", Failure: true,
			MCPArgs: admArgs(map[string]any{"limit": 0}), REST: admCall(get, "/notifications?limit=0", nil)},

		// --- notification_unread_count ---
		shapeCase{Tool: "notification_unread_count", Name: "seeded", Seed: admSeedNotifications,
			MCPArgs: admArgs(nil), REST: admCall(get, "/notifications/unread-count", nil)},
		shapeCase{Tool: "notification_unread_count", Name: "non-owner", Seed: admSeedNotifications, Ctx: admUserCtx,
			MCPArgs: admArgs(nil), REST: admCall(get, "/notifications/unread-count", nil)},

		// --- notification_mark_read ---
		shapeCase{Tool: "notification_mark_read", Name: "mark all", Mutates: true, Seed: admSeedNotifications,
			MCPArgs: admArgs(nil), REST: admCall(post, "/notifications/mark-read", nil)},

		// --- notification_dismiss ---
		shapeCase{Tool: "notification_dismiss", Name: "dismiss", Mutates: true, Seed: admSeedNotifications,
			MCPArgs: admArgs(map[string]any{"id": admNotifA.String()}),
			REST:    admCall(post, "/notifications/"+admNotifA.String()+"/dismiss", nil)},
		shapeCase{Tool: "notification_dismiss", Name: "unknown", Failure: true, Seed: admSeedNotifications,
			MCPArgs: admArgs(map[string]any{"id": missing}), REST: admCall(post, "/notifications/"+missing+"/dismiss", nil)},
		shapeCase{Tool: "notification_dismiss", Name: "malformed id", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": "not-a-uuid"}), REST: admCall(post, "/notifications/not-a-uuid/dismiss", nil)},
		shapeCase{Tool: "notification_dismiss", Name: "another owner's notification", Failure: true, Seed: admSeedNotifications, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"id": admNotifA.String()}),
			REST:    admCall(post, "/notifications/"+admNotifA.String()+"/dismiss", nil)},

		// --- workflow_stats ---
		shapeCase{Tool: "workflow_stats", Name: "explicit window", Seed: admSeedStats,
			MCPArgs: admArgs(map[string]any{"name": admStatsWorkflow, "from": admStatsFrom, "to": admStatsTo}),
			REST:    admCall(get, "/workflows/"+admStatsWorkflow+"/stats?from="+admStatsFrom+"&to="+admStatsTo, nil),
			Check: func(t *testing.T, mcp, _ any) {
				requireSameJSON(t, 1, admBody(t, mcp)["totalRuns"])
			}},
		shapeCase{Tool: "workflow_stats", Name: "unknown workflow", Failure: true,
			MCPArgs: admArgs(map[string]any{"name": "shape-missing"}), REST: admCall(get, "/workflows/shape-missing/stats", nil)},
		shapeCase{Tool: "workflow_stats", Name: "inverted range", Failure: true, Seed: admSeedStats,
			MCPArgs: admArgs(map[string]any{"name": admStatsWorkflow, "from": admStatsTo, "to": admStatsFrom}),
			REST:    admCall(get, "/workflows/"+admStatsWorkflow+"/stats?from="+admStatsTo+"&to="+admStatsFrom, nil)},
		shapeCase{Tool: "workflow_stats", Name: "malformed from", Failure: true, Seed: admSeedStats,
			MCPArgs: admArgs(map[string]any{"name": admStatsWorkflow, "from": "yesterday"}),
			REST:    admCall(get, "/workflows/"+admStatsWorkflow+"/stats?from=yesterday", nil)},

		// --- token_create (DEP-TOKEN-POLICY: retained tool, CLI-excluded; compared here) ---
		shapeCase{Tool: "token_create", Name: "mint", Mutates: true,
			MCPArgs:  admArgs(map[string]any{"label": "shape-ci"}),
			REST:     admCall(post, "/tokens", map[string]any{"label": "shape-ci"}),
			Volatile: []string{"/token/id", "/token/prefix", "/plaintext"}, RawCheck: admCheckMintRaw},
		shapeCase{Tool: "token_create", Name: "blank label", Failure: true,
			MCPArgs: admArgs(map[string]any{"label": "  "}), REST: admCall(post, "/tokens", map[string]any{"label": "  "})},

		// --- token_list ---
		shapeCase{Tool: "token_list", Name: "two tokens", Seed: admSeedTokens,
			MCPArgs: admArgs(nil), REST: admCall(get, "/tokens", nil)},
		shapeCase{Tool: "token_list", Name: "window", Seed: admSeedTokens,
			MCPArgs: admArgs(map[string]any{"limit": 1, "offset": 1}), REST: admCall(get, "/tokens?limit=1&offset=1", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Equal(t, []string{admTokenB.String()}, admIDs(t, mcp)) }},
		shapeCase{Tool: "token_list", Name: "empty",
			MCPArgs: admArgs(nil), REST: admCall(get, "/tokens", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Equal(t, []any{}, mcp) }},
		shapeCase{Tool: "token_list", Name: "negative limit", Failure: true,
			MCPArgs: admArgs(map[string]any{"limit": -1}), REST: admCall(get, "/tokens?limit=-1", nil)},

		// --- token_revoke ---
		shapeCase{Tool: "token_revoke", Name: "revoke", Mutates: true, Seed: admSeedTokens,
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					tokens, err := o.Stack.tokenRepo.ListByUser(o.Context, localDefaultUser)
					require.NoError(t, err)
					require.Len(t, tokens, 1)
					require.Equal(t, admTokenB, tokens[0].ID, "only the selected token is revoked")
				}
			},
			MCPArgs: admArgs(map[string]any{"id": admTokenA.String()}),
			REST:    admCall(del, "/tokens/"+admTokenA.String()+"?result=json", nil)},
		shapeCase{Tool: "token_revoke", Name: "unknown", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missing}), REST: admCall(del, "/tokens/"+missing+"?result=json", nil)},
		shapeCase{Tool: "token_revoke", Name: "another user's token", Failure: true, Seed: admSeedForeignToken,
			MCPArgs: admArgs(map[string]any{"id": admTokenB.String()}),
			REST:    admCall(del, "/tokens/"+admTokenB.String()+"?result=json", nil)},
		shapeCase{Tool: "token_revoke", Name: "malformed id", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": "not-a-uuid"}), REST: admCall(del, "/tokens/not-a-uuid?result=json", nil)},

		// --- user_list ---
		shapeCase{Tool: "user_list", Name: "local admin and member", Seed: admSeedMember,
			MCPArgs: admArgs(nil), REST: admCall(get, "/users", nil),
			Check: func(t *testing.T, mcp, _ any) {
				var ids []any
				for _, u := range mcp.([]any) {
					ids = append(ids, admBody(t, u)["id"])
				}
				require.Contains(t, ids, admMemberID.String())
			}},
		shapeCase{Tool: "user_list", Name: "window", Seed: admSeedMember,
			MCPArgs: admArgs(map[string]any{"limit": 1, "offset": 1}), REST: admCall(get, "/users?limit=1&offset=1", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Equal(t, []string{admMemberID.String()}, admIDs(t, mcp)) }},
		shapeCase{Tool: "user_list", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(nil), REST: admCall(get, "/users", nil)},

		// --- user_set_role ---
		shapeCase{Tool: "user_set_role", Name: "promote", Mutates: true, Seed: admSeedMember,
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					member, err := o.Stack.userRepo.GetByID(o.Context, admMemberID)
					require.NoError(t, err)
					require.Equal(t, identity.RoleAdmin, member.Role, "role must reach persistence")
				}
			},
			MCPArgs: admArgs(map[string]any{"id": admMemberID.String(), "role": "admin"}),
			REST:    admCall(put, "/users/"+admMemberID.String()+"/role", map[string]any{"role": "admin"})},
		shapeCase{Tool: "user_set_role", Name: "invalid role", Failure: true, Seed: admSeedMember,
			MCPArgs: admArgs(map[string]any{"id": admMemberID.String(), "role": "superuser"}),
			REST:    admCall(put, "/users/"+admMemberID.String()+"/role", map[string]any{"role": "superuser"})},
		shapeCase{Tool: "user_set_role", Name: "unknown user", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missing, "role": "admin"}),
			REST:    admCall(put, "/users/"+missing+"/role", map[string]any{"role": "admin"})},
		shapeCase{Tool: "user_set_role", Name: "non-admin is forbidden", Failure: true, Seed: admSeedMember, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"id": admMemberID.String(), "role": "admin"}),
			REST:    admCall(put, "/users/"+admMemberID.String()+"/role", map[string]any{"role": "admin"})},
		shapeCase{Tool: "user_set_role", Name: "demote the only admin", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": localDefaultUser.String(), "role": "user"}),
			REST:    admCall(put, "/users/"+localDefaultUser.String()+"/role", map[string]any{"role": "user"})},
		shapeCase{Tool: "user_set_role", Name: "malformed id", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": "not-a-uuid", "role": "admin"}),
			REST:    admCall(put, "/users/not-a-uuid/role", map[string]any{"role": "admin"})},

		// --- schedule_create ---
		shapeCase{Tool: "schedule_create", Name: "create", Mutates: true, Seed: admTimedSeed(admSeedScheduleWorkflow),
			MCPArgs: admArgs(map[string]any{"workflowName": admSchedWorkflow, "cronExpr": "0 3 * * *", "timezone": "UTC", "variables": `{"k":"v"}`, "enabled": true}),
			REST: admCall(post, "/schedules", map[string]any{
				"workflowName": admSchedWorkflow, "cronExpr": "0 3 * * *", "timezone": "UTC", "variables": map[string]any{"k": "v"}, "enabled": true,
			}),
			Volatile: []string{"/id", "/workflowId", "/createdAt", "/updatedAt"}, RawCheck: admCheckScheduleRaw},
		shapeCase{Tool: "schedule_create", Name: "invalid cron", Failure: true, Seed: admSeedScheduleWorkflow,
			MCPArgs: admArgs(map[string]any{"workflowName": admSchedWorkflow, "cronExpr": "not a cron"}),
			REST:    admCall(post, "/schedules", map[string]any{"workflowName": admSchedWorkflow, "cronExpr": "not a cron"})},

		// --- schedule_list ---
		shapeCase{Tool: "schedule_list", Name: "seeded", Seed: admSeedSchedules,
			MCPArgs: admArgs(nil), REST: admCall(get, "/schedules", nil)},
		shapeCase{Tool: "schedule_list", Name: "empty",
			MCPArgs: admArgs(nil), REST: admCall(get, "/schedules", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.Equal(t, map[string]any{"schedules": []any{}}, admBody(t, mcp))
			}},
		shapeCase{Tool: "schedule_list", Name: "non-owner sees none", Seed: admSeedSchedules, Ctx: admUserCtx,
			MCPArgs: admArgs(nil), REST: admCall(get, "/schedules", nil)},
		shapeCase{Tool: "schedule_list", Name: "negative offset", Failure: true,
			MCPArgs: admArgs(map[string]any{"offset": -1}), REST: admCall(get, "/schedules?offset=-1", nil)},

		// --- schedule_get ---
		shapeCase{Tool: "schedule_get", Name: "seeded", Seed: admSeedSchedules,
			MCPArgs: admArgs(map[string]any{"id": a}), REST: admCall(get, "/schedules/"+a, nil)},
		shapeCase{Tool: "schedule_get", Name: "unknown", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missing}), REST: admCall(get, "/schedules/"+missing, nil)},
		shapeCase{Tool: "schedule_get", Name: "non-owner is forbidden", Failure: true, Seed: admSeedSchedules, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"id": a}), REST: admCall(get, "/schedules/"+a, nil)},
		shapeCase{Tool: "schedule_get", Name: "malformed id", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": "not-a-uuid"}), REST: admCall(get, "/schedules/not-a-uuid", nil)},

		// --- schedule_update ---
		shapeCase{Tool: "schedule_update", Name: "change cron", Mutates: true, Seed: admTimedSeed(admSeedSchedules),
			MCPArgs:  admArgs(map[string]any{"id": a, "cronExpr": "0 4 * * *"}),
			REST:     admCall(put, "/schedules/"+a, map[string]any{"cronExpr": "0 4 * * *"}),
			Volatile: []string{"/createdAt", "/updatedAt"}, RawCheck: admCheckScheduleRaw},
		shapeCase{Tool: "schedule_update", Name: "invalid timezone", Failure: true, Seed: admSeedSchedules,
			MCPArgs: admArgs(map[string]any{"id": a, "timezone": "Mars/Olympus_Mons"}),
			REST:    admCall(put, "/schedules/"+a, map[string]any{"timezone": "Mars/Olympus_Mons"})},
		shapeCase{Tool: "schedule_update", Name: "unknown", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missing, "cronExpr": "0 4 * * *"}),
			REST:    admCall(put, "/schedules/"+missing, map[string]any{"cronExpr": "0 4 * * *"})},

		// --- schedule_delete ---
		shapeCase{Tool: "schedule_delete", Name: "delete", Mutates: true, Seed: admSeedSchedules,
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					remaining, err := o.Stack.scheduleSvc.List(o.Context)
					require.NoError(t, err)
					require.Len(t, remaining, 1)
					require.Equal(t, admScheduleB, remaining[0].ID, "only the selected schedule is deleted")
				}
			},
			MCPArgs: admArgs(map[string]any{"id": a}), REST: admCall(del, "/schedules/"+a+"?result=json", nil)},
		shapeCase{Tool: "schedule_delete", Name: "unknown", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missing}), REST: admCall(del, "/schedules/"+missing+"?result=json", nil)},

		// --- schedule_run_now ---
		shapeCase{Tool: "schedule_run_now", Name: "forced fire", Mutates: true, Seed: admSeedSchedules,
			MCPArgs:  admArgs(map[string]any{"id": a, "force": true}),
			REST:     admCall(post, "/schedules/"+a+"/run", map[string]any{"force": true}),
			Volatile: []string{"/instanceId"}, RawCheck: admCheckScheduleRunRaw},
		shapeCase{Tool: "schedule_run_now", Name: "non-owner is forbidden", Failure: true, Seed: admSeedSchedules, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"id": a}), REST: admCall(post, "/schedules/"+a+"/run", map[string]any{})},
		shapeCase{Tool: "schedule_run_now", Name: "unknown", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missing}), REST: admCall(post, "/schedules/"+missing+"/run", map[string]any{})},
	)

	for _, caller := range []struct {
		name string
		ctx  func(*testing.T, *domainStack) context.Context
	}{{"non-admin", admUserCtx}, {"no identity", admNoIdentity}} {
		for _, write := range []struct {
			tool, target string
			args, body   map[string]any
		}{
			{"system_settings_update", "/system/settings", map[string]any{"catalogUrl": 42}, map[string]any{"catalogUrl": 42}},
			{"system_update_queue_config", "/system/config/queue", map[string]any{"globalCap": "-1", "perUserCap": "2"}, map[string]any{"globalCap": -1, "perUserCap": 2}},
			{"system_update_teams_config", "/system/config/teams", map[string]any{"enabled": "yes"}, map[string]any{"enabled": "yes"}},
		} {
			registerShapeCases(shapeCase{Tool: write.tool, Name: caller.name + " plus invalid input", Failure: true, Ctx: caller.ctx, MCPArgs: admArgs(write.args), REST: admCall(put, write.target, write.body)})
		}
	}
	registerNoFailureCase("system_config", "REST GET /system/config has no failure response: the route is not admin-gated and failed queue counts degrade to 0 (unit: TestSystemConfig)")
	registerNoFailureCase("notification_unread_count", "REST GET /notifications/unread-count takes no input; its only failure is a repository error that no request can trigger on one surface (unit: TestNotificationUnreadCount)")
	registerNoFailureCase("notification_mark_read", "REST POST /notifications/mark-read takes no input; its only failure is a repository error that no request can trigger on one surface (unit: TestNotificationMarkRead)")
}

func TestMCPShapes_Admin(t *testing.T) {
	runShapeGroup(t,
		"system_settings_get", "system_settings_update", "system_config",
		"system_update_queue_config", "system_update_teams_config",
		"notification_list", "notification_unread_count", "notification_mark_read", "notification_dismiss",
		"workflow_stats",
		"token_create", "token_list", "token_revoke",
		"user_list", "user_set_role",
		"schedule_create", "schedule_list", "schedule_get", "schedule_update", "schedule_delete", "schedule_run_now",
	)
}
