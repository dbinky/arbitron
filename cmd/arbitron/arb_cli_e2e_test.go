package main

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
)

const arbSyntheticToken = "arb-tok-SYNTHETIC-0003"

// arbListGetCommands returns every command whose verb is list or get, in
// table order.
func arbListGetCommands() []string {
	var out []string
	for _, c := range arbcli.CommandTable() {
		if verb := c.Path[len(c.Path)-1]; verb == "list" || verb == "get" {
			out = append(out, strings.Join(c.Path, " "))
		}
	}
	return out
}

// arbSeedAcceptanceFixtures creates, through arb, one of everything a list or
// get command can read. It returns the positional arguments for each
// list/get command.
func arbSeedAcceptanceFixtures(t *testing.T, srv *arbServer) map[string][]string {
	t.Helper()
	createWorkflowViaArb(t, srv, "cli-wf")
	_, stderr, code := runArb(t, srv.URL, cliBranchesManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	_, stderr, code = runArb(t, srv.URL, cliFanoutGroup, nil, "workflow", "group", "upsert", "cli-branches", "fanout", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	run := triggerCLIRun(t, srv, "--input", "topic=acceptance").String()

	_, stderr, code = runArb(t, srv.URL, "", map[string]string{"ARB_API_KEY": cliKeyOne},
		"connection", "create", "cli-conn", "--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	_, stderr, code = runArb(t, srv.URL, "", nil, "profile", "create", "cli-chat", "--kind", "chat", "--model", "claude-sonnet-4-5")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	scheduleOut, stderr, code := runArb(t, srv.URL, "", nil, "schedule", "create", "cli-run",
		"--cron-expr", "0 3 * * *", "--timezone", "UTC", "--input", "topic=nightly", "--enabled=false", "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	scheduleID := strings.TrimSuffix(scheduleOut, "\n")
	_, err := uuid.Parse(scheduleID)
	require.NoError(t, err, "schedule create --quiet prints the id")

	return map[string][]string{
		"workflow list":             nil,
		"workflow get":              {"cli-wf"},
		"workflow files list":       {"cli-wf"},
		"workflow group get":        {"cli-branches", "fanout"},
		"instance list":             nil,
		"instance get":              {run},
		"trace get":                 {run},
		"variables get":             {run},
		"connection list":           nil,
		"connection get":            {"cli-conn"},
		"profile list":              nil,
		"profile get":               {"cli-chat"},
		"model-catalog list":        nil,
		"model-identity-policy get": nil,
		"system settings get":       nil,
		"notification list":         nil,
		"user list":                 nil,
		"schedule list":             nil,
		"schedule get":              {scheduleID},
	}
}

func TestArbAcceptanceHappyPath(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)

	// workflow create --file creates the workflow the server stores.
	path := writeArbTempFile(t, "cli-wf.json", cliManifest("cli-wf", "acceptance"))
	_, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "create", "--file", path)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	wf, err := srv.DS.workflowSvc.Load(adminCtxForLocalUser(t, srv.DS), "cli-wf")
	require.NoError(t, err)
	require.Equal(t, "acceptance", wf.Description)

	// list and get print REST's JSON values unchanged.
	for _, args := range [][]string{{"workflow", "list"}, {"workflow", "get", "cli-wf"}} {
		srv.Reset()
		stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)
		requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
		require.Equal(t, arbcli.ExitOK, code)
		require.Contains(t, stdout, `"cli-wf"`)
		require.Contains(t, stdout, `"acceptance"`)
		if args[1] == "get" {
			require.Contains(t, stdout, `"value":1.5`, "the manifest's numeric value keeps its lexeme")
		}
	}

	// instance trigger --quiet prints only the id of a stored instance.
	id := triggerCLIRun(t, srv, "--input", "topic=hello")
	_, err = srv.DS.instanceRepo.Get(adminCtxForLocalUser(t, srv.DS), id)
	require.NoError(t, err, "the printed id names a stored instance")

	// connection and profile create, list and get.
	_, stderr, code = runArb(t, srv.URL, "", map[string]string{"ARB_API_KEY": cliKeyOne},
		"connection", "create", "cli-conn", "--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	_, stderr, code = runArb(t, srv.URL, "", nil, "profile", "create", "cli-chat", "--kind", "chat", "--model", "claude-sonnet-4-5")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"connection", "list"}, `"cli-conn"`},
		{[]string{"connection", "get", "cli-conn"}, `"cli-conn"`},
		{[]string{"profile", "list"}, `"cli-chat"`},
		{[]string{"profile", "get", "cli-chat"}, `"cli-chat"`},
	} {
		srv.Reset()
		stdout, stderr, code := runArb(t, srv.URL, "", nil, c.args...)
		requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
		require.Equal(t, arbcli.ExitOK, code, strings.Join(c.args, " "))
		require.Contains(t, stdout, c.want)
		requireNoArbSecret(t, cliKeyOne, stdout, stderr)
	}

	// interactive history prints the stored conversation.
	waiting, _ := seedInteractiveWait(t, srv.DS)
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "history", waiting.String())
	requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	require.Contains(t, stdout, "Only the synthetic fixture.")
}

