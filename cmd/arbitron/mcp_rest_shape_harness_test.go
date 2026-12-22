package main

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/instance"
)

func TestShapeHarness_ValidateRejectsBadCases(t *testing.T) {
	t.Parallel()
	ok := shapeCase{
		Tool: "instance_get", Name: "ok",
		MCPArgs: func(shapeState) map[string]any { return map[string]any{} },
		REST:    func(shapeState) shapeREST { return shapeREST{Method: http.MethodGet, Target: "/instances/x"} },
	}
	require.NoError(t, validateShapeCase(ok))

	noTool := ok
	noTool.Tool = ""
	assert.Error(t, validateShapeCase(noTool))

	noREST := ok
	noREST.REST = nil
	assert.Error(t, validateShapeCase(noREST), "a case must compare against the real REST router")

	volatileRead := ok
	volatileRead.Volatile = []string{"/id"}
	assert.Error(t, validateShapeCase(volatileRead), "masking is only allowed when two stacks generate different ids")

	volatileFailure := ok
	volatileFailure.Mutates, volatileFailure.Failure, volatileFailure.Volatile = true, true, []string{"/id"}
	assert.Error(t, validateShapeCase(volatileFailure))

	uncheckedMask := ok
	uncheckedMask.Mutates, uncheckedMask.Volatile = true, []string{"/id"}
	assert.ErrorContains(t, validateShapeCase(uncheckedMask), "RawCheck")
	userPayloadMask := ok
	userPayloadMask.Tool, userPayloadMask.Mutates = "instance_trigger", true
	userPayloadMask.Volatile = []string{"/variables/id"}
	userPayloadMask.RawCheck = func(t *testing.T, mcp, rest shapeObservation) {
		require.NotNil(t, mcp.Value)
		require.NotNil(t, rest.Value)
	}
	assert.ErrorContains(t, validateShapeCase(userPayloadMask), "undeclared generated metadata")
}

func TestShapeHarness_MaskVolatile(t *testing.T) {
	t.Parallel()
	v := map[string]any{"id": "a", "items": []any{map[string]any{"createdAt": "t1"}, map[string]any{"createdAt": "t2"}}}
	v = maskVolatile(t, v, "/id").(map[string]any)
	v = maskVolatile(t, v, "/items/*/createdAt").(map[string]any)
	assert.Equal(t, map[string]any{"id": "<volatile>", "items": []any{
		map[string]any{"createdAt": "<volatile>"}, map[string]any{"createdAt": "<volatile>"},
	}}, v)
}

func TestShapeHarness_RejectsMalformedErrorEnvelope(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`{"error":{"code":"BAD_REQUEST","message":"x"}} {}`,
		`{"error":{"code":"BAD_REQUEST","message":"x","extra":true}}`,
		`{"error":"x","code":"BAD_REQUEST"}`, `null`, `{"error":{"message":"x"}}`,
	} {
		_, err := parseShapeToolError(text)
		assert.Error(t, err, text)
	}
	_, err := parseShapeToolError(`{"error":{"code":"BAD_REQUEST","message":"x"}}`)
	assert.NoError(t, err)
}

func TestShapeHarness_ExactNumbersAndTypes(t *testing.T) {
	t.Parallel()
	left := exactShapeValue(t, decodeShapeJSON(t, []byte(`{"n":9007199254740992}`)))
	right := exactShapeValue(t, decodeShapeJSON(t, []byte(`{"n":9007199254740993}`)))
	assert.NotEqual(t, left, right, "neighboring large integers must not collapse")
	assert.Equal(t, exactShapeValue(t, decodeShapeJSON(t, []byte(`1`))), exactShapeValue(t, decodeShapeJSON(t, []byte(`1.0`))))
	for _, raw := range []string{`"1"`, `true`, `null`, `[]`, `{}`} {
		assert.NotEqual(t, exactShapeValue(t, decodeShapeJSON(t, []byte(`1`))), exactShapeValue(t, decodeShapeJSON(t, []byte(raw))))
	}
	for _, v := range []any{nil, true, []any{}, map[string]any{"id": "x"}} {
		assert.Error(t, validateVolatileScalar(v), "container/nil/bool must not disappear into a mask")
	}
	assert.NoError(t, validateVolatileScalar("generated-id"))
}

