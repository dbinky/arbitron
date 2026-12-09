package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
)

func listedIDs(t *testing.T, h http.Handler, target string) map[string]bool {
	t.Helper()
	rec := apiCall(t, h, http.MethodGet, target, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	out := map[string]bool{}
	for _, row := range apiJSON[[]map[string]any](t, rec) {
		out[row["id"].(string)] = row["dismissed"].(bool)
	}
	return out
}

func TestInstanceListE2E_DismissalAndVisibilityThroughRealRouter(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "group-child", map[string]any{"topic": "x"}, "normal")
	require.NoError(t, err)
	require.Equal(t, instance.StateCompleted, waitForTerminalState(t, ds, id))

	admin := apiRouterLocal(t, ds)
	owner := apiRouterAs(t, ds, identity.Identity{UserID: localDefaultUser, Username: "local", Role: identity.RoleUser, Departments: []string{"default"}})
	outsider := apiRouterAs(t, ds, apiRegular(apiRegularUser))

	ids := listedIDs(t, admin, "/api/v1/instances")
	require.Contains(t, ids, id.String())
	assert.False(t, ids[id.String()])
	assert.Contains(t, listedIDs(t, owner, "/api/v1/instances"), id.String(), "the owner acting as a regular user sees their run")
	assert.NotContains(t, listedIDs(t, outsider, "/api/v1/instances"), id.String(), "engine visibility hides another user's private run")

	rec := apiCall(t, admin, http.MethodPost, "/api/v1/instances/"+id.String()+"/dismiss", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.NotContains(t, listedIDs(t, admin, "/api/v1/instances"), id.String(), "dismissed rows are hidden by default")
	ids = listedIDs(t, admin, "/api/v1/instances?includeDismissed=true")
	require.Contains(t, ids, id.String())
	assert.True(t, ids[id.String()])
	assert.NotContains(t, listedIDs(t, outsider, "/api/v1/instances?includeDismissed=true"), id.String(),
		"includeDismissed never widens visibility")
}
