package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/workflow"
)

const secondFamilyMessage = "needs a judge from a second family; add a connection for one"

func readinessTransform(name string) *workflow.Workflow {
	return &workflow.Workflow{Name: name, Description: "readiness", Nodes: []workflow.Node{{
		ID: "set", Type: workflow.NodeTypeTransform, Entrypoint: true,
		Config: workflow.NodeConfig{Operations: []workflow.Operation{{Variable: "ok", Operation: "set", Value: true}}},
	}}}
}

func instanceRows(t *testing.T, ds *domainStack) int {
	t.Helper()
	var n int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM instances`).Scan(&n))
	return n
}

// restTrigger drives the registered REST trigger route.
func restTrigger(t *testing.T, router http.Handler, ctx context.Context, name string) (int, map[string]string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/"+name+"/trigger", strings.NewReader(`{}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var body map[string]any
	require.NoErrorf(t, json.Unmarshal(rec.Body.Bytes(), &body), "body: %s", rec.Body.String())
	out := map[string]string{}
	for k, v := range body {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return rec.Code, out
}

type readinessToolError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func toolError(t *testing.T, res *gomcp.CallToolResult) readinessToolError {
	t.Helper()
	require.True(t, res.IsError, "expected a tool error, got %s", mcpText(t, res))
	var out readinessToolError
	require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &out))
	return out
}