func TestArbAcceptanceTerminalVersusPipedOutput(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")

	srv.Reset()
	piped, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "get", "cli-wf")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	rest := srv.LastAPI(t).RespBody
	require.Equal(t, arbCompactJSON(t, rest)+"\n", piped, "piped output is REST's value, compact, one line")

	terminal, stderr, code := runArbTerminal(t, srv.URL, "workflow", "get", "cli-wf")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.NotEqual(t, piped, terminal)
	require.Greater(t, strings.Count(terminal, "\n"), 1, "terminal output is re-indented")
	require.Equal(t, arbCompactJSON(t, []byte(piped)), arbCompactJSON(t, []byte(terminal)), "same JSON value either way")

	// An empty list renders as REST returns it.
	srv.Reset()
	empty, stderr, code := runArb(t, srv.URL, "", nil, "notification", "list")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, arbCompactJSON(t, srv.LastAPI(t).RespBody)+"\n", empty)
}

func TestArbAcceptanceTableOnEveryListAndGet(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)
	fixtures := arbSeedAcceptanceFixtures(t, srv)

	listGet := arbListGetCommands()
	covered := make([]string, 0, len(fixtures))
	for path := range fixtures {
		covered = append(covered, path)
	}
	sorted := append([]string(nil), listGet...)
	sort.Strings(sorted)
	sort.Strings(covered)
	require.Equal(t, sorted, covered, "every list/get command needs a fixture here, and every fixture a command")
	t.Logf("--table checked on %d list/get commands", len(listGet))

	for _, path := range listGet {
		srv.Reset()
		args := append(strings.Fields(path), fixtures[path]...)
		args = append(args, "--table")
		stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)
		require.Equal(t, arbcli.ExitOK, code, "%s --table: %s", path, stderr)
		require.Empty(t, stderr, path)
		api := srv.API()
		require.Len(t, api, 1, "%s sends exactly one API request", path)
		body := strings.TrimSpace(string(api[0].RespBody))
		if body != "[]" && body != "{}" && body != "null" {
			require.NotEmpty(t, strings.TrimSpace(stdout), "%s --table printed nothing for %s", path, body)
			require.False(t, json.Valid([]byte(stdout)), "%s --table printed JSON instead of a table", path)
		}
	}
}

func TestArbAcceptanceErrorStatusMatrix(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")
	_, stderr, code := runArb(t, srv.URL, cliRunManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)

	viewer := identity.Identity{
		UserID: uuid.MustParse("00000000-0000-0000-0000-0000000000c4"), Username: "viewer",
		Role: identity.RoleUser, Departments: []string{"default"},
	}
	forbidden := startArbServerAs(t, &viewer)
	anonymousDS, workspace := bootGroupAuthoringStack(t)
	deps := anonymousDS.httpDeps()
	deps.Auth = adapthttp.NewAuthMiddleware(identity.ModeOrg, "session", anonymousDS.sessionRepo, anonymousDS.tokenRepo, anonymousDS.userRepo, anonymousDS.groupCfg)
	t.Cleanup(deps.Auth.Stop)
	anonymous := serveArbRouter(t, anonymousDS, workspace, adapthttp.NewRouterFromDeps(deps))

	cases := []struct {
		name   string
		srv    *arbServer
		stdin  string
		args   []string
		status int
		exit   int
	}{
		{"404 not found", srv, "", []string{"workflow", "get", "no-such-workflow"}, 404, arbcli.ExitNotFound},
		{"409 conflict", srv, cliManifest("cli-wf", "again"), []string{"workflow", "create", "--file", "-"}, 409, arbcli.ExitRejected},
		{"400 bad request", srv, "", []string{"instance", "trigger", "cli-run"}, 400, arbcli.ExitRejected},
		{"403 forbidden", forbidden, "", []string{"system", "settings", "get"}, 403, arbcli.ExitAuth},
		{"401 unauthenticated", anonymous, "", []string{"workflow", "list"}, 401, arbcli.ExitAuth},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.srv.Reset()
			stdout, stderr, code := runArb(t, c.srv.URL, c.stdin, map[string]string{"ARB_TOKEN": arbSyntheticToken}, c.args...)
			var ex arbExchange
			if c.status == 401 {
				all := c.srv.All()
				require.Len(t, all, 1, "authentication rejects the initial health handshake")
				ex = all[0]
				require.Equal(t, "/api/v1/health", ex.Path)
			} else {
				ex = c.srv.LastAPI(t)
			}
			require.Equal(t, c.status, ex.Status, "the real handler answered %d", ex.Status)
			require.Equal(t, c.exit, code)
			require.Empty(t, stdout)
			env := decodeArbError(t, stderr)
			require.Equal(t, c.status, env.Status)
			require.NotEmpty(t, env.Code)
			require.NotEmpty(t, env.Message, "a safe diagnostic is kept")
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
			requireNoArbSecret(t, arbSyntheticToken, stdout, stderr)
		})
	}
}

