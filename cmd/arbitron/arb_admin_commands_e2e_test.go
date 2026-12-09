package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/schedule"
)

const (
	cliKeyOne       = "sk-test-SYNTHETIC-0001"
	cliKeyTwo       = "sk-test-SYNTHETIC-0002"
	cliWebhookURL   = "https://example.invalid/webhook/SYNTHETIC-PW"
	cliWebhookToken = "SYNTHETIC-PW"
)

// requireNoArbSecret fails when any output contains the secret.
func requireNoArbSecret(t *testing.T, secret string, outputs ...string) {
	t.Helper()
	for _, out := range outputs {
		require.NotContains(t, out, secret, "a submitted secret reached arb's output")
	}
}

func TestArbConnectionLifecycleStoresSealedKey(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	keyFile := writeArbTempFile(t, "key.txt", cliKeyOne+"\n")
	extrasFile := writeArbTempFile(t, "extras.json", `{"app-name":"arb-cli"}`)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "connection", "create", "cli-conn",
		"--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1",
		"--api-key-file", keyFile, "--file", extrasFile)
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "connection_create", nil)
	require.Equal(t, map[string]any{
		"name": "cli-conn", "provider": "openrouter", "baseUrl": "https://openrouter.ai/api/v1",
		"apiKey": cliKeyOne, "extras": map[string]any{"app-name": "arb-cli"},
	}, arbBodyJSON(t, ex), "the trailing newline of the key file is trimmed")
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	requireNoArbSecret(t, cliKeyOne, stdout, stderr)
	key, err := srv.DS.connStore.Reveal(ctx, "cli-conn")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, key)
	conn, err := srv.DS.connStore.Get(ctx, "cli-conn")
	require.NoError(t, err)
	require.Equal(t, "openrouter", conn.Provider)
	require.Equal(t, "arb-cli", conn.Extras["app-name"])

	for _, args := range [][]string{{"connection", "list"}, {"connection", "get", "cli-conn"}} {
		srv.Reset()
		stdout, stderr, code = runArb(t, srv.URL, "", nil, args...)
		ex = srv.LastAPI(t)
		requireArbMirrorsREST(t, ex, stdout, stderr, code)
		require.Equal(t, arbcli.ExitOK, code)
		require.Contains(t, stdout, `"cli-conn"`)
		requireNoArbSecret(t, cliKeyOne, stdout, stderr)
	}
	requireArbBinding(t, ex, "connection_get", map[string]string{"name": "cli-conn"})

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "connection", "update", "cli-conn",
		"--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v2")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "connection_update", map[string]string{"name": "cli-conn"})
	_, hasKey := arbBodyJSON(t, ex)["apiKey"]
	require.False(t, hasKey, "an omitted key source sends no key")
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	key, err = srv.DS.connStore.Reveal(ctx, "cli-conn")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, key, "omitting the key preserves the stored key")
	conn, err = srv.DS.connStore.Get(ctx, "cli-conn")
	require.NoError(t, err)
	require.Equal(t, "https://openrouter.ai/api/v2", conn.BaseURL)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", map[string]string{"ARB_API_KEY": cliKeyTwo}, "connection", "update", "cli-conn",
		"--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v2")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	requireNoArbSecret(t, cliKeyTwo, stdout, stderr)
	key, err = srv.DS.connStore.Reveal(ctx, "cli-conn")
	require.NoError(t, err)
	require.Equal(t, cliKeyTwo, key, "ARB_API_KEY replaces the stored key")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "connection", "delete", "cli-conn")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "connection_delete", map[string]string{"name": "cli-conn"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	_, err = srv.DS.connStore.Get(ctx, "cli-conn")
	require.ErrorIs(t, err, provider.ErrConnectionNotFound)
}

func TestArbConnectionAPIKeySourcesAndPrecedence(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	base := []string{"--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1"}

	stdout, stderr, code := runArb(t, srv.URL, cliKeyOne+"\n", nil,
		append([]string{"connection", "create", "from-stdin", "--api-key-file", "-", "--quiet"}, base...)...)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, "from-stdin\n", stdout)
	requireNoArbSecret(t, cliKeyOne, stdout, stderr)
	key, err := srv.DS.connStore.Reveal(ctx, "from-stdin")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, key)

	stdout, stderr, code = runArb(t, srv.URL, "", map[string]string{"ARB_API_KEY": cliKeyTwo},
		append([]string{"connection", "create", "from-env"}, base...)...)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	requireNoArbSecret(t, cliKeyTwo, stdout, stderr)
	key, err = srv.DS.connStore.Reveal(ctx, "from-env")
	require.NoError(t, err)
	require.Equal(t, cliKeyTwo, key)

	stdout, stderr, code = runArb(t, srv.URL, "", map[string]string{"ARB_API_KEY": cliKeyTwo},
		append([]string{"connection", "create", "file-wins", "--api-key-file", writeArbTempFile(t, "k", cliKeyOne)}, base...)...)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	requireNoArbSecret(t, cliKeyOne, stdout, stderr)
	requireNoArbSecret(t, cliKeyTwo, stdout, stderr)
	key, err = srv.DS.connStore.Reveal(ctx, "file-wins")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, key, "an explicit key file wins over ARB_API_KEY")
}

