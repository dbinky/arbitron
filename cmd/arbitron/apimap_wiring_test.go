package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInstanceGet_LayoutFromWiredQueryThroughRealRouter drives GET
// /api/v1/instances/{id} through adapthttp.NewRouterFromDeps(ds.httpDeps())
// and asserts the response sink: the embedded layout must come from the wired
// ds.layoutQuery() (RouterDeps.Layouts → InstanceHandler.SetLayouts →
// apimap.InstanceLayout), never the "not configured" fallback, and the
// instance projection keeps the inbound webhook URL without the secret hash.
func TestInstanceGet_LayoutFromWiredQueryThroughRealRouter(t *testing.T) {
	s := bootArbStack(t)
	rec := httptest.NewRecorder()
	s.adminRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+arbInstCompleted.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	lay, ok := body["layout"].(map[string]any)
	require.True(t, ok, "instance response must embed a layout object: %s", rec.Body.String())
	assert.Equal(t, true, lay["available"], "layout must come from the wired layout query service")
	assert.NotEqual(t, "layout service not configured", lay["availabilityError"])
	assert.Equal(t, "/api/v1/webhooks/wait/"+arbWebhookWaitToken, body["webhookUrl"])
	assert.NotContains(t, rec.Body.String(), arbWebhookSecretHash)
}