func TestArbAcceptanceUsageErrorsSendZeroRequests(t *testing.T) {
	srv := startArbServer(t)
	missing := filepath.Join(t.TempDir(), "missing.json")
	conn := []string{"connection", "create", "c1", "--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1"}
	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"unknown command", "", []string{"workflow", "frobnicate"}},
		{"unknown flag", "", []string{"workflow", "list", "--nope"}},
		{"missing positional", "", []string{"workflow", "get"}},
		{"too many positionals", "", []string{"workflow", "get", "a", "b"}},
		{"api key as a value flag", "", append(append([]string{}, conn...), "--api-key", cliKeyOne)},
		{"quiet with table", "", []string{"instance", "trigger", "cli-run", "--quiet", "--table"}},
		{"limit not an integer", "", []string{"workflow", "list", "--limit", "ten"}},
		{"document file missing", "", []string{"workflow", "create", "--file", missing}},
		{"document not JSON", "{not json", []string{"workflow", "create", "--file", "-"}},
		{"secret file missing", "", append(append([]string{}, conn...), "--api-key-file", missing)},
		{"two stdin consumers", cliKeyOne, append(append([]string{}, conn...), "--api-key-file", "-", "--file", "-")},
		{"time not RFC 3339", "", []string{"workflow", "stats", "cli-wf", "--from", "yesterday"}},
		{"inputs-json not JSON", "", []string{"instance", "trigger", "cli-run", "--inputs-json", "{bad"}},
		{"input without =", "", []string{"instance", "trigger", "cli-run", "--input", "topic"}},
		{"CA file missing", "", []string{"--ca-cert", missing, "workflow", "list"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, c.stdin, nil, c.args...)
			require.Equal(t, arbcli.ExitUsage, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
			requireNoArbRequests(t, srv)
			requireNoArbSecret(t, cliKeyOne, stdout, stderr)
		})
	}
}

func TestArbAcceptanceSecretsNeverReachOutput(t *testing.T) {
	pinSinkRootEnv(t)
	// No command exposes a secret-bearing value flag.
	forbiddenFlags := map[string]bool{
		"api-key": true, "token": true, "password": true, "secret": true, "extras": true,
		"webhook-url": true, "teams-webhook-url": true, "catalog-url": true,
	}
	for _, c := range arbcli.CommandTable() {
		for _, a := range c.Args {
			for _, f := range arbcli.DerivedFlags(a) {
				require.False(t, forbiddenFlags[f.Name], "%s has secret value flag --%s", strings.Join(c.Path, " "), f.Name)
			}
		}
	}

	srv := startArbServer(t)
	env := map[string]string{"ARB_TOKEN": arbSyntheticToken, "ARB_API_KEY": cliKeyTwo}
	keyFile := writeArbTempFile(t, "key.txt", cliKeyOne+"\n")
	webhookFile := writeArbTempFile(t, "webhook.txt", cliWebhookURL+"\n")
	base := []string{"--provider", "openrouter", "--base-url", "https://openrouter.ai/api/v1"}

	var outputs []string
	run := func(wantExit int, stdin string, args ...string) {
		t.Helper()
		stdout, stderr, code := runArb(t, srv.URL, stdin, env, args...)
		require.Equal(t, wantExit, code, "%v: %s", args, stderr)
		outputs = append(outputs, stdout, stderr)
	}
	run(arbcli.ExitOK, "", append([]string{"connection", "create", "from-env"}, base...)...)
	run(arbcli.ExitOK, "", append([]string{"connection", "create", "from-file", "--api-key-file", keyFile}, base...)...)
	run(arbcli.ExitOK, cliKeyOne, append([]string{"connection", "update", "from-env", "--api-key-file", "-"}, base...)...)
	run(arbcli.ExitOK, "", "connection", "get", "from-env")
	run(arbcli.ExitOK, "", "connection", "list")
	run(arbcli.ExitOK, "", "system", "update-teams-config", "--webhook-url-file", webhookFile, "--enabled")
	run(arbcli.ExitOK, "", "system", "settings", "get")
	run(arbcli.ExitNotFound, "", "connection", "get", "no-such-connection")
	run(arbcli.ExitUsage, "", append([]string{"connection", "create", "flagged", "--api-key", cliKeyOne}, base...)...)

	sealed, err := srv.DS.connStore.Reveal(adminCtxForLocalUser(t, srv.DS), "from-env")
	require.NoError(t, err)
	require.Equal(t, cliKeyOne, sealed, "the secrets were really sent: the update stored the stdin key")
	for _, secret := range []string{arbSyntheticToken, cliKeyOne, cliKeyTwo, cliWebhookToken} {
		requireNoArbSecret(t, secret, outputs...)
	}
}
