package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/apimap"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	preSplitWait = 20 * time.Second
	preSplitPoll = 50 * time.Millisecond
)

const preSplitManifest = `{"name":"fx-basic","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`

func seedPreSplitWorkflow(t *testing.T, ds *domainStack) {
	t.Helper()
	result := callMCPTool(t, newMCPServer(ds), adminCtxForLocalUser(t, ds), "workflow_create", map[string]any{"manifest": preSplitManifest})
	require.False(t, result.IsError, mcpText(t, result))
}

func preSplitInstanceCount(t *testing.T, ds *domainStack) int {
	t.Helper()
	var n int
	require.NoError(t, ds.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM instances").Scan(&n))
	return n
}

func TestParityPreSplit_InvalidTriggerPriority(t *testing.T) {
	pinSinkRootEnv(t)
	const message = `invalid priority "urgent": must be high, normal, or low`
	for _, surface := range []string{"REST", "MCP", "engine"} {
		t.Run(surface, func(t *testing.T) {
			ds, _ := bootGroupAuthoringStack(t)
			seedPreSplitWorkflow(t, ds)
			before := preSplitInstanceCount(t, ds)
			switch surface {
			case "REST":
				rec := apiCall(t, apiRouterLocal(t, ds), http.MethodPost, "/api/v1/workflows/fx-basic/trigger", []byte(`{"priority":"urgent"}`))
				assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				env := apiJSON[adapthttp.ErrorResponse](t, rec)
				assert.Equal(t, "BAD_REQUEST", env.Code)
				assert.Equal(t, message, env.Error)
			case "MCP":
				result := callMCPTool(t, newMCPServer(ds), adminCtxForLocalUser(t, ds), "instance_trigger", map[string]any{"workflowName": "fx-basic", "priority": "urgent"})
				assert.True(t, result.IsError)
				env := decodeToolErrorText(t, mcpText(t, result))
				assert.Equal(t, "BAD_REQUEST", env.Code)
				assert.Equal(t, message, env.Message)
			case "engine":
				_, _, err := ds.eng.TriggerWithDepartment(adminCtxForLocalUser(t, ds), "fx-basic", nil, "urgent", "")
				assert.ErrorIs(t, err, instance.ErrInvalidPriority)
				assert.Equal(t, apimap.Classification{Status: 400, Code: "BAD_REQUEST"}, apimap.Classify(err))
			}
			assert.Equal(t, before, preSplitInstanceCount(t, ds), "invalid priority must not persist an instance")
		})
	}
}

func TestParityPreSplit_NotificationWithoutIdentity(t *testing.T) {
	pinSinkRootEnv(t)
	ds, _ := bootGroupAuthoringStack(t)
	seedPreSplitWorkflow(t, ds)
	admin := adminCtxForLocalUser(t, ds)
	id, _, err := ds.eng.Trigger(admin, "fx-basic", nil, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, err := ds.instanceRepo.Get(admin, id)
		return err == nil && inst.State == instance.StateCompleted
	}, preSplitWait, preSplitPoll)
	// Completion is the production notification producer. Prove the seed exists
	// in the unrestricted store so an empty response cannot pass vacuously.
	items, err := ds.notifRepo.List(admin, notification.ListFilters{})
	require.NoError(t, err)
	require.NotEmpty(t, items)
	unread, err := ds.notifRepo.CountUnread(admin, nil)
	require.NoError(t, err)
	require.Positive(t, unread)

	ctx := context.Background()
	h := adapthttp.NewNotificationHandler(ds.notifRepo)
	t.Run("REST list", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.List(rec, httptest.NewRequest(http.MethodGet, "/notifications", nil).WithContext(ctx))
		require.Equal(t, 200, rec.Code)
		body := apiJSON[struct {
			Items []any `json:"items"`
		}](t, rec)
		assert.Empty(t, body.Items)
	})
	t.Run("REST count", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.UnreadCount(rec, httptest.NewRequest(http.MethodGet, "/notifications/unread-count", nil).WithContext(ctx))
		require.Equal(t, 200, rec.Code)
		assert.JSONEq(t, `{"count":0}`, rec.Body.String())
	})
	srv := newMCPServer(ds)
	for _, tc := range []struct{ tool, want string }{
		{"notification_list", `{"items":[],"hasMore":false}`}, {"notification_unread_count", `{"count":0}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			result := callMCPTool(t, srv, ctx, tc.tool, map[string]any{})
			require.False(t, result.IsError, mcpText(t, result))
			assert.JSONEq(t, tc.want, mcpText(t, result))
		})
	}
	after, err := ds.notifRepo.List(admin, notification.ListFilters{})
	require.NoError(t, err)
	assert.Equal(t, items, after, "refused scope must not change another owner's notifications")
}