func TestArbConnectionModelsUnknownConnectionIsNotFound(t *testing.T) {
	srv := startArbServer(t)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "connection", "models", "no-such-connection", "--limit", "1", "--offset", "0")

	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "connection_models", map[string]string{"name": "no-such-connection"})
	require.Equal(t, 404, ex.Status)
	require.Equal(t, arbcli.ExitNotFound, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

func TestArbAdminSecretValueFlagsAreRejected(t *testing.T) {
	srv := startArbServer(t)
	base := []string{"--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1"}
	cases := []struct {
		name   string
		stdin  string
		env    map[string]string
		args   []string
		secret string
	}{
		{"api key as a value flag", "", nil, append([]string{"connection", "create", "c1", "--api-key", cliKeyOne}, base...), cliKeyOne},
		{"api key as an = value flag", "", nil, append([]string{"connection", "create", "c1", "--api-key=" + cliKeyOne}, base...), cliKeyOne},
		{"webhook as a value flag", "", nil, []string{"system", "update-teams-config", "--webhook-url", cliWebhookURL}, cliWebhookToken},
		{"settings webhook as a value flag", "", nil, []string{"system", "settings", "update", "--teams-webhook-url", cliWebhookURL}, cliWebhookToken},
		{"extras as a value flag", "", nil, append([]string{"connection", "create", "c1", "--api-key-file", "-", "--extras", `{"secret-access-key":"SYNTHETIC-PW"}`}, base...), cliWebhookToken},
		{"missing required key", "", nil, append([]string{"connection", "create", "c1"}, base...), cliKeyOne},
		{"unreadable key file", "", nil, append([]string{"connection", "create", "c1", "--api-key-file", t.TempDir() + "/absent"}, base...), cliKeyOne},
		{"two stdin consumers", cliKeyOne, nil, append([]string{"connection", "create", "c1", "--api-key-file", "-", "--file", "-"}, base...), cliKeyOne},
		{"key file plus env still validates usage", "", map[string]string{"ARB_API_KEY": cliKeyTwo}, []string{"connection", "create", "--provider", "openrouter"}, cliKeyTwo},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, tc.stdin, tc.env, tc.args...)
			require.Equal(t, arbcli.ExitUsage, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
			requireNoArbSecret(t, tc.secret, stdout, stderr)
			requireNoArbRequests(t, srv)
		})
	}
}