func TestProfileReadiness_Root(t *testing.T) {
	t.Run("one_family_start", func(t *testing.T) {
		// Built before the test HOME replaces the module cache.
		arbBin := buildArbBinary(t)
		configPath := keyFreeConfigRoot(t)
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err)
		ephemeralMasterKey(t)
		t.Setenv("ARBITRON_SAMPLES_SEED", "false")
		useFakeClaude(t)

		ctx := context.Background()
		ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(ctx) })
		require.NoError(t, ds.Start(ctx))
		for _, bundled := range provider.BundledDefaults() {
			// The shipped catalog resolves the Anthropic defaults; the judge
			// defaults follow an openai tier this fixture does not serve.
			if bundled.FollowTarget == nil || bundled.FollowTarget.Provider != "anthropic" {
				continue
			}
			waitProfileStored(t, ds, bundled.Alias)
		}
		admin := adminCtxForLocalUser(t, ds)

		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Shared(), "ARB-baseline", readinessTransform("ARB-baseline")))
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Private(localDefaultUser), "ARB-gate-smoke", readinessTransform("ARB-gate-smoke")))

		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Shared(), "ARB-hidden", readinessTransform("ARB-hidden")))
		require.NoError(t, ds.publishedRepo.Upsert(admin, "ARB-hidden", localDefaultUser, "ARB-hidden", workflow.VisibilityDepartment, "engineering"))
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Private(localDefaultUser), "baseline-copy", readinessTransform("baseline-copy")))
		stage := &workflow.Workflow{Name: "stage", Description: "readiness", Nodes: []workflow.Node{{
			ID: "call", Type: workflow.NodeTypeLLMCall, Entrypoint: true,
			Config: workflow.NodeConfig{ModelProfile: "default-chat", TemplateFile: "templates/p.md"},
		}}}
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Private(localDefaultUser), "stage", stage))
		require.NoError(t, ds.workflowRepo.WriteFile(admin, workflow.Private(localDefaultUser), "stage", "templates/p.md", []byte("hello")))
		// A legacy folder whose manifest carries a different label. It is
		// registered under its folder name and relabelled on disk afterwards,
		// as an install that predates the registry holds it.
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Shared(), "ARB-legacy", readinessTransform("ARB-legacy")))
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Private(localDefaultUser), "renamed-copy", readinessTransform("renamed-copy")))
		require.NoError(t, ds.workflowSvc.BackfillRegistry(admin))
		legacy, err := json.Marshal(readinessTransform("legacy-label"))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("ARBITRON_WORKSPACE_PATH"), "shared", "ARB-legacy", "workflow.json"), legacy, 0o600))
		// The reverse legacy shape: a folder renamed away from the prefix keeps
		// an embedded ARB- manifest label, but is addressed by its folder name.
		renamed, err := json.Marshal(readinessTransform("ARB-embedded"))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("ARBITRON_WORKSPACE_PATH"), "users", localDefaultUser.String(), "renamed-copy", "workflow.json"), renamed, 0o600))

		router := adapthttp.NewRouterFromDeps(ds.httpDeps())
		server := httptest.NewServer(router)
		t.Cleanup(server.Close)
		mcpSrv := newMCPServer(ds)

		assertRefused := func(name string) {
			t.Helper()
			before := instanceRows(t, ds)

			status, body := restTrigger(t, router, ctx, name)
			assert.Equal(t, http.StatusConflict, status, "REST %s", name)
			assert.Equal(t, "CONFLICT", body["code"], "REST %s", name)
			assert.Equal(t, secondFamilyMessage, body["error"], "REST %s", name)

			res := callMCPTool(t, mcpSrv, admin, "instance_trigger", map[string]any{"workflowName": name})
			if assert.True(t, res.IsError, "MCP %s: %s", name, mcpText(t, res)) {
				got := toolError(t, res)
				assert.Equal(t, "CONFLICT", got.Error.Code, "MCP %s", name)
				assert.Equal(t, secondFamilyMessage, got.Error.Message, "MCP %s", name)
			}

			stdout, stderr, code := arbRunBinary(t, arbBin, map[string]string{"ARB_SERVER": server.URL}, "instance", "trigger", name)
			assert.Equal(t, 5, code, "arb %s: %s", name, stderr)
			assert.Empty(t, stdout, "arb %s", name)
			assert.JSONEq(t, `{"error":{"code":"CONFLICT","message":"`+secondFamilyMessage+`","status":409}}`, stderr, "arb %s", name)

			assert.Equal(t, before, instanceRows(t, ds), "a refused start of %s creates and queues nothing", name)
		}
		assertStarts := func(name string) {
			t.Helper()
			before := instanceRows(t, ds)
			status, body := restTrigger(t, router, ctx, name)
			assert.Contains(t, []int{http.StatusCreated, http.StatusAccepted}, status, "%s: %v", name, body)
			res := callMCPTool(t, mcpSrv, admin, "instance_trigger", map[string]any{"workflowName": name})
			assert.False(t, res.IsError, "MCP %s: %s", name, mcpText(t, res))
			assert.Equal(t, before+2, instanceRows(t, ds), "%s persists its runs", name)
		}

		assertRefused("ARB-baseline")
		assertRefused("ARB-gate-smoke")
		assertRefused("ARB-legacy")

		// The visibility boundary precedes the family refusal.
		outsider := identity.WithIdentity(ctx, identity.Identity{
			UserID: shapeUserID, Username: "outsider", Role: identity.RoleUser, Departments: []string{"default"},
		})
		open := shapeRouter(ds)
		status, body := restTrigger(t, open, outsider, "ARB-hidden")
		assert.Equal(t, http.StatusNotFound, status)
		assert.Equal(t, "NOT_FOUND", body["code"])
		assert.Equal(t, "NOT_FOUND", toolError(t, callMCPTool(t, mcpSrv, outsider, "instance_trigger", map[string]any{"workflowName": "ARB-hidden"})).Error.Code)

		// A renamed private copy and an ordinary stage pipeline start on one family.
		assertStarts("baseline-copy")
		assertStarts("renamed-copy")
		assertStarts("stage")

		// Another spelling of the same vendor is still one family.
		secretBytes := make([]byte, 16)
		_, err = rand.Read(secretBytes)
		require.NoError(t, err)
		secret := hex.EncodeToString(secretBytes)
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "router", Provider: "openrouter", BaseURL: "https://models.example.com/v1"}, secret))
		_, _, err = ds.profileSvc.Create(admin, provider.Profile{Alias: "prefixed", Kind: provider.ProfileKindChat,
			ConnectionRef: "router", SelectionMode: provider.SelectionPinned, Model: "anthropic/claude-sonnet-4-5-20250929"})
		require.NoError(t, err)
		assertRefused("ARB-baseline")

		// A second vendor whose connection is missing supplies no family.
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "second", Provider: "openrouter", BaseURL: "https://models.example.com/v1"}, secret))
		_, _, err = ds.profileSvc.Create(admin, provider.Profile{Alias: "unused-second", Kind: provider.ProfileKindChat,
			ConnectionRef: "second", SelectionMode: provider.SelectionPinned, Model: "deepseek/deepseek-v4.1-flash"})
		require.NoError(t, err)
		_, err = ds.db.Exec(`DELETE FROM connections WHERE name = 'second'`)
		require.NoError(t, err)
		assertRefused("ARB-baseline")
		assertRefused("ARB-gate-smoke")

		// Restoring the connection through the service clears the refusal live.
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "second", Provider: "openrouter", BaseURL: "https://models.example.com/v1"}, secret))
		assertStarts("ARB-baseline")
		assertStarts("ARB-gate-smoke")
	})
	t.Run("rerun_and_run_now", func(t *testing.T) {
		configPath := keyFreeConfigRoot(t)
		ephemeralMasterKey(t)
		t.Setenv("ARBITRON_SAMPLES_SEED", "false")
		useFakeClaude(t)

		ctx := context.Background()
		ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(ctx) })
		require.NoError(t, ds.Start(ctx))
		for _, bundled := range provider.BundledDefaults() {
			// The shipped catalog resolves the Anthropic defaults; the judge
			// defaults follow an openai tier this fixture does not serve.
			if bundled.FollowTarget == nil || bundled.FollowTarget.Provider != "anthropic" {
				continue
			}
			waitProfileStored(t, ds, bundled.Alias)
		}
		admin := adminCtxForLocalUser(t, ds)
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Shared(), "ARB-baseline", readinessTransform("ARB-baseline")))
		require.NoError(t, ds.workflowSvc.BackfillRegistry(admin))

		router := adapthttp.NewRouterFromDeps(ds.httpDeps())
		mcpSrv := newMCPServer(ds)

		// A second family lets the prior run happen.
		secretBytes := make([]byte, 16)
		_, err = rand.Read(secretBytes)
		require.NoError(t, err)
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "second", Provider: "openrouter", BaseURL: "https://models.example.com/v1"}, hex.EncodeToString(secretBytes)))
		_, _, err = ds.profileSvc.Create(admin, provider.Profile{Alias: "second-judge", Kind: provider.ProfileKindChat,
			ConnectionRef: "second", SelectionMode: provider.SelectionPinned, Model: "deepseek/deepseek-v4.1-flash"})
		require.NoError(t, err)

		priorID, _, err := ds.eng.Trigger(admin, "ARB-baseline", map[string]any{}, "normal")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			inst, err := ds.instanceRepo.Get(ctx, priorID)
			return err == nil && inst.State == instance.StateCompleted
		}, 30*time.Second, 20*time.Millisecond, "the prior run completes")
		sched, err := ds.scheduleSvc.Create(admin, schedule.CreateInput{
			WorkflowName: "ARB-baseline", CronExpr: "0 0 1 1 *", Enabled: true,
		})
		require.NoError(t, err)

		// Back to one family.
		_, err = ds.db.Exec(`DELETE FROM connections WHERE name = 'second'`)
		require.NoError(t, err)
		before := instanceRows(t, ds)

		for _, op := range []struct {
			path, tool string
			id         uuid.UUID
		}{
			{"/api/v1/instances/" + priorID.String() + "/rerun", "instance_rerun", priorID},
			{"/api/v1/schedules/" + sched.ID.String() + "/run", "schedule_run_now", sched.ID},
		} {
			rec := apiCall(t, router, http.MethodPost, op.path, nil)
			assert.Equal(t, http.StatusConflict, rec.Code, "REST %s: %s", op.tool, rec.Body.String())
			// These routes keep their own error text, which carries 0086's message.
			body := apiJSON[map[string]string](t, rec)
			assert.Equal(t, "CONFLICT", body["code"], "REST %s", op.tool)
			assert.Contains(t, body["error"], secondFamilyMessage, "REST %s", op.tool)

			res := callMCPTool(t, mcpSrv, admin, op.tool, map[string]any{"id": op.id.String()})
			if assert.True(t, res.IsError, "MCP %s: %s", op.tool, mcpText(t, res)) {
				got := toolError(t, res)
				assert.Equal(t, "CONFLICT", got.Error.Code, "MCP %s", op.tool)
				assert.Contains(t, got.Error.Message, secondFamilyMessage, "MCP %s", op.tool)
			}
			assert.Equal(t, before, instanceRows(t, ds), "a refused %s creates and queues nothing", op.tool)
		}
	})
	t.Run("validation", func(t *testing.T) {
		configPath := prepareRootDB(t, `profiles:
  - alias: "rescue"
    kind: "agent"
    backend: "claude-code"
    connectionref: "absent-login"
    selection_mode: "following"
    follow_target: { provider: "anthropic", tier: "opus" }
`, false, nil)
		ephemeralMasterKey(t)
		catalog := &shippedCatalog{down: true, ticks: make(chan time.Time)}
		ds := bootRootAt(t, configPath, catalog)
		admin := adminCtxForLocalUser(t, ds)

		for _, alias := range []string{"default-chat", "reviewer"} {
			_, pending := rootPendingProfile(t, ds, alias)
			require.True(t, pending, "%s is journaled", alias)
			_, err := rootProfile(t, ds, alias)
			require.ErrorIs(t, err, provider.ErrProfileNotFound, "%s has no stored profile", alias)
		}

		secretBytes := make([]byte, 16)
		_, err := rand.Read(secretBytes)
		require.NoError(t, err)
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "gone", Provider: "openrouter", BaseURL: "https://models.example.com/v1"}, hex.EncodeToString(secretBytes)))
		_, _, err = ds.profileSvc.Create(admin, provider.Profile{Alias: "local-missing", Kind: provider.ProfileKindChat,
			ConnectionRef: "gone", SelectionMode: provider.SelectionPinned, Model: "deepseek/deepseek-v4.1-flash"})
		require.NoError(t, err)
		_, err = ds.db.Exec(`DELETE FROM connections WHERE name = 'gone'`)
		require.NoError(t, err)

		node := func(id string, typ workflow.NodeType, alias string) workflow.Node {
			return workflow.Node{ID: id, Type: typ, Config: workflow.NodeConfig{ModelProfile: alias}}
		}
		group := func(id, resolver string) workflow.Node {
			return workflow.Node{ID: id, Type: workflow.NodeTypeParallelGroup, Config: workflow.NodeConfig{
				Group: &workflow.GroupConfig{ResolverProfile: resolver}}}
		}
		set := readinessTransform("x").Nodes[0]
		wf := &workflow.Workflow{Name: "readiness", Description: "readiness", Nodes: []workflow.Node{
			set,
			node("chat", workflow.NodeTypeLLMCall, "default-chat"),
			node("agent", workflow.NodeTypeAgentCall, "planner"),
			node("review", workflow.NodeTypeAgentCall, "reviewer"),
			node("talk", workflow.NodeTypeInteractiveLLM, "assessor"),
			node("pair", workflow.NodeTypeInteractiveAgent, "interviewer"),
			node("spawn", workflow.NodeTypeSpawnWorkflow, "default-chat"),
			node("spawn-mapped", workflow.NodeTypeSpawnWorkflow, ""),
			node("unknown", workflow.NodeTypeLLMCall, "no-such-alias"),
			node("local", workflow.NodeTypeLLMCall, "local-missing"),
			node("override", workflow.NodeTypeAgentCall, "rescue"),
			// An agent profile on a chat node. It must not be an alias that has to
			// publish below: this use gives the alias a route it cannot prove.
			node("wrong-kind", workflow.NodeTypeLLMCall, "toil"),
			group("group", "coder"),
			group("group-unknown", "no-such-resolver"),
		}}
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Private(localDefaultUser), "readiness", wf))
		// Valid but for its pending default, so valid=false can only come from it.
		pendingOnly := &workflow.Workflow{Name: "pending-only", Description: "readiness", Nodes: []workflow.Node{{
			ID: "call", Type: workflow.NodeTypeLLMCall, Entrypoint: true,
			Config: workflow.NodeConfig{ModelProfile: "default-chat", TemplateFile: "templates/p.md"},
		}}}
		require.NoError(t, ds.workflowRepo.Create(admin, workflow.Private(localDefaultUser), "pending-only", pendingOnly))
		require.NoError(t, ds.workflowRepo.WriteFile(admin, workflow.Private(localDefaultUser), "pending-only", "templates/p.md", []byte("hello")))

		router := adapthttp.NewRouterFromDeps(ds.httpDeps())
		mcpSrv := newMCPServer(ds)
		argvLog := filepath.Join(filepath.Dir(os.Getenv("ARBITRON_LLM_BINARYPATH")), "argv")
		providerCalls := func() string {
			b, err := os.ReadFile(argvLog)
			if !os.IsNotExist(err) {
				require.NoError(t, err)
			}
			return string(b)
		}

		type finding struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			NodeID  string `json:"nodeId"`
		}
		type result struct {
			Valid  bool      `json:"valid"`
			Errors []finding `json:"errors"`
		}
		validateNamed := func(name string) result {
			t.Helper()
			fetched, calls := catalog.fetched(), providerCalls()
			rec := apiCall(t, router, http.MethodPost, "/api/v1/workflows/"+name+"/validate", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			res := callMCPTool(t, mcpSrv, admin, "workflow_validate", map[string]any{"name": name})
			require.False(t, res.IsError, mcpText(t, res))
			assert.JSONEq(t, rec.Body.String(), mcpText(t, res), "REST and MCP agree")
			assert.Equal(t, fetched, catalog.fetched(), "validation fetches no catalog")
			assert.Equal(t, calls, providerCalls(), "validation calls no provider")
			return apiJSON[result](t, rec)
		}
		validate := func() result {
			t.Helper()
			return validateNamed("readiness")
		}
		// readiness lists the profile findings of one node.
		readiness := func(r result, nodeID string) []finding {
			var out []finding
			for _, f := range r.Errors {
				if f.NodeID == nodeID && (strings.Contains(f.Code, "PROFILE") || f.Code == "UNKNOWN_CONNECTION") {
					out = append(out, f)
				}
			}
			return out
		}
		notRunnable := func(nodeID, alias string) finding {
			return finding{Code: "PROFILE_NOT_RUNNABLE", NodeID: nodeID, Message: "profile " + alias +
				" is defined but not runnable: no model of anthropic could be resolved; sign in to that vendor or add a connection for it"}
		}
		needs := func(nodeID, alias, conn string) finding {
			return finding{Code: "UNKNOWN_CONNECTION", NodeID: nodeID, Message: "profile " + alias + " needs a connection named " + conn}
		}

		only := validateNamed("pending-only")
		assert.False(t, only.Valid)
		assert.Equal(t, []finding{notRunnable("call", "default-chat")}, only.Errors)

		got := validate()
		assert.False(t, got.Valid)
		for nodeID, alias := range map[string]string{"chat": "default-chat", "agent": "planner", "review": "reviewer",
			"talk": "assessor", "pair": "interviewer", "spawn": "default-chat", "group": "coder"} {
			assert.Equal(t, []finding{notRunnable(nodeID, alias)}, readiness(got, nodeID), nodeID)
		}
		assert.Empty(t, readiness(got, "set"))
		assert.Empty(t, readiness(got, "spawn-mapped"))
		if f := readiness(got, "unknown"); assert.Len(t, f, 1) {
			assert.Equal(t, "UNKNOWN_PROFILE", f[0].Code)
		}
		if f := readiness(got, "group-unknown"); assert.Len(t, f, 1) {
			assert.Equal(t, "GROUP_UNKNOWN_RESOLVER_PROFILE", f[0].Code)
		}
		assert.Equal(t, []finding{needs("local", "local-missing", "gone")}, readiness(got, "local"))
		assert.Equal(t, []finding{needs("override", "rescue", "absent-login")}, readiness(got, "override"))
		if f := readiness(got, "wrong-kind"); assert.Len(t, f, 2, "the pending definition's kind is checked") {
			assert.Equal(t, "PROFILE_KIND_MISMATCH", f[0].Code)
			assert.Equal(t, notRunnable("wrong-kind", "toil"), f[1])
		}

		// Restoring the named connection clears its finding live. It also lets the
		// refresh below run: a stored profile with a dangling connection leaves the
		// execution-path inventory incomplete, so no pending seed can be proved.
		require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "gone", Provider: "openrouter", BaseURL: "https://models.example.com/v1"}, hex.EncodeToString(secretBytes)))
		assert.Empty(t, readiness(validate(), "local"))

		setCatalogDown(catalog, false)
		rootTickAndReports(t, ds, catalog.ticks)
		waitSeedSettled(t, ds, "default-chat")
		waitSeedSettled(t, ds, "reviewer")
		got = validate()
		assert.Empty(t, readiness(got, "chat"), "a published default clears its finding without a restart")
		assert.Empty(t, readiness(got, "review"))
		only = validateNamed("pending-only")
		assert.True(t, only.Valid, "resolving the default makes the workflow valid: %v", only.Errors)
		assert.Empty(t, only.Errors)

		require.NoError(t, ds.profileSvc.Delete(admin, "reviewer"))
		ds.Close(context.Background())
		ds = bootRootAt(t, configPath, catalog)
		admin = adminCtxForLocalUser(t, ds)
		router = adapthttp.NewRouterFromDeps(ds.httpDeps())
		mcpSrv = newMCPServer(ds)
		argvLog = filepath.Join(filepath.Dir(os.Getenv("ARBITRON_LLM_BINARYPATH")), "argv")
		got = validate()
		if f := readiness(got, "review"); assert.Len(t, f, 1) {
			assert.Equal(t, "UNKNOWN_PROFILE", f[0].Code, "a deleted default is unknown")
		}
		_, pending := rootPendingProfile(t, ds, "reviewer")
		assert.False(t, pending, "the deleted seed stays absent")
		_, err = rootProfile(t, ds, "reviewer")
		assert.ErrorIs(t, err, provider.ErrProfileNotFound)

		// An unreadable journal is an internal error, never a diagnosis.
		_, err = ds.db.Exec(`UPDATE profile_seed_pending SET profile_json = '{' WHERE alias = 'rescue'`)
		require.NoError(t, err)
		rec := apiCall(t, router, http.MethodPost, "/api/v1/workflows/readiness/validate", nil)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.JSONEq(t, `{"code":"INTERNAL_ERROR","error":"internal server error"}`, rec.Body.String())
		got500 := toolError(t, callMCPTool(t, mcpSrv, admin, "workflow_validate", map[string]any{"name": "readiness"}))
		assert.Equal(t, "INTERNAL_ERROR", got500.Error.Code)
		assert.Equal(t, "internal server error", got500.Error.Message)
	})
}