func TestShapeHarness_MaskingPreservesUserPayload(t *testing.T) {
	t.Parallel()
	// The expected snapshot is independently decoded, never aliased to actual.
	const snapshot = `{"instanceId":"<volatile>","variables":{"id":"literal-user-id","count":1,"enabled":true,"empty":[],"nothing":null}}`
	expected := decodeShapeJSON(t, []byte(snapshot))
	actual := decodeShapeJSON(t, []byte(`{"instanceId":"generated-id","variables":{"id":"literal-user-id","count":1,"enabled":true,"empty":[],"nothing":null}}`))
	actual = maskVolatile(t, actual, "/instanceId")
	requireSameJSON(t, expected, actual)
	for _, changed := range []string{
		`{"id":"different-user-id","count":1,"enabled":true,"empty":[],"nothing":null}`,
		`{"id":"literal-user-id","count":"1","enabled":true,"empty":[],"nothing":null}`,
		`{"id":"literal-user-id","count":1,"enabled":"true","empty":[],"nothing":null}`,
		`{"id":"literal-user-id","count":1,"enabled":true,"empty":{},"nothing":null}`,
		`{"id":"literal-user-id","count":1,"enabled":true,"empty":[],"nothing":[]}`,
		`"<volatile>"`,
	} {
		mutated := decodeShapeJSON(t, []byte(`{"instanceId":"generated-id","variables":`+changed+`}`))
		mutated = maskVolatile(t, mutated, "/instanceId")
		assert.NotEqual(t, exactShapeValue(t, expected), exactShapeValue(t, mutated), "mask must preserve payload changes: %s", changed)
	}
}

func TestShapeHarness_ReadsProductionData(t *testing.T) {
	id := uuid.MustParse("00000000-0000-0000-0000-0000000005e3")
	runShapeCase(t, shapeCase{
		Tool: "variables_get", Name: "seeded variables reach both real surfaces",
		Seed: func(t *testing.T, ds *domainStack) shapeState {
			seedCompletedInstance(t, ds, id, localDefaultUser)
			require.NoError(t, ds.instanceRepo.UpdateVariables(context.Background(), id, map[string]any{"topic": "nonempty-seeded-data", "enabled": true}))
			return shapeState{"id": id.String()}
		},
		MCPArgs: func(st shapeState) map[string]any { return map[string]any{"id": st["id"]} },
		REST: func(st shapeState) shapeREST {
			return shapeREST{Method: http.MethodGet, Target: "/instances/" + st["id"] + "/variables"}
		},
		Check: func(t *testing.T, mcp, rest any) {
			want := map[string]any{"topic": "nonempty-seeded-data", "enabled": true}
			requireSameJSON(t, want, rest)
			requireSameJSON(t, want, mcp)
		},
	})
}

func TestShapeHarness_RouterCarriesRequestIdentity(t *testing.T) {
	ds, _ := bootShapeStack(t)
	router := shapeRouter(ds)
	status, code := restErr(t, router, shapeUserCtx(), shapeREST{Method: http.MethodGet, Target: "/users"})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "FORBIDDEN", code, "the non-admin identity on the request context must reach the service")
	_ = restValue(t, router, adminCtxForLocalUser(t, ds), shapeREST{Method: http.MethodGet, Target: "/users"})
}

// seedCompletedInstance writes a terminal run with fixed identifiers straight
// to the repository (no execution), owned by owner.
func seedCompletedInstance(t *testing.T, ds *domainStack, id, owner uuid.UUID) {
	t.Helper()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	done := at.Add(time.Minute)
	require.NoError(t, ds.instanceRepo.Create(context.Background(), &instance.Instance{
		ID:                id,
		OwnerID:           owner,
		WorkflowName:      "shape-seeded",
		State:             instance.StateCompleted,
		Priority:          instance.PriorityNormal,
		Variables:         map[string]any{},
		OriginalVariables: map[string]any{},
		WorkflowSnapshot:  map[string]any{},
		ModelPinsVersion:  1,
		ModelPins:         map[string]string{},
		CreatedAt:         at,
		UpdatedAt:         done,
		CompletedAt:       &done,
	}))
}

func TestToolErrorMatchesRESTForEngineErrors(t *testing.T) {
	ds, _ := bootShapeStack(t)
	router := shapeRouter(ds)
	admin := adminCtxForLocalUser(t, ds)
	owned := uuid.MustParse("00000000-0000-0000-0000-0000000005e1")
	seedCompletedInstance(t, ds, owned, localDefaultUser)
	missing := uuid.MustParse("00000000-0000-0000-0000-0000000005e2")

	cases := []struct {
		name  string
		ctx   context.Context
		call  shapeREST
		cause func(ctx context.Context) error
	}{
		{"missing run", admin, shapeREST{Method: http.MethodGet, Target: "/instances/" + missing.String()},
			func(ctx context.Context) error { _, err := ds.eng.GetInstance(ctx, missing); return err }},
		{"run invisible to a non-owner", shapeUserCtx(), shapeREST{Method: http.MethodGet, Target: "/instances/" + owned.String()},
			func(ctx context.Context) error { _, err := ds.eng.GetInstance(ctx, owned); return err }},
		{"pause a completed run", admin, shapeREST{Method: http.MethodPost, Target: "/instances/" + owned.String() + "/pause"},
			func(ctx context.Context) error { return ds.eng.Pause(ctx, owned) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, restCode := restErr(t, router, tc.ctx, tc.call)
			cause := tc.cause(tc.ctx)
			require.Error(t, cause)
			got := decodeToolErrorText(t, mcpTextOf(t, adaptmcp.ToolError(cause)))
			assert.Equal(t, restCode, got.Code)
		})
	}
}