func TestArbProfileLifecycleStoresTypedFields(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "profile", "create", "cli-chat", "--kind", "chat", "--model", "claude-sonnet-4-5", "--quiet")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "profile_create", nil)
	require.Equal(t, map[string]any{"alias": "cli-chat", "kind": "chat", "model": "claude-sonnet-4-5"}, arbBodyJSON(t, ex))
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, "cli-chat\n", stdout)
	p, err := srv.DS.profileSvc.Get(ctx, "cli-chat")
	require.NoError(t, err)
	require.Equal(t, "chat", string(p.Kind))
	require.Equal(t, "claude-sonnet-4-5", p.Model)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "profile", "create", "cli-agent", "--kind", "agent",
		"--model", "claude-sonnet-4-5", "--backend", "claude-code", "--allowed-tools", `["Read","Grep"]`)
	ex = srv.LastAPI(t)
	require.Equal(t, []any{"Read", "Grep"}, arbBodyJSON(t, ex)["allowedTools"])
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	p, err = srv.DS.profileSvc.Get(ctx, "cli-agent")
	require.NoError(t, err)
	require.Equal(t, []string{"Read", "Grep"}, p.AllowedTools)

	for _, args := range [][]string{{"profile", "list"}, {"profile", "get", "cli-agent"}} {
		srv.Reset()
		stdout, stderr, code = runArb(t, srv.URL, "", nil, args...)
		ex = srv.LastAPI(t)
		requireArbMirrorsREST(t, ex, stdout, stderr, code)
		require.Equal(t, arbcli.ExitOK, code)
		require.Contains(t, stdout, `"cli-agent"`)
	}
	requireArbBinding(t, ex, "profile_get", map[string]string{"alias": "cli-agent"})

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "profile", "update", "cli-agent",
		"--allowed-tools", `["Read"]`, "--revision", strconv.FormatInt(p.Revision, 10))
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "profile_update", map[string]string{"alias": "cli-agent"})
	require.Equal(t, map[string]any{"allowedTools": []any{"Read"}, "revision": float64(p.Revision)}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	updated, err := srv.DS.profileSvc.Get(ctx, "cli-agent")
	require.NoError(t, err)
	require.Equal(t, []string{"Read"}, updated.AllowedTools)
	require.Equal(t, "claude-sonnet-4-5", updated.Model, "omitted fields keep their stored values")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "profile", "update", "cli-agent",
		"--model", "claude-sonnet-4-5", "--revision", strconv.FormatInt(p.Revision, 10))
	ex = srv.LastAPI(t)
	require.Equal(t, 409, ex.Status, "a stale revision conflicts")
	require.Equal(t, arbcli.ExitRejected, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)

	// An optional object flag accepts null (phase 3 task 4 jsonValue): REST
	// receives "followTarget":null, which clears the follow target.
	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "profile", "update", "cli-agent", "--follow-target", "null")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "profile_update", map[string]string{"alias": "cli-agent"})
	require.Equal(t, map[string]any{"followTarget": nil}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	cleared, err := srv.DS.profileSvc.Get(ctx, "cli-agent")
	require.NoError(t, err)
	require.Nil(t, cleared.FollowTarget)
	require.Equal(t, []string{"Read"}, cleared.AllowedTools, "omitted fields keep their stored values")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "profile", "delete", "cli-chat")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "profile_delete", map[string]string{"alias": "cli-chat"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	_, err = srv.DS.profileSvc.Get(ctx, "cli-chat")
	require.Error(t, err, "the deleted profile is gone")
}

func TestArbProviderCatalogAndPolicyReads(t *testing.T) {
	srv := startArbServer(t)
	for _, tc := range []struct {
		args []string
		tool string
	}{
		{[]string{"provider", "capabilities"}, "provider_capabilities"},
		{[]string{"model-catalog", "list"}, "model_catalog_list"},
		{[]string{"model-identity-policy", "get"}, "model_identity_policy_get"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, "", nil, tc.args...)
			ex := srv.LastAPI(t)
			requireArbBinding(t, ex, tc.tool, nil)
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
			require.Equal(t, arbcli.ExitOK, code)
		})
	}

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "model-catalog", "list", "--limit", "2", "--offset", "0")
	ex := srv.LastAPI(t)
	require.Equal(t, "limit=2&offset=0", ex.RawQuery)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "model-catalog", "refresh")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "model_catalog_refresh", nil)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

