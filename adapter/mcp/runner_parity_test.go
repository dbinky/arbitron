package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/runner"
)

func restJSON(t *testing.T, svc adapthttp.RunnerService, target string) any {
	t.Helper()
	r := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{Config: &config.Config{}, Runners: svc})
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(identity.WithIdentity(context.Background(), runnerUser))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var v any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v))
	return v
}

func mcpJSON(t *testing.T, srvTool string, args map[string]any, stub *stubRunnerService) any {
	t.Helper()
	res := callToolWithIdentity(t, runnerToolServer(stub), srvTool, args, runnerUser)
	require.False(t, res.IsError, extractText(t, res))
	var v any
	require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &v))
	return v
}

// REST and MCP render the same service result to the same JSON (field names,
// nulls, hidden assignments), so the two surfaces cannot drift.
func TestRunnerParity_RESTAndMCP(t *testing.T) {
	stub := sampleRunnerStub()
	stub.views[0].Sources[0].UnavailableReason = "codex login required"
	list := mcpJSON(t, "runner_list", map[string]any{}, stub).(map[string]any)
	source := list["runners"].([]any)[0].(map[string]any)["sources"].([]any)[0].(map[string]any)
	assert.Equal(t, "codex login required", source["unavailableReason"])
	assert.Equal(t, restJSON(t, stub, "/api/v1/runners"), mcpJSON(t, "runner_list", map[string]any{}, stub))
	assert.Equal(t, restJSON(t, stub, "/api/v1/runners/builtin"), mcpJSON(t, "runner_get", map[string]any{"id": "builtin"}, stub))
	assert.Equal(t, restJSON(t, stub, "/api/v1/runners/events"), mcpJSON(t, "runner_events", map[string]any{}, stub))
}

func restRunnerError(t *testing.T, svc adapthttp.RunnerService, target string) (int, map[string]any) {
	t.Helper()
	r := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{Config: &config.Config{}, Runners: svc})
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(identity.WithIdentity(context.Background(), runnerUser))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return w.Code, body
}

func TestRunnerParity_RegistrationStatus(t *testing.T) {
	since := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for _, state := range []runner.RegistrationState{runner.RegistrationPending, runner.RegistrationFailing, runner.RegistrationReady} {
		t.Run(string(state), func(t *testing.T) {
			stub := sampleRunnerStub()
			stub.registration = runner.RegistrationStatus{State: state, Since: since}
			if state == runner.RegistrationFailing {
				stub.registration.LastError = "could not register the built-in runner"
			}
			stub.detail.Registration = &stub.registration

			restList := restJSON(t, stub, "/api/v1/runners").(map[string]any)
			mcpList := mcpJSON(t, "runner_list", map[string]any{}, stub).(map[string]any)
			assert.Equal(t, restList, mcpList)
			reg := mcpList["registration"].(map[string]any)
			assert.Equal(t, string(state), reg["state"])
			assert.Equal(t, "2026-11-20T12:00:00Z", reg["since"])
			if state == runner.RegistrationFailing {
				assert.Equal(t, "could not register the built-in runner", reg["lastError"])
			} else {
				_, has := reg["lastError"]
				assert.False(t, has)
			}
			assert.Equal(t, restJSON(t, stub, "/api/v1/runners/builtin"), mcpJSON(t, "runner_get", map[string]any{"id": "builtin"}, stub))

			stub.missingBuiltin = true
			code, restMissing := restRunnerError(t, stub, "/api/v1/runners/builtin")
			require.Equal(t, http.StatusNotFound, code)
			assert.Equal(t, "NOT_FOUND", restMissing["code"])
			assert.Equal(t, "runner not found", restMissing["error"])
			assert.Equal(t, reg, restMissing["registration"])
			res := callToolWithIdentity(t, runnerToolServer(stub), "runner_get", map[string]any{"id": "builtin"}, runnerUser)
			require.True(t, res.IsError, extractText(t, res))
			var mcpMissing map[string]any
			require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &mcpMissing))
			errObj := mcpMissing["error"].(map[string]any)
			assert.Equal(t, "NOT_FOUND", errObj["code"])
			assert.Equal(t, "runner not found", errObj["message"])
			assert.Equal(t, reg, mcpMissing["registration"])

			stub.missingBuiltin = false
			_, restRemote := restRunnerError(t, stub, "/api/v1/runners/remote-absent")
			_, has := restRemote["registration"]
			assert.False(t, has)
			res = callToolWithIdentity(t, runnerToolServer(stub), "runner_get", map[string]any{"id": "remote-absent"}, runnerUser)
			require.True(t, res.IsError, extractText(t, res))
			var mcpRemote map[string]any
			require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &mcpRemote))
			_, has = mcpRemote["registration"]
			assert.False(t, has)

			stub.getErr = identity.ErrForbidden
			code, restDenied := restRunnerError(t, stub, "/api/v1/runners/builtin")
			require.Equal(t, http.StatusForbidden, code)
			_, has = restDenied["registration"]
			assert.False(t, has, "denied requests do not disclose registration")
			res = callToolWithIdentity(t, runnerToolServer(stub), "runner_get", map[string]any{"id": "builtin"}, runnerUser)
			require.True(t, res.IsError, extractText(t, res))
			var mcpDenied map[string]any
			require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &mcpDenied))
			_, has = mcpDenied["registration"]
			assert.False(t, has)
		})
	}
}