func TestArbModelIdentityPolicyUpdateFromDocument(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	before, err := srv.DS.IdentityPolicy.ReadInternal(ctx)
	require.NoError(t, err)
	// A distinct nonempty policy proves that the file's rules reach storage,
	// rather than merely observing a revision bump for the existing rules.
	wantRules := []modelidentity.PatternRule{{Providers: []string{"openrouter"}, Tier: "arb-flash", Pattern: `deepseek-v([0-9]+)-flash`, VersionGroups: []int{1}}}
	require.NotEqual(t, before.Rules, wantRules)
	// Rule documents use REST's versionGroups, not MCP's version_groups.
	rules := []byte(`[{"providers":["openrouter"],"tier":"arb-flash","pattern":"deepseek-v([0-9]+)-flash","versionGroups":[1]}]`)
	rulesFile := writeArbTempFile(t, "rules.json", string(rules))
	revision := strconv.FormatInt(before.Revision, 10)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "model-identity-policy", "update", "--expected-revision", revision, "--file", rulesFile)
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "model_identity_policy_update", nil)
	body := arbBodyJSON(t, ex)
	require.Equal(t, float64(before.Revision), body["expectedRevision"])
	gotRules, err := json.Marshal(body["rules"])
	require.NoError(t, err)
	require.JSONEq(t, string(rules), string(gotRules))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	after, err := srv.DS.IdentityPolicy.ReadInternal(ctx)
	require.NoError(t, err)
	require.Equal(t, before.Revision+1, after.Revision)
	require.Equal(t, wantRules, after.Rules, "the full document reaches durable policy storage")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, string(rules), nil, "model-identity-policy", "update", "--expected-revision", revision, "--file", "-")
	ex = srv.LastAPI(t)
	require.Equal(t, 409, ex.Status, "the old revision is now stale")
	require.Equal(t, arbcli.ExitRejected, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

func TestArbSystemSettingsSecretSources(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	catalogURL := "https://catalog.example.invalid/models.json"

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "system", "settings", "update",
		"--catalog-url-file", writeArbTempFile(t, "catalog.txt", catalogURL+"\n"),
		"--teams-webhook-url-file", writeArbTempFile(t, "hook.txt", cliWebhookURL+"\n"))
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "system_settings_update", nil)
	require.Equal(t, map[string]any{"catalogUrl": catalogURL, "teamsWebhookUrl": cliWebhookURL}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	requireNoArbSecret(t, cliWebhookToken, stdout, stderr)
	values, err := srv.DS.SystemSettings.ReadInternal(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogURL, values.CatalogURL)
	require.Equal(t, cliWebhookURL, values.TeamsWebhookURL)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "system", "settings", "get")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "system_settings_get", nil)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	requireNoArbSecret(t, cliWebhookToken, stdout, stderr)

	srv.Reset()
	_, stderr, code = runArb(t, srv.URL, "", nil, "system", "settings", "update", "--teams-webhook-url-file", writeArbTempFile(t, "empty.txt", ""))
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, map[string]any{"teamsWebhookUrl": ""}, arbBodyJSON(t, srv.LastAPI(t)), "an empty file clears; the omitted catalog URL is not sent")
	values, err = srv.DS.SystemSettings.ReadInternal(ctx)
	require.NoError(t, err)
	require.Equal(t, "", values.TeamsWebhookURL)
	require.Equal(t, catalogURL, values.CatalogURL, "the omitted catalog URL is retained")

	// DEP-SECRET-OUTPUT (owner decision 2026-12-04): a catalog query token is
	// stored but never printed; the server redacts settings output.
	const catalogToken = "SYNTHETIC-CATALOG-TOKEN-0001"
	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "system", "settings", "update",
		"--catalog-url-file", writeArbTempFile(t, "catalog-tok.txt", catalogURL+"?token="+catalogToken+"\n"))
	require.Equal(t, arbcli.ExitOK, code, stderr)
	requireNoArbSecret(t, catalogToken, stdout, stderr)
	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "system", "settings", "get")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	requireNoArbSecret(t, catalogToken, stdout, stderr)
	values, err = srv.DS.SystemSettings.ReadInternal(ctx)
	require.NoError(t, err)
	require.Equal(t, catalogURL+"?token="+catalogToken, values.CatalogURL, "only output is redacted; input stays intact")
}

func TestArbTeamsWebhookFromSecretSourcesNeverEchoed(t *testing.T) {
	srv := startArbServer(t)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, cliWebhookURL+"\n", nil, "system", "update-teams-config", "--webhook-url-file", "-", "--enabled")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "system_update_teams_config", nil)
	require.Equal(t, map[string]any{"webhookUrl": cliWebhookURL, "enabled": true}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	requireNoArbSecret(t, cliWebhookToken, stdout, stderr)
	teams := srv.DS.settings.GetTeams()
	require.Equal(t, cliWebhookURL, teams.WebhookURL)
	require.True(t, teams.Enabled)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "system", "update-teams-config", "--enabled=false")
	ex = srv.LastAPI(t)
	require.Equal(t, map[string]any{"enabled": false}, arbBodyJSON(t, ex), "an omitted webhook source is not sent")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	requireNoArbSecret(t, cliWebhookToken, stdout, stderr)
	teams = srv.DS.settings.GetTeams()
	require.Equal(t, cliWebhookURL, teams.WebhookURL, "omitted keeps the stored webhook")
	require.False(t, teams.Enabled)

	srv.Reset()
	_, stderr, code = runArb(t, srv.URL, "\n", nil, "system", "update-teams-config", "--webhook-url-file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, "", srv.DS.settings.GetTeams().WebhookURL, "an empty secret clears the webhook")
}

func TestArbSystemQueueConfigSendsNumbers(t *testing.T) {
	srv := startArbServer(t)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "system", "update-queue-config", "--global-cap", "7", "--per-user-cap", "3")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "system_update_queue_config", nil)
	require.Equal(t, map[string]any{"globalCap": float64(7), "perUserCap": float64(3)}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "system", "config")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "system_config", nil)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	var cfg struct {
		Queue struct {
			GlobalCap  int `json:"globalCap"`
			PerUserCap int `json:"perUserCap"`
		} `json:"queue"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &cfg))
	require.Equal(t, 7, cfg.Queue.GlobalCap)
	require.Equal(t, 3, cfg.Queue.PerUserCap)
}

func TestArbNotificationCommands(t *testing.T) {
	srv := startArbServer(t)
	ctx := context.Background()
	runID := triggerCLIRun(t, srv, "--input", "topic=notify")
	notifID := uuid.New()
	now := time.Now().UTC()
	require.NoError(t, srv.DS.notifRepo.Create(ctx, &notification.Notification{
		ID: notifID, InstanceID: runID, WorkflowName: "cli-run", Type: notification.TypeFailed,
		CreatedAt: now, UpdatedAt: now,
	}))

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "notification", "list", "--dismissed=false", "--limit", "50")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "notification_list", nil)
	require.Equal(t, "dismissed=false&limit=50", ex.RawQuery)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	require.Contains(t, stdout, notifID.String())

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "notification", "unread-count")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "notification_unread_count", nil)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "notification", "dismiss", notifID.String())
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "notification_dismiss", map[string]string{"id": notifID.String()})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	dismissed := true
	rows, err := srv.DS.notifRepo.List(ctx, notification.ListFilters{Dismissed: &dismissed, Limit: 100})
	require.NoError(t, err)
	var found bool
	for _, n := range rows {
		found = found || n.ID == notifID
	}
	require.True(t, found, "the notification is stored as dismissed")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "notification", "mark-read")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "notification_mark_read", nil)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	unread, err := srv.DS.notifRepo.CountUnread(ctx, nil)
	require.NoError(t, err)
	require.Zero(t, unread)
}

func TestArbUserCommands(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	userID := uuid.New()
	require.NoError(t, srv.DS.userRepo.Create(ctx, &instance.User{ID: userID, Username: "cli-role-user", Role: identity.RoleUser}))

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "user", "list", "--limit", "10")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "user_list", nil)
	require.Equal(t, "limit=10", ex.RawQuery)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	require.Contains(t, stdout, localDefaultUser.String())

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "user", "set-role", userID.String(), "--role", "admin")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "user_set_role", map[string]string{"id": userID.String()})
	require.Equal(t, map[string]any{"role": "admin"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	stored, err := srv.DS.userRepo.GetByID(ctx, userID)
	require.NoError(t, err)
	require.Equal(t, identity.RoleAdmin, stored.Role, "set-role must change the durable user")
}

func TestArbScheduleCommands(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	_, stderr, code := runArb(t, srv.URL, cliRunManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "schedule", "create", "cli-run",
		"--cron-expr", "0 3 * * *", "--timezone", "UTC", "--input", "topic=nightly", "--enabled=false", "--quiet")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "schedule_create", nil)
	require.Equal(t, map[string]any{
		"workflowName": "cli-run", "cronExpr": "0 3 * * *", "timezone": "UTC",
		"variables": map[string]any{"topic": "nightly"}, "enabled": false,
	}, arbBodyJSON(t, ex))
	require.Equal(t, arbcli.ExitOK, code, stderr)
	id, err := uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err, "--quiet prints only the schedule id, got %q", stdout)
	s, err := srv.DS.scheduleSvc.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "cli-run", s.WorkflowName)
	require.Equal(t, "0 3 * * *", s.CronExpr)
	require.Equal(t, "nightly", s.Variables["topic"])
	require.False(t, s.Enabled)

	for _, tc := range []struct {
		args []string
		tool string
	}{
		{[]string{"schedule", "list", "--limit", "5"}, "schedule_list"},
		{[]string{"schedule", "get", id.String()}, "schedule_get"},
	} {
		srv.Reset()
		stdout, stderr, code = runArb(t, srv.URL, "", nil, tc.args...)
		ex = srv.LastAPI(t)
		requireArbMirrorsREST(t, ex, stdout, stderr, code)
		require.Equal(t, arbcli.ExitOK, code)
		require.Contains(t, stdout, id.String())
	}
	requireArbBinding(t, ex, "schedule_get", map[string]string{"id": id.String()})

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "schedule", "update", id.String(), "--cron-expr", "30 4 * * *")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "schedule_update", map[string]string{"id": id.String()})
	require.Equal(t, map[string]any{"cronExpr": "30 4 * * *"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	s, err = srv.DS.scheduleSvc.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "30 4 * * *", s.CronExpr)
	require.False(t, s.Enabled, "omitted --enabled leaves the schedule disabled")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "schedule", "run-now", id.String(), "--force")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "schedule_run_now", map[string]string{"id": id.String()})
	require.Equal(t, map[string]any{"force": true}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "schedule", "delete", id.String())
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "schedule_delete", map[string]string{"id": id.String()})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	_, err = srv.DS.scheduleSvc.Get(ctx, id)
	require.ErrorIs(t, err, schedule.ErrNotFound)
}

func TestArbAdminForbiddenAndUnauthenticated(t *testing.T) {
	viewer := identity.Identity{
		UserID: uuid.MustParse("00000000-0000-0000-0000-0000000000c3"), Username: "viewer",
		Role: identity.RoleUser, Departments: []string{"default"},
	}
	srv := startArbServerAs(t, &viewer)
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "system", "settings", "get")
	ex := srv.LastAPI(t)
	require.Equal(t, 403, ex.Status)
	require.Equal(t, arbcli.ExitAuth, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.NotEmpty(t, decodeArbError(t, stderr).Message, "the safe server message is kept")

	anon := startArbServerAs(t, nil)
	stdout, stderr, code = runArb(t, anon.URL, "", nil, "system", "settings", "get")
	ex = anon.LastAPI(t)
	require.Equal(t, 401, ex.Status)
	require.Equal(t, arbcli.ExitAuth, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

func TestArbAdminUsageErrorsSendNoRequest(t *testing.T) {
	srv := startArbServer(t)
	id := uuid.New().String()
	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"profile create without kind", "", []string{"profile", "create", "p1", "--model", "m"}},
		{"follow target not JSON", "", []string{"profile", "create", "p1", "--kind", "chat", "--follow-target", "{bad"}},
		{"allowed tools not JSON", "", []string{"profile", "create", "p1", "--kind", "agent", "--allowed-tools", "Read,Grep"}},
		{"revision not a number", "", []string{"profile", "update", "p1", "--revision", "two"}},
		{"policy rules not JSON", "[{", []string{"model-identity-policy", "update", "--expected-revision", "1", "--file", "-"}},
		{"policy without rules document", "", []string{"model-identity-policy", "update", "--expected-revision", "1"}},
		{"policy revision not a number", "[]", []string{"model-identity-policy", "update", "--expected-revision", "one", "--file", "-"}},
		{"queue cap not a number", "", []string{"system", "update-queue-config", "--global-cap", "seven", "--per-user-cap", "1"}},
		{"queue cap missing", "", []string{"system", "update-queue-config", "--global-cap", "7"}},
		{"enabled not a bool", "", []string{"system", "update-teams-config", "--enabled=maybe"}},
		{"dismissed not a bool", "", []string{"notification", "list", "--dismissed=sometimes"}},
		{"set-role without role", "", []string{"user", "set-role", id}},
		{"schedule create without cron", "", []string{"schedule", "create", "cli-run"}},
		{"schedule inputs json invalid", "", []string{"schedule", "create", "cli-run", "--cron-expr", "0 3 * * *", "--inputs-json", "{bad"}},
		{"negative list limit", "", []string{"connection", "list", "--limit", "-2"}},
		{"extras document invalid", "{bad", []string{"connection", "update", "c1", "--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1", "--file", "-"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, tc.stdin, nil, tc.args...)
			require.Equal(t, arbcli.ExitUsage, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
			requireNoArbRequests(t, srv)
		})
	}
}

// These list projections are intentionally exact: neither a nil array nor an
// empty body may replace the canonical REST value.
func TestArbAdminEmptyListsAndBeyondEndWindows(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	profiles, err := srv.DS.profileSvc.List(ctx)
	require.NoError(t, err)
	for _, p := range profiles {
		require.NoError(t, srv.DS.profileSvc.Delete(ctx, p.Alias))
	}
	for _, tc := range []struct {
		noun, want string
	}{
		{"connection", "[]\n"},
		{"profile", "[]\n"},
		{"schedule", "{\"schedules\":[]}\n"},
		{"notification", "{\"items\":[],\"hasMore\":false}\n"},
	} {
		for _, window := range [][]string{nil, {"--limit", "1", "--offset", "999"}} {
			t.Run(tc.noun+strings.Join(window, "_"), func(t *testing.T) {
				srv.Reset()
				stdout, stderr, code := runArb(t, srv.URL, "", nil, append([]string{tc.noun, "list"}, window...)...)
				requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
				require.Equal(t, tc.want, stdout)
			})
		}
	}

	// A window past a populated profile is empty too, not a null projection.
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "profile", "create", "quiet-alias", "--kind", "chat", "--model", "claude-sonnet-4-5", "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, "quiet-alias\n", stdout)
	stored, err := srv.DS.profileSvc.Get(ctx, "quiet-alias")
	require.NoError(t, err)
	require.Equal(t, stored.Alias+"\n", stdout)
	for _, args := range [][]string{{"profile", "get", stored.Alias}, {"profile", "list"}} {
		srv.Reset()
		stdout, stderr, code = runArb(t, srv.URL, "", nil, args...)
		requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
		require.Contains(t, stdout, `"alias":"quiet-alias"`)
	}
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "profile", "list", "--limit", "1", "--offset", "999")
	requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
	require.Equal(t, "[]\n", stdout)
}

func TestArbScheduleRunNowQuietFiredAndBusy(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	// A webhook waiter is controllably busy until explicitly cancelled; no
	// timing assumption about how long a transform run takes is involved.
	const manifest = `{"name":"cli-busy","inputs":[],"nodes":[{"id":"hold","type":"webhook_wait","entrypoint":true,"config":{}}],"edges":[]}`
	_, stderr, code := runArb(t, srv.URL, manifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "schedule", "create", "cli-busy", "--cron-expr", "0 3 * * *", "--enabled=false", "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	id, err := uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err)
	workflowName := "cli-busy"
	countRuns := func() int {
		rows, err := srv.DS.instanceRepo.List(ctx, instance.ListFilters{WorkflowName: &workflowName, Unconstrained: true})
		require.NoError(t, err)
		return len(rows)
	}
	require.Zero(t, countRuns())
	for _, quiet := range []bool{true, false} {
		args := []string{"schedule", "run-now", id.String(), "--force"}
		if quiet {
			args = append(args, "--quiet")
		}
		before := countRuns()
		srv.Reset()
		stdout, stderr, code = runArb(t, srv.URL, "", nil, args...)
		require.Equal(t, arbcli.ExitOK, code, stderr)
		ex := srv.LastAPI(t)
		requireArbBinding(t, ex, "schedule_run_now", map[string]string{"id": id.String()})
		var result struct {
			Fired      bool      `json:"fired"`
			InstanceID uuid.UUID `json:"instanceId"`
		}
		require.NoError(t, json.Unmarshal(ex.RespBody, &result))
		require.True(t, result.Fired)
		require.NotEqual(t, uuid.Nil, result.InstanceID)
		if quiet {
			require.Equal(t, result.InstanceID.String()+"\n", stdout)
		} else {
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
		}
		inst := waitArbInstanceState(t, srv.DS, result.InstanceID, instance.StateWaiting)
		require.Equal(t, "cli-busy", inst.WorkflowName)
		require.Equal(t, before+1, countRuns())
	}
	for _, quiet := range []bool{true, false} {
		args := []string{"schedule", "run-now", id.String()}
		if quiet {
			args = append(args, "--quiet")
		}
		before := countRuns()
		srv.Reset()
		stdout, stderr, code = runArb(t, srv.URL, "", nil, args...)
		require.Equal(t, arbcli.ExitOK, code, stderr)
		require.JSONEq(t, `{"fired":false}`, string(srv.LastAPI(t).RespBody))
		if quiet {
			require.Empty(t, stdout, "busy quiet result must print zero bytes")
		} else {
			requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
		}
		require.Equal(t, before, countRuns(), "coalescing must not create another run")
	}
}

func TestArbConnectionEmptyKeyPreservesLegacyAndNestedExtrasRejects(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	base := []string{"--provider", "openrouter", "--base-url", "https://example.invalid/v1"}
	_, stderr, code := runArb(t, srv.URL, cliKeyOne, nil, append([]string{"connection", "create", "keep-key", "--api-key-file", "-"}, base...)...)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "\n", nil, append([]string{"connection", "update", "keep-key", "--api-key-file", "-"}, base...)...)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, "", arbBodyJSON(t, srv.LastAPI(t))["apiKey"])
	requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
	key, err := srv.DS.connStore.Reveal(ctx, "keep-key")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, key, "legacy REST explicitly preserves an empty API key; CLI must not change it")

	// The CLI accepts a JSON object document; the REST boundary rejects nested
	// extras because the provider's extras type is map[string]string.
	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, `{"auth":{"secret-access-key":"SYNTHETIC-PW"}}`, nil,
		append([]string{"connection", "update", "keep-key", "--file", "-"}, base...)...)
	ex := srv.LastAPI(t)
	require.Equal(t, 400, ex.Status)
	require.Equal(t, arbcli.ExitRejected, code)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	requireNoArbSecret(t, cliWebhookToken, stdout, stderr)
	conn, err := srv.DS.connStore.Get(ctx, "keep-key")
	require.NoError(t, err)
	require.Empty(t, conn.Extras, "the rejected update must not persist extras")
	key, err = srv.DS.connStore.Reveal(ctx, "keep-key")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, key)
}

func TestArbConnectionSafeURLFileStoresOriginalAndRedacts(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	const sensitiveURL = "https://user:SYNTHETIC-PW@example.invalid/v1?token=SYNTHETIC-QUERY"
	for _, verb := range []string{"create", "update"} {
		t.Run(verb, func(t *testing.T) {
			srv.Reset()
			url := sensitiveURL
			if verb == "update" {
				url += "-UPDATED"
			}
			stdout, stderr, code := runArb(t, srv.URL, url+"\n", nil, "connection", verb, "safe-url",
				"--provider", "openrouter", "--base-url-file", "-", "--api-key-file", writeArbTempFile(t, "key", cliKeyOne))
			require.Equal(t, arbcli.ExitOK, code, stderr)
			ex := srv.LastAPI(t)
			require.Equal(t, url, arbBodyJSON(t, ex)["baseUrl"])
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
			for _, secret := range []string{url, cliWebhookToken, "SYNTHETIC-QUERY", cliKeyOne} {
				requireNoArbSecret(t, secret, stdout, stderr)
			}
			require.Contains(t, stdout, "example.invalid/v1")
			require.NotContains(t, stdout, "user:")
			conn, err := srv.DS.connStore.Get(ctx, "safe-url")
			require.NoError(t, err)
			require.Equal(t, url, conn.BaseURL, "safe input must not redact the stored URL")
			key, err := srv.DS.connStore.Reveal(ctx, "safe-url")
			require.NoError(t, err)
			require.Equal(t, cliKeyOne, key)
			var cipher, nonce []byte
			require.NoError(t, srv.DS.db.QueryRowContext(ctx, "SELECT api_key_cipher, api_key_nonce FROM connections WHERE name = ?", "safe-url").Scan(&cipher, &nonce))
			require.NotEmpty(t, cipher)
			require.NotEmpty(t, nonce)
			require.NotContains(t, string(cipher), cliKeyOne, "key must be sealed at rest")
		})
	}
	for _, args := range [][]string{
		{"--base-url", sensitiveURL},
		{"--base-url=" + sensitiveURL},
		{"--base-url", "https://example.invalid/v1", "--base-url-file", "-"},
		{"--base-url-file", "-", "--api-key-file", "-"},
	} {
		srv.Reset()
		stdout, stderr, code := runArb(t, srv.URL, sensitiveURL, map[string]string{"ARB_API_KEY": cliKeyOne},
			append([]string{"connection", "update", "safe-url", "--provider", "openrouter"}, args...)...)
		require.Equal(t, arbcli.ExitUsage, code, stderr)
		require.Empty(t, stdout)
		require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
		requireNoArbSecret(t, cliWebhookToken, stdout, stderr)
		requireNoArbSecret(t, "SYNTHETIC-QUERY", stdout, stderr)
		requireNoArbRequests(t, srv)
		conn, err := srv.DS.connStore.Get(ctx, "safe-url")
		require.NoError(t, err)
		require.Equal(t, sensitiveURL+"-UPDATED", conn.BaseURL, "local rejection must not write")
	}
}

func TestArbAdminCommandsMatchMCPSchema(t *testing.T) {
	requireArbCommandsMatchMCP(t,
		"connection_list", "connection_get", "connection_create", "connection_update", "connection_delete",
		"connection_models", "profile_list", "profile_get", "profile_create", "profile_update",
		"profile_delete", "provider_capabilities", "model_catalog_list", "model_catalog_refresh",
		"model_identity_policy_get", "model_identity_policy_update", "system_settings_get",
		"system_settings_update", "system_config", "system_update_queue_config",
		"system_update_teams_config", "notification_list", "notification_unread_count",
		"notification_mark_read", "notification_dismiss", "user_list", "user_set_role",
		"schedule_list", "schedule_get", "schedule_create", "schedule_update", "schedule_delete",
		"schedule_run_now",
	)
}
